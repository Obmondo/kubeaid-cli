// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"helm.sh/helm/v3/pkg/kube"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/releaseutil"
	appsV1 "k8s.io/api/apps/v1"
	batchV1 "k8s.io/api/batch/v1"
	coreV1 "k8s.io/api/core/v1"
	k8sAPIErrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metaV1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/duration"
	"k8s.io/cli-runtime/pkg/resource"
	k8sclientset "k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
)

const (
	maxPodProblemsPerBlocker = 3
	maxEventsPerBlocker      = 8

	podLogLines    int64 = 20
	podLogMaxBytes int64 = 16 * 1024
)

var restartCount = regexp.MustCompile(` \(restarts: \d+\)`)

// chartResource is a resource from a Helm chart.
type chartResource struct {
	kind      string
	namespace string
	name      string
	object    runtime.Object
}

func (r *chartResource) String() string {
	return fmt.Sprintf("%s %s/%s", r.kind, r.namespace, r.name)
}

// blocker is a resource that stopped Helm from finishing.
type blocker struct {
	*chartResource
	summary string
}

// podProblem is a problem shared by one or more pods. examplePod is the newest
// one.
type podProblem struct {
	examplePod *coreV1.Pod
	podCount   int
	details    []string
}

// findBlockers returns what stopped failedRelease from finishing. If a check
// fails, it returns the blockers found so far with the error.
func findBlockers(
	ctx context.Context,
	clientset k8sclientset.Interface,
	failedRelease *release.Release,
	defaultNamespace string,
) ([]blocker, error) {
	// When a pre-install hook fails, Helm hasn't created the other resources yet.
	if hooks := failedHooks(failedRelease); len(hooks) > 0 {
		return findBlockedHooks(ctx, clientset, hooks, defaultNamespace)
	}

	blockers := []blocker{}
	for _, manifestResource := range manifestResources(failedRelease.Manifest, defaultNamespace) {
		summary, err := checkReadiness(ctx, clientset, manifestResource)
		if err != nil {
			return blockers, fmt.Errorf("checking %s: %w", manifestResource, err)
		}
		if summary != "" {
			blockers = append(blockers, blocker{manifestResource, summary})
		}
	}
	return blockers, nil
}

func failedHooks(failedRelease *release.Release) []*release.Hook {
	hooks := []*release.Hook{}
	for _, hook := range failedRelease.Hooks {
		if hook.LastRun.Phase == release.HookPhaseFailed {
			hooks = append(hooks, hook)
		}
	}
	return hooks
}

func findBlockedHooks(
	ctx context.Context,
	clientset k8sclientset.Interface,
	hooks []*release.Hook,
	defaultNamespace string,
) ([]blocker, error) {
	blockers := []blocker{}
	for _, hook := range hooks {
		hookResource, err := decodeChartResource(hook.Manifest, defaultNamespace)
		if err != nil {
			// Helm ran this hook, but it's a kind we can't check.
			hookResource = &chartResource{kind: hook.Kind, name: hook.Name}
			blockers = append(blockers, blocker{
				hookResource, fmt.Sprintf("Helm hook %s %s failed.", hook.Kind, hook.Name),
			})
			continue
		}

		status, err := hookStatus(ctx, clientset, hookResource)
		if err != nil {
			return blockers, fmt.Errorf("checking Helm hook %s: %w", hookResource, err)
		}
		blockers = append(blockers, blocker{
			hookResource, fmt.Sprintf("Helm hook %s %s.", hookResource, status),
		})
	}
	return blockers, nil
}

func hookStatus(
	ctx context.Context, clientset k8sclientset.Interface, hook *chartResource,
) (string, error) {
	const notFound = "wasn't found. It may not have been created, or it may have finished and been deleted"

	switch hook.object.(type) {
	case *batchV1.Job:
		job, err := clientset.BatchV1().Jobs(hook.namespace).Get(ctx, hook.name, metaV1.GetOptions{})
		if k8sAPIErrors.IsNotFound(err) {
			return notFound, nil
		}
		if err != nil {
			return "", err
		}
		return jobStatus(job), nil

	case *coreV1.Pod:
		pod, err := clientset.CoreV1().Pods(hook.namespace).Get(ctx, hook.name, metaV1.GetOptions{})
		if k8sAPIErrors.IsNotFound(err) {
			return notFound, nil
		}
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("didn't finish in time or failed (it's now %s)", pod.Status.Phase), nil

	default:
		return "failed", nil
	}
}

func jobStatus(job *batchV1.Job) string {
	for _, condition := range job.Status.Conditions {
		if condition.Status != coreV1.ConditionTrue {
			continue
		}
		switch condition.Type { //nolint:exhaustive // The other conditions don't mean the Job is done.
		case batchV1.JobComplete:
			return "has finished since Helm stopped. Run the same command again"
		case batchV1.JobFailed:
			return fmt.Sprintf("failed: %s", joinNonEmpty(": ", condition.Reason, condition.Message))
		}
	}
	return fmt.Sprintf("hasn't finished (%d running, %d failed)", job.Status.Active, job.Status.Failed)
}

// manifestResources returns the built-in Kubernetes resources in manifest.
// Helm doesn't wait for custom resources, and CustomResourceDefinitions are
// usually ready straight away, so it skips both.
func manifestResources(manifest, defaultNamespace string) []*chartResource {
	documents := releaseutil.SplitManifests(manifest)
	documentNames := make([]string, 0, len(documents))
	for documentName := range documents {
		documentNames = append(documentNames, documentName)
	}
	sort.Sort(releaseutil.BySplitManifestsOrder(documentNames))

	resources := []*chartResource{}
	for _, documentName := range documentNames {
		if decoded, err := decodeChartResource(documents[documentName], defaultNamespace); err == nil {
			resources = append(resources, decoded)
		}
	}
	return resources
}

func decodeChartResource(manifest, defaultNamespace string) (*chartResource, error) {
	object, objectKind, err := scheme.Codecs.UniversalDeserializer().Decode([]byte(manifest), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("decoding manifest: %w", err)
	}
	metadata, err := meta.Accessor(object)
	if err != nil {
		return nil, fmt.Errorf("reading metadata: %w", err)
	}

	namespace := metadata.GetNamespace()
	if namespace == "" {
		namespace = defaultNamespace
	}
	return &chartResource{
		kind: objectKind.Kind, namespace: namespace, name: metadata.GetName(), object: object,
	}, nil
}

// checkReadiness uses Helm's own checks. It returns an empty string if the
// resource is ready.
func checkReadiness(
	ctx context.Context, clientset k8sclientset.Interface, toCheck *chartResource,
) (string, error) {
	var helmMessage string
	readyChecker := kube.NewReadyChecker(clientset, func(format string, args ...any) {
		helmMessage = fmt.Sprintf(format, args...)
	}, kube.PausedAsReady(true)) // Helm uses this option too.

	ready, err := readyChecker.IsReady(ctx, &resource.Info{
		Namespace: toCheck.namespace, Name: toCheck.name, Object: toCheck.object,
	})
	switch {
	case k8sAPIErrors.IsNotFound(err):
		return fmt.Sprintf("%s doesn't exist.", toCheck), nil
	case err != nil:
		return "", err
	case ready:
		return "", nil
	case helmMessage != "":
		return strings.TrimSuffix(helmMessage, ".") + ".", nil
	default:
		return fmt.Sprintf("%s isn't ready.", toCheck), nil
	}
}

// writeBlockerDetails writes the pod problems, events and logs that explain
// why blocked isn't ready.
func writeBlockerDetails(
	ctx context.Context, report *strings.Builder, clientset k8sclientset.Interface, blocked blocker,
) {
	if blocked.object == nil {
		return
	}

	pods, err := podsOf(ctx, clientset, blocked.chartResource)
	if err != nil {
		fmt.Fprintf(report, "    Couldn't check its pods: %v\n", err)
	}

	problems := groupPodProblems(pods)
	shownProblems := problems[:min(len(problems), maxPodProblemsPerBlocker)]
	for _, problem := range shownProblems {
		fmt.Fprintf(report, "    Pod %s%s:\n", problem.examplePod.Name, similarPods(problem.podCount))
		for _, detail := range problem.details {
			fmt.Fprintf(report, "      %s\n", detail)
		}
	}
	if hidden := len(problems) - len(shownProblems); hidden > 0 {
		fmt.Fprintf(report, "    Pods with other problems not shown: %d\n", hidden)
	}

	writeEvents(ctx, report, clientset, blocked, problems)
	for _, problem := range shownProblems {
		writePodLogs(ctx, report, clientset, problem.examplePod)
	}
}

func similarPods(podCount int) string {
	if podCount == 1 {
		return ""
	}
	return fmt.Sprintf(" (and %d more with the same problem)", podCount-1)
}

// podsOf returns the pods that owner manages, or owner itself if it's a pod.
// Other kinds, such as Services, don't have pods that could block them.
func podsOf(
	ctx context.Context, clientset k8sclientset.Interface, owner *chartResource,
) ([]coreV1.Pod, error) {
	var selector labels.Selector

	switch owner.object.(type) {
	case *coreV1.Pod:
		pod, err := clientset.CoreV1().Pods(owner.namespace).Get(ctx, owner.name, metaV1.GetOptions{})
		if k8sAPIErrors.IsNotFound(err) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return []coreV1.Pod{*pod}, nil

	case *batchV1.Job:
		// Kubernetes adds the Job's selector, so it isn't in the chart.
		selector = labels.SelectorFromSet(labels.Set{batchV1.JobNameLabel: owner.name})

	case *appsV1.Deployment, *appsV1.StatefulSet, *appsV1.DaemonSet,
		*appsV1.ReplicaSet, *coreV1.ReplicationController:
		var err error
		if selector, err = kube.SelectorsForObject(owner.object); err != nil {
			return nil, err
		}

	default:
		return nil, nil
	}

	pods, err := clientset.CoreV1().Pods(owner.namespace).
		List(ctx, metaV1.ListOptions{LabelSelector: selector.String()})
	if err != nil {
		return nil, err
	}
	return pods.Items, nil
}

// groupPodProblems groups unready pods with the same problem, newest first, so
// a Job's retries don't fill the report.
func groupPodProblems(pods []coreV1.Pod) []*podProblem {
	newestFirst := slices.Clone(pods)
	slices.SortStableFunc(newestFirst, func(first, second coreV1.Pod) int {
		return second.CreationTimestamp.Compare(first.CreationTimestamp.Time)
	})

	problems := []*podProblem{}
	problemsByDetails := map[string]*podProblem{}
	for i := range newestFirst {
		pod := &newestFirst[i]
		if isPodReadyOrSucceeded(pod) {
			continue
		}

		details := describePod(pod)
		key := podProblemKey(pod, details)
		if problem, found := problemsByDetails[key]; found {
			problem.podCount++
			continue
		}
		problem := &podProblem{examplePod: pod, podCount: 1, details: details}
		problemsByDetails[key] = problem
		problems = append(problems, problem)
	}
	return problems
}

// podProblemKey is the same for pods with the same problem. It ignores names,
// IDs and restart counts, which are different for each pod.
func podProblemKey(pod *coreV1.Pod, details []string) string {
	key := strings.ReplaceAll(strings.Join(details, "\n"), pod.Name, "")
	if pod.UID != "" {
		key = strings.ReplaceAll(key, string(pod.UID), "")
	}
	return restartCount.ReplaceAllString(key, "")
}

func isPodReadyOrSucceeded(pod *coreV1.Pod) bool {
	if pod.Status.Phase == coreV1.PodSucceeded {
		return true
	}
	for _, condition := range pod.Status.Conditions {
		if condition.Type == coreV1.PodReady {
			return condition.Status == coreV1.ConditionTrue
		}
	}
	return false
}

func describePod(pod *coreV1.Pod) []string {
	details := []string{}

	if pod.DeletionTimestamp != nil {
		details = append(details, "is being deleted")
	}
	// For example, when a node runs low on disk space and evicts the pod.
	if podStatus := joinNonEmpty(": ", pod.Status.Reason, pod.Status.Message); podStatus != "" {
		details = append(details, podStatus)
	}
	for _, condition := range pod.Status.Conditions {
		if condition.Type == coreV1.PodScheduled && condition.Status == coreV1.ConditionFalse {
			details = append(details, "can't be scheduled: "+condition.Message)
		}
	}
	for _, container := range containerStatuses(pod) {
		details = append(details, describeContainer(&container)...)
	}

	if len(details) == 0 {
		details = append(details, fmt.Sprintf("isn't ready (status: %s)", pod.Status.Phase))
	}
	return details
}

func containerStatuses(pod *coreV1.Pod) []coreV1.ContainerStatus {
	return slices.Concat(pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses)
}

func describeContainer(container *coreV1.ContainerStatus) []string {
	var problem string

	switch state := container.State; {
	case state.Waiting != nil:
		switch state.Waiting.Reason {
		case "PodInitializing":
			return nil // It's only waiting for an init container, which is listed separately.
		case "ContainerCreating":
			problem = "hasn't started yet (ContainerCreating)"
		case "CrashLoopBackOff":
			problem = "keeps crashing (CrashLoopBackOff)"
		default:
			problem = "can't start: " + joinNonEmpty(": ", state.Waiting.Reason, state.Waiting.Message)
		}
	case state.Terminated != nil && state.Terminated.ExitCode != 0:
		problem = "stopped with " + describeExit(state.Terminated)
	case state.Running != nil && !container.Ready:
		problem = "is running but isn't ready"
	default:
		return nil
	}

	if container.RestartCount > 0 {
		problem += fmt.Sprintf(" (restarts: %d)", container.RestartCount)
	}
	details := []string{fmt.Sprintf("container %s %s", container.Name, problem)}

	if lastExit := container.LastTerminationState.Terminated; lastExit != nil {
		details = append(details, fmt.Sprintf(
			"container %s last stopped with %s", container.Name, describeExit(lastExit)))
	}
	return details
}

func describeExit(exit *coreV1.ContainerStateTerminated) string {
	return joinNonEmpty(", ", fmt.Sprintf("exit code %d", exit.ExitCode), exit.Reason, exit.Message)
}

// writeEvents writes the latest events that help explain why blocked isn't
// ready. It leaves out anything the report already says.
func writeEvents(
	ctx context.Context,
	report *strings.Builder,
	clientset k8sclientset.Interface,
	blocked blocker,
	problems []*podProblem,
) {
	eventList, err := clientset.CoreV1().Events(blocked.namespace).List(ctx, metaV1.ListOptions{})
	if err != nil {
		fmt.Fprintf(report, "    Couldn't get its events: %v\n", err)
		return
	}

	podDetails := map[string]string{}
	for _, problem := range problems {
		podDetails[problem.examplePod.Name] = strings.Join(problem.details, "\n")
	}

	events := slices.DeleteFunc(eventList.Items, func(event coreV1.Event) bool {
		return strings.Contains(blocked.summary, event.Message) ||
			!isUsefulEvent(&event, blocked.chartResource, podDetails)
	})
	if len(events) == 0 {
		return
	}
	slices.SortStableFunc(events, func(first, second coreV1.Event) int {
		return eventTime(&first).Compare(eventTime(&second))
	})
	events = events[max(0, len(events)-maxEventsPerBlocker):]

	fmt.Fprintln(report, "    Events:")
	for i := range events {
		event := &events[i]
		fmt.Fprintf(report, "      %s ago%s, %s %s: %s: %s\n",
			duration.HumanDuration(time.Since(eventTime(event))), eventRepeats(event),
			event.InvolvedObject.Kind, event.InvolvedObject.Name,
			event.Reason, strings.TrimSpace(event.Message))
	}
}

func isUsefulEvent(event *coreV1.Event, blocked *chartResource, podDetails map[string]string) bool {
	involved := event.InvolvedObject
	isWarning := event.Type == coreV1.EventTypeWarning

	if involved.Kind == "Pod" {
		details, isBlockedPod := podDetails[involved.Name]
		if !isBlockedPod {
			return false
		}
		// Pulling isn't a warning, but it shows when a slow download started.
		if event.Reason == "Pulling" {
			return strings.Contains(details, "ContainerCreating")
		}
		// BackOff only means Kubernetes is waiting before it tries again.
		return isWarning && event.Reason != "BackOff" &&
			!strings.Contains(details, eventCause(event.Message))
	}

	// Volume events aren't always warnings, for example when a volume is still
	// being created.
	if blocked.kind == "PersistentVolumeClaim" {
		return involved.Kind == blocked.kind && involved.Name == blocked.name
	}

	// A Deployment creates pods through a ReplicaSet, so that's where errors
	// such as an exceeded quota show up.
	isItsReplicaSet := blocked.kind == "Deployment" && involved.Kind == "ReplicaSet" &&
		strings.HasPrefix(involved.Name, blocked.name+"-")
	isBlocked := involved.Kind == blocked.kind && involved.Name == blocked.name
	return isWarning && (isBlocked || isItsReplicaSet)
}

// eventCause removes the start of an event message that a container's status
// doesn't include, so the two can be compared.
func eventCause(message string) string {
	if strings.HasPrefix(message, "Failed to pull image ") {
		if _, cause, found := strings.Cut(message, `": `); found {
			return cause
		}
	}
	return strings.TrimPrefix(message, "Error: ")
}

func eventTime(event *coreV1.Event) time.Time {
	switch {
	case event.Series != nil && !event.Series.LastObservedTime.IsZero():
		return event.Series.LastObservedTime.Time
	case !event.LastTimestamp.IsZero():
		return event.LastTimestamp.Time
	case !event.EventTime.IsZero():
		return event.EventTime.Time
	default:
		return event.CreationTimestamp.Time
	}
}

func eventRepeats(event *coreV1.Event) string {
	count := event.Count
	if event.Series != nil {
		count = event.Series.Count
	}
	if count <= 1 {
		return ""
	}
	return fmt.Sprintf(" (%d times)", count)
}

func writePodLogs(
	ctx context.Context, report *strings.Builder, clientset k8sclientset.Interface, pod *coreV1.Pod,
) {
	for _, container := range containerStatuses(pod) {
		hasLogs, usePreviousLogs := containerLogsToShow(&container)
		if !hasLogs {
			continue
		}

		lineLimit, byteLimit := podLogLines, podLogMaxBytes
		logs, err := clientset.CoreV1().Pods(pod.Namespace).GetLogs(pod.Name, &coreV1.PodLogOptions{
			Container:  container.Name,
			Previous:   usePreviousLogs,
			TailLines:  &lineLimit,
			LimitBytes: &byteLimit,
		}).DoRaw(ctx)
		if err != nil {
			fmt.Fprintf(report, "    Couldn't get logs from %s/%s: %v\n", pod.Name, container.Name, err)
			continue
		}

		if text := strings.TrimSpace(string(logs)); text != "" {
			fmt.Fprintf(report, "    Logs from %s/%s (check for secrets before sharing):\n      %s\n",
				pod.Name, container.Name, strings.ReplaceAll(text, "\n", "\n      "))
		}
	}
}

// containerLogsToShow reports whether container has logs that could explain a
// problem, and whether they're from before its last restart.
func containerLogsToShow(container *coreV1.ContainerStatus) (hasLogs, usePreviousLogs bool) {
	switch state := container.State; {
	case state.Waiting != nil:
		hasRunBefore := container.LastTerminationState.Terminated != nil
		return hasRunBefore, hasRunBefore
	case state.Terminated != nil:
		return state.Terminated.ExitCode != 0, false
	case state.Running != nil:
		return !container.Ready, false
	default:
		return false, false
	}
}

func joinNonEmpty(separator string, parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(part string) bool {
		return strings.TrimSpace(part) == ""
	}), separator)
}

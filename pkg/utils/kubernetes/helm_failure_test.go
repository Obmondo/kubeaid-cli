// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/release"
	appsV1 "k8s.io/api/apps/v1"
	batchV1 "k8s.io/api/batch/v1"
	coreV1 "k8s.io/api/core/v1"
	metaV1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	k8sTesting "k8s.io/client-go/testing"
)

const (
	testReleaseNamespace = "argocd"
	testDefaultNamespace = "default"

	testHookManifest = `
apiVersion: batch/v1
kind: Job
metadata: {name: init, namespace: argocd}`

	testDeploymentManifest = `
apiVersion: apps/v1
kind: Deployment
metadata: {name: server, namespace: argocd}
spec: {selector: {matchLabels: {app: server}}}`
)

func releaseWithFailedHook(hookManifest string) *release.Release {
	return &release.Release{
		Name:      "argocd",
		Namespace: testReleaseNamespace,
		// Helm hasn't created this yet, so the report shouldn't mention it.
		Manifest: testDeploymentManifest,
		Hooks: []*release.Hook{
			{Name: "done", Kind: "Job", LastRun: release.HookExecution{Phase: release.HookPhaseSucceeded}},
			{
				Name: "init", Kind: "Job", Manifest: hookManifest,
				LastRun: release.HookExecution{Phase: release.HookPhaseFailed},
			},
		},
	}
}

func releaseWithManifest(manifests ...string) *release.Release {
	return &release.Release{
		Name:      "argocd",
		Namespace: testReleaseNamespace,
		Manifest:  strings.Join(manifests, "\n---\n"),
	}
}

func objectIn(namespace, name string) metaV1.ObjectMeta {
	return metaV1.ObjectMeta{Name: name, Namespace: namespace}
}

func unfinishedJob(namespace string) *batchV1.Job {
	return &batchV1.Job{ObjectMeta: objectIn(namespace, "init"), Status: batchV1.JobStatus{Active: 1}}
}

func unreadyPod(
	namespace, name string, podLabels map[string]string, containers ...coreV1.ContainerStatus,
) *coreV1.Pod {
	metadata := objectIn(namespace, name)
	metadata.Labels = podLabels
	return &coreV1.Pod{
		ObjectMeta: metadata,
		Status: coreV1.PodStatus{
			Phase:             coreV1.PodPending,
			Conditions:        []coreV1.PodCondition{{Type: coreV1.PodReady, Status: coreV1.ConditionFalse}},
			ContainerStatuses: containers,
		},
	}
}

func waitingContainer(reason, message string) coreV1.ContainerStatus {
	return coreV1.ContainerStatus{
		Name: "app",
		State: coreV1.ContainerState{
			Waiting: &coreV1.ContainerStateWaiting{Reason: reason, Message: message},
		},
	}
}

func stoppedContainer(exitCode int32, reason string) coreV1.ContainerStatus {
	return coreV1.ContainerStatus{
		Name: "app",
		State: coreV1.ContainerState{
			Terminated: &coreV1.ContainerStateTerminated{ExitCode: exitCode, Reason: reason},
		},
	}
}

func eventFor(kind, name, eventType, reason, message string) *coreV1.Event {
	return &coreV1.Event{
		ObjectMeta:     objectIn(testReleaseNamespace, fmt.Sprintf("%s-%s-%s", kind, name, reason)),
		InvolvedObject: coreV1.ObjectReference{Kind: kind, Name: name},
		Type:           eventType,
		Reason:         reason,
		Message:        message,
		LastTimestamp:  metaV1.NewTime(time.Now().Add(-8 * time.Minute)),
	}
}

func TestBuildHelmFailureReport(t *testing.T) {
	t.Parallel()

	hookPodLabels := map[string]string{batchV1.JobNameLabel: "init"}
	serverLabels := map[string]string{"app": "server"}

	crashingContainer := waitingContainer("CrashLoopBackOff", "")
	crashingContainer.RestartCount = 4
	crashingContainer.LastTerminationState.Terminated = &coreV1.ContainerStateTerminated{
		ExitCode: 137, Reason: "OOMKilled",
	}

	isController := true
	deploymentSpec := appsV1.DeploymentSpec{Selector: &metaV1.LabelSelector{MatchLabels: serverLabels}}
	unreadyDeployment := &appsV1.Deployment{
		ObjectMeta: metaV1.ObjectMeta{Name: "server", Namespace: testReleaseNamespace, UID: types.UID("server")},
		Spec:       deploymentSpec,
	}
	replicas := int32(1)
	unreadyDeployment.Spec.Replicas = &replicas
	unreadyReplicaSet := &appsV1.ReplicaSet{
		ObjectMeta: metaV1.ObjectMeta{
			Name: "server-abc", Namespace: testReleaseNamespace, Labels: serverLabels,
			OwnerReferences: []metaV1.OwnerReference{{UID: "server", Controller: &isController}},
		},
	}

	evictedPod := unreadyPod(testReleaseNamespace, "server-1", serverLabels)
	evictedPod.Status.Phase = coreV1.PodFailed
	evictedPod.Status.Reason = "Evicted"
	evictedPod.Status.Message = "The node was low on resource: ephemeral-storage."

	unscheduledPod := unreadyPod(testReleaseNamespace, "server-1", serverLabels)
	unscheduledPod.Status.Conditions = append(unscheduledPod.Status.Conditions, coreV1.PodCondition{
		Type: coreV1.PodScheduled, Status: coreV1.ConditionFalse, Message: "0/1 nodes are available: 1 Insufficient memory.",
	})

	tests := []struct {
		name    string
		release *release.Release
		objects []runtime.Object
		want    []string
		wantNot []string
	}{
		{
			name:    "damaged image layer, as on the original arm64 box",
			release: releaseWithFailedHook(testHookManifest),
			objects: []runtime.Object{
				unfinishedJob(testReleaseNamespace),
				unreadyPod(testReleaseNamespace, "init-abc", hookPodLabels, waitingContainer(
					"ImagePullBackOff",
					`Back-off pulling image "quay.io/argoproj/argocd:v3.6.2": ErrImagePull: failed to pull and unpack image `+
						`"quay.io/argoproj/argocd:v3.6.2": short read: expected 58537349 bytes but got 15892480: unexpected EOF`,
				)),
				unreadyPod(testReleaseNamespace, "unrelated", nil),
				eventFor("Pod", "init-abc", coreV1.EventTypeWarning, "Failed", "Error: ImagePullBackOff"),
				eventFor("Pod", "init-abc", coreV1.EventTypeWarning, "FailedPull",
					`Failed to pull image "quay.io/argoproj/argocd:v3.6.2": failed to pull and unpack image `+
						`"quay.io/argoproj/argocd:v3.6.2": short read: expected 58537349 bytes but got 15892480: unexpected EOF`),
			},
			want: []string{
				`release "argocd"`,
				"Helm hook Job argocd/init hasn't finished (1 running, 0 failed)",
				"Pod init-abc:",
				"expected 58537349 bytes but got 15892480",
				"How to fix it:",
				"An image download is incomplete",
			},
			wantNot: []string{"unrelated", "Deployment", "Events:", "Logs from"},
		},
		{
			name:    "slow download shows when it started",
			release: releaseWithFailedHook(testHookManifest),
			objects: []runtime.Object{
				unfinishedJob(testReleaseNamespace),
				unreadyPod(testReleaseNamespace, "init-abc", hookPodLabels, waitingContainer("ContainerCreating", "")),
				eventFor("Pod", "init-abc", coreV1.EventTypeNormal, "Pulling", `Pulling image "argocd"`),
				eventFor("Pod", "init-abc", coreV1.EventTypeNormal, "Scheduled", "Successfully assigned"),
			},
			want:    []string{"8m", `Pulling: Pulling image "argocd"`, "An image was still downloading"},
			wantNot: []string{"Successfully assigned"},
		},
		{
			name: "hook without a namespace is checked where Helm created it",
			release: releaseWithFailedHook(`
apiVersion: batch/v1
kind: Job
metadata: {name: init}`),
			objects: []runtime.Object{
				unfinishedJob(testDefaultNamespace),
				unreadyPod(testDefaultNamespace, "init-abc", hookPodLabels, waitingContainer("ErrImagePull", "")),
			},
			want: []string{"Job default/init hasn't finished", "Pod init-abc:", "ErrImagePull"},
		},
		{
			name:    "Job retries are grouped and show logs once",
			release: releaseWithFailedHook(testHookManifest),
			objects: []runtime.Object{
				&batchV1.Job{
					ObjectMeta: objectIn(testReleaseNamespace, "init"),
					Status: batchV1.JobStatus{Failed: 3, Conditions: []batchV1.JobCondition{{
						Type: batchV1.JobFailed, Status: coreV1.ConditionTrue,
						Reason: "BackoffLimitExceeded", Message: "Job has reached the backoff limit",
					}}},
				},
				// This could also be from an earlier attempt with the same Job name.
				eventFor("Job", "init", coreV1.EventTypeWarning, "BackoffLimitExceeded", "Job has reached the backoff limit"),
				unreadyPod(testReleaseNamespace, "init-1", hookPodLabels, stoppedContainer(3, "Error")),
				unreadyPod(testReleaseNamespace, "init-2", hookPodLabels, stoppedContainer(3, "Error")),
				unreadyPod(testReleaseNamespace, "init-3", hookPodLabels, stoppedContainer(3, "Error")),
			},
			want: []string{
				"failed: BackoffLimitExceeded", "(and 2 more with the same problem)",
				"stopped with exit code 3, Error", "check for secrets before sharing", "fake logs",
			},
			wantNot: []string{"Events:"},
		},
		{
			name:    "missing hook Job may have been deleted",
			release: releaseWithFailedHook(testHookManifest),
			want:    []string{"Job argocd/init wasn't found", "finished and been deleted"},
		},
		{
			name:    "hook Job that finished late",
			release: releaseWithFailedHook(testHookManifest),
			objects: []runtime.Object{&batchV1.Job{
				ObjectMeta: objectIn(testReleaseNamespace, "init"),
				Status: batchV1.JobStatus{Conditions: []batchV1.JobCondition{{
					Type: batchV1.JobComplete, Status: coreV1.ConditionTrue,
				}}},
			}},
			want: []string{"has finished since Helm stopped. Run the same command again"},
		},
		{
			name:    "hook of a kind that can't be checked",
			release: releaseWithFailedHook("apiVersion: example.com/v1\nkind: Custom\nmetadata: {name: init}"),
			want:    []string{"Helm hook Job init failed."},
		},
		{
			name:    "crashing Deployment, ignoring unrelated pods",
			release: releaseWithManifest(testDeploymentManifest),
			objects: []runtime.Object{
				unreadyDeployment, unreadyReplicaSet,
				unreadyPod(testReleaseNamespace, "server-1", serverLabels, crashingContainer),
				unreadyPod(testReleaseNamespace, "unrelated", map[string]string{"app": "other"}),
			},
			want: []string{
				"Deployment is not ready: argocd/server. 0 out of 1 expected pods are ready.",
				"CrashLoopBackOff", "(restarts: 4)", "exit code 137, OOMKilled", "fake logs",
				"A container ran out of memory",
			},
			wantNot: []string{"unrelated"},
		},
		{
			name:    "Deployment that can't create pods because of a quota",
			release: releaseWithManifest(testDeploymentManifest),
			objects: []runtime.Object{
				unreadyDeployment, unreadyReplicaSet,
				eventFor("ReplicaSet", "server-abc", coreV1.EventTypeWarning, "FailedCreate", "exceeded quota"),
				eventFor("ReplicaSet", "other-abc", coreV1.EventTypeWarning, "FailedCreate", "not ours"),
			},
			want:    []string{"ReplicaSet server-abc: FailedCreate: exceeded quota"},
			wantNot: []string{"not ours"},
		},
		{
			name:    "evicted pod",
			release: releaseWithManifest(testDeploymentManifest),
			objects: []runtime.Object{unreadyDeployment, unreadyReplicaSet, evictedPod},
			want:    []string{"Evicted: The node was low on resource", "A node is low on resources"},
		},
		{
			name:    "pod that can't be scheduled",
			release: releaseWithManifest(testDeploymentManifest),
			objects: []runtime.Object{unreadyDeployment, unreadyReplicaSet, unscheduledPod},
			want:    []string{"can't be scheduled: 0/1 nodes", "doesn't have enough free CPU or memory"},
		},
		{
			name: "storage and load balancer, even when there are no pods",
			release: releaseWithManifest(`
apiVersion: v1
kind: PersistentVolumeClaim
metadata: {name: data, namespace: argocd}`, `
apiVersion: v1
kind: Service
metadata: {name: web, namespace: argocd}`, `
apiVersion: example.com/v1
kind: Custom
metadata: {name: skipped}`),
			objects: []runtime.Object{
				&coreV1.PersistentVolumeClaim{
					ObjectMeta: objectIn(testReleaseNamespace, "data"),
					Status:     coreV1.PersistentVolumeClaimStatus{Phase: coreV1.ClaimPending},
				},
				&coreV1.Service{
					ObjectMeta: objectIn(testReleaseNamespace, "web"),
					Spec:       coreV1.ServiceSpec{Type: coreV1.ServiceTypeLoadBalancer, ClusterIP: "10.0.0.1"},
				},
				eventFor("PersistentVolumeClaim", "data", coreV1.EventTypeNormal, "FailedBinding", "no storage class is set"),
			},
			want: []string{
				"PersistentVolumeClaim is not bound: argocd/data.",
				"no storage class is set",
				"Service does not have load balancer ingress IP address: argocd/web.",
				"A storage volume isn't ready", "A load balancer doesn't have an address",
			},
			wantNot: []string{"skipped"},
		},
		{
			name:    "resource that doesn't exist",
			release: releaseWithManifest(testDeploymentManifest),
			want:    []string{"Deployment argocd/server doesn't exist."},
		},
		{
			name: "everything became ready after the timeout",
			release: releaseWithManifest(`
apiVersion: v1
kind: ConfigMap
metadata: {name: settings, namespace: argocd}`),
			want:    []string{"everything we checked is ready now", "Run the same command again"},
			wantNot: []string{"blocking", "How to fix it"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			report := buildHelmFailureReport(context.Background(),
				fake.NewClientset(test.objects...), test.release, testDefaultNamespace)

			for _, text := range test.want {
				assert.Contains(t, report, text)
			}
			for _, text := range test.wantNot {
				assert.NotContains(t, report, text)
			}
			assert.LessOrEqual(t, strings.Count(report, "fake logs"), 1)
		})
	}
}

func TestHelmFailureReportWhenClusterIsUnreachable(t *testing.T) {
	t.Parallel()

	for name, failedRelease := range map[string]*release.Release{
		"hook":     releaseWithFailedHook(testHookManifest),
		"manifest": releaseWithManifest(testDeploymentManifest),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			clientset := fake.NewClientset()
			clientset.PrependReactor("*", "*", func(k8sTesting.Action) (bool, runtime.Object, error) {
				return true, nil, errors.New("connection refused")
			})

			report := buildHelmFailureReport(
				context.Background(), clientset, failedRelease, testDefaultNamespace)

			assert.Contains(t, report, "couldn't find out why")
			assert.Contains(t, report, "connection refused")
			assert.NotContains(t, report, "ready now")
		})
	}
}

func TestHelmFailureReportLimitsLongLists(t *testing.T) {
	t.Parallel()

	manifests := []string{}
	for i := range maxDetailedBlockers + 2 {
		manifests = append(manifests, fmt.Sprintf(
			"apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: app-%d, namespace: argocd}\n"+
				"spec: {selector: {matchLabels: {app: app-%d}}}", i, i))
	}
	podLabels := map[string]string{"app": "app-0"}
	objects := []runtime.Object{}
	for i := range maxPodProblemsPerBlocker + 2 {
		objects = append(objects, unreadyPod(testReleaseNamespace, fmt.Sprintf("app-0-%d", i), podLabels,
			waitingContainer("CreateContainerConfigError", fmt.Sprintf("problem-%d", i))))
	}

	report := buildHelmFailureReport(context.Background(),
		fake.NewClientset(objects...), releaseWithManifest(manifests...), testDefaultNamespace)

	for i := range maxDetailedBlockers + 2 {
		assert.Contains(t, report, fmt.Sprintf("argocd/app-%d", i), "every blocker should be listed")
	}
	assert.Equal(t, maxPodProblemsPerBlocker, strings.Count(report, "CreateContainerConfigError"))
	assert.Contains(t, report, "Pods with other problems not shown: 2")
}

func TestGroupPodProblemsShowsTheNewestPod(t *testing.T) {
	t.Parallel()

	older := unreadyPod(testReleaseNamespace, "older", nil, stoppedContainer(1, "Error"))
	older.CreationTimestamp = metaV1.NewTime(time.Now().Add(-time.Hour))
	newer := unreadyPod(testReleaseNamespace, "newer", nil, stoppedContainer(1, "Error"))
	newer.CreationTimestamp = metaV1.Now()
	succeeded := unreadyPod(testReleaseNamespace, "succeeded", nil)
	succeeded.Status.Phase = coreV1.PodSucceeded

	problems := groupPodProblems([]coreV1.Pod{*older, *newer, *succeeded})

	require.Len(t, problems, 1)
	assert.Equal(t, "newer", problems[0].examplePod.Name)
	assert.Equal(t, 2, problems[0].podCount)
}

func TestGroupPodProblemsIgnoresPodDetails(t *testing.T) {
	t.Parallel()

	crashingPod := func(name, podID string, restarts int32) coreV1.Pod {
		// Kubernetes puts the pod's name and ID in this message.
		crashed := waitingContainer("CrashLoopBackOff",
			fmt.Sprintf("back-off 5m0s restarting failed container=app pod=%s_web(%s)", name, podID))
		crashed.RestartCount = restarts
		crashed.LastTerminationState.Terminated = &coreV1.ContainerStateTerminated{ExitCode: 1, Reason: "Error"}

		// This message has them too.
		notMounted := waitingContainer("CreateContainerConfigError", fmt.Sprintf("can't mount /pods/%s for %s", podID, name))

		pod := unreadyPod(testReleaseNamespace, name, nil, crashed, notMounted)
		pod.UID = types.UID(podID)
		return *pod
	}

	problems := groupPodProblems([]coreV1.Pod{
		crashingPod("web-g7pnv", "a2fc9688", 6), crashingPod("web-hmmnv", "42f88f01", 5),
	})

	require.Len(t, problems, 1)
	assert.Equal(t, 2, problems[0].podCount)
	assert.Contains(t, problems[0].details, "container app keeps crashing (CrashLoopBackOff) (restarts: 6)")
}

func TestDescribeContainerSkipsHealthyContainers(t *testing.T) {
	t.Parallel()

	assert.Empty(t, describeContainer(&coreV1.ContainerStatus{
		Ready: true, State: coreV1.ContainerState{Running: &coreV1.ContainerStateRunning{}},
	}))

	finishedInitContainer := stoppedContainer(0, "Completed")
	assert.Empty(t, describeContainer(&finishedInitContainer))

	waitingForInitContainer := waitingContainer("PodInitializing", "")
	assert.Empty(t, describeContainer(&waitingForInitContainer))
}

func TestReportHelmFailureSkipsErrorsThatAreNotAboutTheCluster(t *testing.T) {
	t.Parallel()

	// These would panic if they tried to use the missing configuration.
	assert.NotPanics(t, func() {
		reportHelmFailure(nil, nil, context.DeadlineExceeded)
		reportHelmFailure(nil, releaseWithManifest(testDeploymentManifest), errors.New("template: parse error"))
	})
}

func TestIsHelmTimeout(t *testing.T) {
	t.Parallel()

	assert.True(t, isHelmTimeout(errors.New("failed pre-install: timed out waiting for the condition")))
	assert.True(t, isHelmTimeout(fmt.Errorf("install: %w", context.DeadlineExceeded)))
	assert.False(t, isHelmTimeout(errors.New("template: parse error")))
}

func TestAdviceFor(t *testing.T) {
	t.Parallel()

	const pullError = `failed to pull and unpack image "example.com/app:v1": `

	tests := map[string]string{
		pullError + "short read: expected 10 bytes but got 5: unexpected EOF":                       "incomplete",
		pullError + "no match for platform in manifest: not found":                                  "CPU architecture",
		"exec /usr/bin/app: exec format error":                                                      "CPU architecture",
		pullError + "unexpected status: 429 Too Many Requests":                                      "limiting downloads",
		pullError + "failed to authorize: 401 Unauthorized":                                         "refused access",
		pullError + "failed to resolve reference: example.com/app:v1: not found":                    "couldn't be found",
		pullError + "failed to do request: dial tcp: lookup example.com: no such host":              "couldn't reach",
		pullError + "failed to copy: read tcp 10.0.0.1:1->10.0.0.2:443: read: connection timed out": "couldn't reach",
		"pod has unbound immediate PersistentVolumeClaims":                                          "storage volume",
		"The node had condition: [DiskPressure]":                                                    "low on resources",
	}
	for report, want := range tests {
		t.Run(want, func(t *testing.T) {
			t.Parallel()

			// Conflicting advice would send the user looking in the wrong place.
			advice := adviceFor(report)
			require.Len(t, advice, 1)
			assert.Contains(t, advice[0], want)
			assert.Equal(t, advice, adviceFor(report+"\n"+report), "advice shouldn't repeat")
		})
	}

	// Only suggest checking the logs when there's nothing more specific.
	const crashed = "container app last stopped with exit code 1, Error"
	assert.Contains(t, strings.Join(adviceFor(crashed), "\n"), "Check its logs")
	assert.NotContains(t,
		strings.Join(adviceFor(crashed+"\nexec /app: exec format error"), "\n"), "Check its logs")

	// A failed health check isn't a registry problem, even on the next line.
	assert.Empty(t, adviceFor("Readiness probe failed: dial tcp 10.0.0.1:8080: connection refused"))
	assert.NotContains(t,
		strings.Join(adviceFor(pullError+"other problem\nReadiness probe failed: connection refused"), "\n"),
		"couldn't reach")
}

func TestRemoveTerminalCodes(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "red\n\ttext", removeTerminalCodes("\x1b[31mred\x1b[0m\r\n\t\x07text\x1b[2K"))
}

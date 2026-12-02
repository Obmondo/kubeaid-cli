// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/cli"
	"helm.sh/helm/v3/pkg/release"
	k8sclientset "k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/Obmondo/kubeaid-cli/pkg/utils/logger"
)

const (
	// The whole report has to finish within helmFailureReportTimeout. Each
	// request also has its own limit, since Helm's ready checker makes some
	// requests that ignore the context.
	helmFailureReportTimeout  = 30 * time.Second
	helmFailureRequestTimeout = 10 * time.Second

	maxDetailedBlockers = 5
)

// helmFailureAdvice tells the user how to fix common problems. More specific
// patterns come first, because each line of the report only gets the first match.
var helmFailureAdvice = []struct {
	pattern *regexp.Regexp
	advice  string
}{
	{
		regexp.MustCompile(`(?i)failed to pull.*(short read|unexpected EOF)`),
		"An image download is incomplete. For a local install, delete the local cluster, " +
			"then run bootstrap again with the latest kubeaid-cli.",
	},
	{
		regexp.MustCompile(`(?i)no match for platform|exec format error`),
		"An image doesn't support this machine's CPU architecture.",
	},
	{
		regexp.MustCompile(`(?i)failed to pull.*(toomanyrequests|too many requests)`),
		"The image registry is limiting downloads. Wait a while, then run the same command again.",
	},
	{
		regexp.MustCompile(`(?i)failed to pull.*(unauthorized|authorization failed|denied)`),
		"The image registry refused access. Check the image name and whether the registry needs a login.",
	},
	{
		regexp.MustCompile(`(?i)failed to pull.*: not found`),
		"An image couldn't be found. Check its name and tag.",
	},
	{
		regexp.MustCompile(
			`(?i)failed to pull.*(no such host|timeout|timed out|connection refused|connection reset)`,
		),
		"The cluster couldn't reach an image registry. Check its internet, DNS and firewall settings, " +
			"then run the same command again.",
	},
	{
		regexp.MustCompile(`Pulling: Pulling image`),
		"An image was still downloading. Check the connection speed, then run the same command again.",
	},
	{
		regexp.MustCompile(`OOMKilled`),
		"A container ran out of memory. Check its memory limit and how much memory the node has free.",
	},
	{
		regexp.MustCompile(`(?i)insufficient (cpu|memory)`),
		"The cluster doesn't have enough free CPU or memory. Free some up or add more, " +
			"then run the same command again.",
	},
	{
		regexp.MustCompile(`(?i)low on resource|disk.?pressure`),
		"A node is low on resources, such as disk space. Free some up, then run the same command again.",
	},
	{
		regexp.MustCompile(`(?i)unbound immediate PersistentVolumeClaims|PersistentVolumeClaim is not bound`),
		"A storage volume isn't ready. Check the PersistentVolumeClaim and its StorageClass.",
	},
	{
		regexp.MustCompile(`does not have load balancer ingress`),
		"A load balancer doesn't have an address yet. Check the cluster's load balancer.",
	},
}

// terminalEscapeCode matches colour and cursor codes, which pod logs can contain.
var terminalEscapeCode = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

// logHelmSDK sends the Helm SDK's own messages to the log file.
func logHelmSDK(format string, args ...any) {
	slog.Info("helm: " + fmt.Sprintf(format, args...))
}

// reportingInstallRunner explains what's blocking a Helm install when it fails.
type reportingInstallRunner struct {
	HelmInstallRunner
	actionConfig *action.Configuration
}

func (r *reportingInstallRunner) Run(
	helmChart *chart.Chart, chartValues map[string]any,
) (*release.Release, error) {
	helmRelease, err := r.HelmInstallRunner.Run(helmChart, chartValues)
	if err != nil {
		reportHelmFailure(r.actionConfig, helmRelease, err)
	}
	return helmRelease, err
}

// reportingUpgradeRunner explains what's blocking a Helm upgrade when it fails.
type reportingUpgradeRunner struct {
	HelmUpgradeRunner
	actionConfig *action.Configuration
}

func (r *reportingUpgradeRunner) Run(
	releaseName string, helmChart *chart.Chart, chartValues map[string]any,
) (*release.Release, error) {
	helmRelease, err := r.HelmUpgradeRunner.Run(releaseName, helmChart, chartValues)
	if err != nil {
		reportHelmFailure(r.actionConfig, helmRelease, err)
	}
	return helmRelease, err
}

// reportHelmFailure logs what's blocking failedRelease. It never changes
// Helm's error.
func reportHelmFailure(
	actionConfig *action.Configuration, failedRelease *release.Release, helmErr error,
) {
	// Other errors, like a chart that doesn't render, aren't caused by
	// something in the cluster that isn't ready.
	if failedRelease == nil || (!isHelmTimeout(helmErr) && len(failedHooks(failedRelease)) == 0) {
		return
	}

	clientset, err := newHelmFailureClient(actionConfig)
	if err != nil {
		slog.Warn("Couldn't check the cluster after Helm failed", logger.Error(err))
		return
	}

	// This doesn't use the caller's context, which may already be cancelled.
	ctx, cancel := context.WithTimeout(context.Background(), helmFailureReportTimeout)
	defer cancel()

	// Helm puts resources that don't set a namespace here, not in the
	// release's namespace.
	defaultNamespace := cli.New().Namespace()

	slog.Error(buildHelmFailureReport(ctx, clientset, failedRelease, defaultNamespace))
}

// newHelmFailureClient connects to the same cluster as Helm.
func newHelmFailureClient(actionConfig *action.Configuration) (k8sclientset.Interface, error) {
	restConfig, err := actionConfig.RESTClientGetter.ToRESTConfig()
	if err != nil {
		return nil, fmt.Errorf("getting cluster config: %w", err)
	}
	restConfig = rest.CopyConfig(restConfig)
	restConfig.Timeout = helmFailureRequestTimeout
	// The default limits could use up most of the report's time on large charts.
	restConfig.QPS = 50
	restConfig.Burst = 100

	clientset, err := k8sclientset.NewForConfig(restConfig)
	if err != nil {
		return nil, fmt.Errorf("creating cluster client: %w", err)
	}
	return clientset, nil
}

// isHelmTimeout checks the error text because Helm doesn't always wrap the
// original error.
func isHelmTimeout(helmErr error) bool {
	message := helmErr.Error()
	return strings.Contains(message, "timed out waiting for the condition") ||
		strings.Contains(message, context.DeadlineExceeded.Error())
}

func buildHelmFailureReport(
	ctx context.Context,
	clientset k8sclientset.Interface,
	failedRelease *release.Release,
	defaultNamespace string,
) string {
	var report strings.Builder

	blockers, checkErr := findBlockers(ctx, clientset, failedRelease, defaultNamespace)
	switch {
	case len(blockers) > 0:
		fmt.Fprintf(&report, "Helm couldn't finish release %q. This is what's blocking it:\n", failedRelease.Name)
	case checkErr == nil:
		fmt.Fprintf(&report,
			"Helm timed out on release %q, but everything we checked is ready now. Run the same command again.\n",
			failedRelease.Name)
	default:
		fmt.Fprintf(&report,
			"Helm couldn't finish release %q, and we couldn't find out why.\n", failedRelease.Name)
	}

	for i, blocked := range blockers {
		fmt.Fprintf(&report, "\n  %s\n", blocked.summary)
		if i < maxDetailedBlockers {
			writeBlockerDetails(ctx, &report, clientset, blocked)
		}
	}
	if checkErr != nil {
		fmt.Fprintf(&report, "\n  Some checks didn't finish: %v\n", checkErr)
	}

	cleanReport := removeTerminalCodes(report.String())
	if advice := adviceFor(cleanReport); len(advice) > 0 {
		cleanReport += "\nHow to fix it:\n  - " + strings.Join(advice, "\n  - ") + "\n"
	}
	return cleanReport
}

func adviceFor(report string) []string {
	advice := []string{}
	for line := range strings.Lines(report) {
		for _, known := range helmFailureAdvice {
			if !known.pattern.MatchString(line) {
				continue
			}
			if !slices.Contains(advice, known.advice) {
				advice = append(advice, known.advice)
			}
			break
		}
	}

	if len(advice) == 0 && strings.Contains(report, "stopped with exit code") {
		advice = append(advice,
			"A container stopped unexpectedly. Check its logs, fix the cause, then run the same command again.")
	}
	return advice
}

// removeTerminalCodes stops text from the cluster, such as pod logs, from
// changing how the terminal looks.
func removeTerminalCodes(text string) string {
	text = terminalEscapeCode.ReplaceAllString(text, "")
	return strings.Map(func(character rune) rune {
		if unicode.IsControl(character) && character != '\n' && character != '\t' {
			return -1
		}
		return character
	}, text)
}

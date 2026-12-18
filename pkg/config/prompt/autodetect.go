// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package prompt

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
	gogit "github.com/go-git/go-git/v5"
	gitconfig "github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/storage/memory"

	"github.com/Obmondo/clusteraid/pkg/config/parser"
	"github.com/Obmondo/clusteraid/pkg/constants"
	"github.com/Obmondo/clusteraid/pkg/utils"
	"github.com/Obmondo/clusteraid/pkg/utils/kubernetes/k0s"
)

// autoDetectedConfig holds values resolved automatically without user interaction.
type autoDetectedConfig struct {
	K8sVersion            string
	KubeAidVersion        string
	KubePrometheusVersion string
	SSHAgentAvail         bool
}

// autoDetect resolves K8s version (latest-1 minor), KubeAid version
// (latest stable release), and checks SSH agent availability.
//
// Runs silently — the slog handler's stdout level is LevelError, so
// the per-step slog.Info calls inside the detect* helpers land in
// the log file only. The K8s version surfaces in the version profile
// picker (the auto-detected row is starred); the KubeAid tag
// surfaces in the configuration-summary box; the SSH agent state
// drives whether the Git step offers the agent. Nothing needs to be
// drawn to the TTY between `clusteraid cluster bootstrap` and the
// first interactive prompt — earlier revisions opened four empty
// progress-bar step panels here that printed `● Detecting X` /
// `────` headers with no bodies and clashed with the spinner.
func autoDetect() *autoDetectedConfig {
	cfg := &autoDetectedConfig{}
	cfg.K8sVersion = detectK8sVersion()
	cfg.KubePrometheusVersion = detectKubePrometheusVersion(cfg.K8sVersion)
	cfg.KubeAidVersion = detectKubeAidVersion()
	cfg.SSHAgentAvail = detectSSHAgent()
	return cfg
}

// detectK8sVersion fetches the latest stable K8s version and returns the latest patch
// of the previous minor version (latest-1).
func detectK8sVersion() string {
	slog.Info("Auto-detecting K8s version (latest-1 minor)")

	latestStable, err := fetchURL(constants.K8sReleaseAPIURL)
	if err != nil {
		slog.Warn(
			"Failed fetching latest K8s version, skipping auto-detect",
			slog.Any("error", err),
		)
		return ""
	}
	latestStable = strings.TrimSpace(latestStable)

	// Parse the minor version from e.g. "v1.35.1".
	minor, err := parseMinorVersion(latestStable)
	if err != nil {
		slog.Warn("Failed parsing K8s minor version", slog.Any("error", err))
		return ""
	}

	if minor <= 0 {
		slog.Warn("K8s minor version is 0, cannot compute latest-1")
		return ""
	}

	// Fetch the latest patch of the previous minor.
	prevMinorURL := fmt.Sprintf(constants.K8sStableMinorURLFmt, minor-1)
	prevMinorVersion, err := fetchURL(prevMinorURL)
	if err != nil {
		slog.Warn("Failed fetching K8s previous minor version", slog.Any("error", err))
		return ""
	}
	prevMinorVersion = strings.TrimSpace(prevMinorVersion)

	slog.Info("Auto-detected K8s version", slog.String("version", prevMinorVersion))
	return prevMinorVersion
}

// detectKubePrometheusVersion picks the latest compatible kube-prometheus version
// for the given K8s version using the compatibility matrix.
func detectKubePrometheusVersion(k8sVersion string) string {
	if k8sVersion == "" {
		return ""
	}

	minor, err := parseMinorVersion(k8sVersion)
	if err != nil {
		slog.Warn("Failed parsing K8s minor for kube-prometheus lookup",
			slog.Any("error", err))
		return ""
	}

	key := fmt.Sprintf("v1.%d", minor)
	versions, ok := constants.KubernetesKubePrometheusVersionCompatibilityMatrix[key]
	if !ok || len(versions) == 0 {
		slog.Warn("No compatible kube-prometheus version found",
			slog.String("k8s", key))
		return ""
	}

	// Pick the last entry (highest version) in the list.
	selected := versions[len(versions)-1]
	slog.Info("Auto-detected kube-prometheus version",
		slog.String("version", selected))
	return selected
}

// kubePrometheusFor keeps current when it works with k8sVersion, else picks the newest version that does.
func kubePrometheusFor(k8sVersion, current string) string {
	minor, err := parseMinorVersion(k8sVersion)
	if err != nil {
		return current
	}
	compatible := constants.KubernetesKubePrometheusVersionCompatibilityMatrix[fmt.Sprintf("v1.%d", minor)]
	if slices.Contains(compatible, current) || len(compatible) == 0 {
		return current
	}
	return compatible[len(compatible)-1]
}

// builtInK3sImagesFn returns the K3s images built into clusteraid. Tests replace it.
var builtInK3sImagesFn = parser.BuiltInK3sImages

// k0sNewestReleasedPatchFn is k0s.NewestReleasedPatch. Tests replace it.
var k0sNewestReleasedPatchFn = k0s.NewestReleasedPatch

// k0sK8sVersion is the version local-k0s runs for version: k0s releases each Kubernetes minor
// version from .1, so a .0 moves to the .1, and a patch k0s hasn't released yet moves to the
// newest one it has.
func k0sK8sVersion(version string) string {
	if v, err := semver.NewVersion(version); err == nil && v.Patch() == 0 {
		version = fmt.Sprintf("v%d.%d.1", v.Major(), v.Minor())
	}
	return k0sNewestReleasedPatchFn(context.Background(), version)
}

// localK8sVersion is the version Local runs for version: version itself when K3s has released it,
// else the newest one K3s has released before it. Upstream ships a patch, or a minor version, days
// before K3s does, and K3s skips some, like v1.34.0. The K3s versions are the images built into
// clusteraid. Without one before version, version is left alone and bootstrap says what it runs.
func localK8sVersion(version string) string {
	wanted, err := semver.NewVersion(version)
	if err != nil {
		return version
	}
	images, err := builtInK3sImagesFn()
	if err != nil {
		return version
	}

	local, localVersion := version, (*semver.Version)(nil)
	for _, image := range images {
		for released := range image.Tags {
			v, err := semver.NewVersion(released)
			if err != nil || v.GreaterThan(wanted) {
				continue
			}
			if v.Equal(wanted) {
				return version
			}
			if localVersion == nil || v.GreaterThan(localVersion) {
				local, localVersion = released, v
			}
		}
	}
	return local
}

// parseMinorVersion extracts the minor version number from a semver string like "v1.35.1".
func parseMinorVersion(version string) (int, error) {
	v := strings.TrimPrefix(version, "v")
	parts := strings.SplitN(v, ".", 3)
	if len(parts) < 2 {
		return 0, fmt.Errorf("unexpected version format: %s", version)
	}
	return strconv.Atoi(parts[1])
}

// releaseInfo represents a GitHub release API response entry.
type releaseInfo struct {
	TagName    string `json:"tag_name"`
	Prerelease bool   `json:"prerelease"`
	Draft      bool   `json:"draft"`
}

// detectKubeAidVersion fetches KubeAid releases and returns the latest stable release tag.
func detectKubeAidVersion() string {
	slog.Info("Auto-detecting KubeAid version (latest stable release)")

	url := constants.KubeAidReleasesAPIURL + "?per_page=10"

	var releases []releaseInfo
	if err := utils.FetchJSON(url, &releases); err != nil {
		// Usually GitHub's rate limit on anonymous API calls, which git doesn't have.
		slog.Warn("Failed fetching KubeAid releases, reading the tags instead", slog.Any("error", err))
		return latestKubeAidTag()
	}

	// Return the first stable release (latest).
	for _, r := range releases {
		if r.Prerelease || r.Draft {
			continue
		}
		slog.Info("Auto-detected KubeAid version", slog.String("version", r.TagName))
		return r.TagName
	}

	slog.Warn("Could not find any stable KubeAid release")
	return ""
}

// latestKubeAidTag is the newest stable release tag, read over git.
func latestKubeAidTag() string {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	remote := gogit.NewRemote(memory.NewStorage(), &gitconfig.RemoteConfig{
		Name: gogit.DefaultRemoteName,
		URLs: []string{constants.KubeAidPublicHTTPSURL},
	})
	refs, err := remote.ListContext(ctx, &gogit.ListOptions{})
	if err != nil {
		slog.Warn("Failed listing KubeAid's tags", slog.Any("error", err))
		return ""
	}

	tags := make([]string, 0, len(refs))
	for _, ref := range refs {
		if ref.Name().IsTag() {
			tags = append(tags, ref.Name().Short())
		}
	}
	return newestStableTag(tags)
}

// newestStableTag skips pre-releases (40.0.0-rc1) and tags that aren't versions (kd-32.9.1).
func newestStableTag(tags []string) string {
	var newest *semver.Version
	newestTag := ""
	for _, tag := range tags {
		version, err := semver.NewVersion(tag)
		if err != nil || version.Prerelease() != "" {
			continue
		}
		if newest == nil || version.GreaterThan(newest) {
			newest, newestTag = version, tag
		}
	}
	return newestTag
}

// detectSSHAgent checks whether an SSH agent is available and has keys loaded.
func detectSSHAgent() bool {
	sock := os.Getenv(constants.EnvNameSSHAuthSock)
	if sock == "" {
		slog.Info("SSH_AUTH_SOCK not set, SSH agent not available")
		return false
	}

	// Verify the socket exists and is reachable.
	conn, err := net.Dial("unix", sock) //nolint:gosec // sock is the user's own SSH_AUTH_SOCK
	if err != nil {
		slog.Info("SSH agent socket not reachable", slog.Any("error", err))
		return false
	}
	_ = conn.Close()

	// Check if the agent has keys loaded.
	out, err := exec.Command("ssh-add", "-l").CombinedOutput()
	if err != nil {
		slog.Info("SSH agent has no keys loaded", slog.String("output", string(out)))
		return false
	}

	slog.Info("SSH agent available with keys loaded")
	return true
}

// fetchURL performs an HTTP GET and returns the response body as a string.
func fetchURL(url string) (string, error) {
	body, err := utils.FetchURLBytes(url)
	if err != nil {
		return "", err
	}
	return string(body), nil
}

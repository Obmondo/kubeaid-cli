// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package prompt

import (
	"bufio"
	"cmp"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"runtime"
	"slices"
	"strings"

	"github.com/Masterminds/semver/v3"
	"github.com/charmbracelet/huh"

	configpkg "github.com/Obmondo/clusteraid/pkg/config"
	"github.com/Obmondo/clusteraid/pkg/config/clusterdir"
	"github.com/Obmondo/clusteraid/pkg/constants"
	"github.com/Obmondo/clusteraid/pkg/utils"
	"github.com/Obmondo/clusteraid/pkg/utils/failure"
	"github.com/Obmondo/clusteraid/pkg/utils/githubapp"
	"github.com/Obmondo/clusteraid/pkg/utils/progress"
	"github.com/Obmondo/clusteraid/pkg/utils/ui"
)

var (
	interruptedConfigSaveReader io.Reader = os.Stdin
	interruptedConfigSaveWriter io.Writer = os.Stderr
)

func askSaveInterruptedConfig(configsDirectory string) (bool, error) {
	if _, err := fmt.Fprintf(
		interruptedConfigSaveWriter,
		"\nSave the answers entered so far to %s so the prompt can resume later? [y/N] ",
		configsDirectory,
	); err != nil {
		return false, fmt.Errorf("writing save prompt: %w", err)
	}

	line, err := bufio.NewReader(interruptedConfigSaveReader).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, fmt.Errorf("reading answer: %w", err)
	}

	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true, nil
	default:
		return false, nil
	}
}

// exitCleanlyOnAbort detects huh's user-abort sentinel anywhere in
// the wrapped error chain and replaces the noisy multi-frame error
// with a single resumable-interrupt path, exiting with status 130
// (the conventional Ctrl+C exit code). Called as a deferred from
// ConfigFromPrompt with a pointer to the named return so it sees
// the final wrapped error post-defer chain.
//
// Non-abort errors fall through unchanged — caller's slog.Error
// chain still applies for those.
func exitCleanlyOnAbort(
	errPtr *error,
	configsDirectory string,
	pickedClusterName string,
	cfg *PromptedConfig,
	state *promptState,
) {
	if errPtr == nil || *errPtr == nil {
		return
	}
	if !errors.Is(*errPtr, huh.ErrUserAborted) {
		return
	}

	// A run that started fresh and got as far as naming a different cluster
	// saves under that cluster, not on top of the one it started from — the
	// same rule the completed path follows. Best-effort: if the name cannot
	// be resolved, saving where we started beats losing the answers.
	directory := configsDirectory
	if target, err := resolveWriteTarget(configsDirectory, pickedClusterName, cfg.ClusterName); err == nil {
		directory = target.ConfigsDirectory
	}

	save, err := askSaveInterruptedConfig(directory)
	if err != nil {
		fmt.Fprintf(os.Stderr, "  Cancelled - failed reading save choice: %v\n", err)
		failure.Exit()
	}
	if !save {
		fmt.Fprintln(os.Stderr, "  Cancelled - partial config not saved.")
		os.Exit(130)
	}

	expandPaths(cfg)

	// 0700 before writeFile's own MkdirAll settles for 0750 — secrets.yaml
	// lands here, and a newly named cluster's directory will not exist yet.
	if err := os.MkdirAll(directory, 0o700); err != nil {
		fmt.Fprintf(os.Stderr, "  Cancelled - failed creating %s: %v\n", directory, err)
		failure.Exit()
	}
	if err := writeConfigFiles(directory, cfg); err != nil {
		fmt.Fprintf(os.Stderr, "  Cancelled - failed saving partial config: %v\n", err)
		failure.Exit()
	}
	if err := writePromptState(directory, state); err != nil {
		fmt.Fprintf(os.Stderr, "  Cancelled - failed saving prompt state: %v\n", err)
		failure.Exit()
	}

	fmt.Fprintf(os.Stderr, "  Saved partial config to %s. Run the command again to continue.\n", directory)
	os.Exit(130)
}

// PromptResult is where the prompt actually wrote, and what the cluster ended
// up being called. Neither is necessarily what the caller passed in: starting
// fresh replaces the cluster name, and a replaced name moves the files.
//
// ClusterName is "" when the per-cluster convention was not in use, matching
// what the caller passed — `cluster bootstrap` then needs the directory rather
// than --cluster-name.
type PromptResult struct {
	ConfigsDirectory string
	ClusterName      string
	// DeployKeysStep adds the deploy keys to the repo, nil when there's none to add by hand.
	DeployKeysStep *ui.Step
	// DeployKeysToAdd is how many keys DeployKeysStep lists.
	DeployKeysToAdd int
	// NetBirdStep lets the operator's laptop through NetBird before bootstrap, nil when it isn't needed.
	NetBirdStep *ui.Step
	// GitHubApp is set when clusteraid adds the deploy keys and merges its pull requests on GitHub.
	GitHubApp bool
	// KeysOnRepo lists the deploy keys config generate put on the repo, or found there already.
	KeysOnRepo []string
	// RepoName is the kubeaid-config repo as owner/repo.
	RepoName string
	// AgentNote says which of the SSH agent's keys clusteraid pushes with, when config generate
	// checked it on GitHub.
	AgentNote string
}

// resolveWriteTarget decides where this config is written and what the cluster
// is called afterwards.
//
// pickedClusterName is "" whenever --configs-directory was spelled out or a
// legacy outputs/configs is being reused. The operator chose those directories
// by hand, so the name they type does not move anything.
func resolveWriteTarget(configsDirectory, pickedClusterName, finalClusterName string) (
	PromptResult, error,
) {
	if pickedClusterName == "" {
		return PromptResult{ConfigsDirectory: configsDirectory}, nil
	}
	if finalClusterName == "" || finalClusterName == pickedClusterName {
		return PromptResult{ConfigsDirectory: configsDirectory, ClusterName: pickedClusterName}, nil
	}

	directory, err := clusterdir.For(finalClusterName)
	if err != nil {
		return PromptResult{}, err
	}
	return PromptResult{ConfigsDirectory: directory, ClusterName: finalClusterName}, nil
}

// ConfigFromPrompt interactively collects required configuration parameters
// from the user and writes the generated config files, returning where they
// landed — see PromptResult, which is not always the directory passed in.
//
// The flow is:
//   - Auto-detect the K8s version (latest-1), KubeAid version (latest release) and SSH agent.
//   - Ask, in order: the K8s version profile, cluster basics (provider, name unless the cluster
//     picker asked it, kind), VPN Keycloak and endpoints (VPN clusters), NetBird (workload clusters),
//     provider credentials, lockdown, security apps, then the Git repo and keys.
//     Local skips NetBird, the security apps and Obmondo support.
//   - Print the summary and ask "Looks good?"; No goes round again with the answers pre-filled.
//   - Ask about Obmondo support once the summary is accepted.
//
// dockerErr is what CheckRequirements returned. When it isn't nil, providers
// that need Docker stop right after the provider question.
func ConfigFromPrompt(configsDirectory, clusterName string, dockerErr error) (result PromptResult, returnErr error) {
	detected := autoDetect()
	cfg := defaultPromptedConfig(detected)
	cfg.ConfigsDirectory = configsDirectory

	// Pre-fill the name the operator gave when choosing where this config
	// lives, so the directory and cluster.name agree by default rather than
	// by luck — the directory is what --cluster-name later looks up, and the
	// k8s cluster name is what mgmt-<name> is derived from. An existing
	// config loaded below overrides this.
	if clusterName != "" {
		cfg.ClusterName = clusterName
	}
	state := &promptState{}
	session := &promptSession{
		configsDirectory: configsDirectory,
		detected:         detected,
		cfg:              cfg,
		state:            state,
		dockerErr:        dockerErr,
		// --cluster-name only passes clusterdir's looser check, so a name the prompt would refuse is asked again.
		askClusterName: clusterName == "" || ClusterName(clusterName) != nil,
	}

	// Catch huh's user-abort sentinel at the single ConfigFromPrompt
	// chokepoint so Ctrl+C exits with a friendly one-line message
	// instead of the deeply-wrapped 'Failed preparing config files
	// error=interactive config setup failed: collecting cluster
	// basics: user aborted' chain that bubbles up through Prepare.
	defer exitCleanlyOnAbort(&returnErr, configsDirectory, clusterName, cfg, state)

	if err := session.loadExistingConfigIfRequested(); err != nil {
		return PromptResult{}, err
	}
	if err := session.runPromptLoop(); err != nil {
		return PromptResult{}, err
	}

	// Before expandPaths, so the printed paths keep their ~.
	keys := keysToAdd(cfg)

	// Expand tilde in all file paths so that paths are absolute.
	expandPaths(cfg)

	// The cluster name is only settled once the basics form has run, and
	// starting fresh invites a different one than the directory was chosen
	// for. Writing where we started would drop this config on top of the
	// cluster the operator just chose to leave alone.
	target, err := resolveWriteTarget(configsDirectory, clusterName, cfg.ClusterName)
	if err != nil {
		return PromptResult{}, err
	}
	cfg.ConfigsDirectory = target.ConfigsDirectory

	// 0700 like the directory `config generate` creates: this holds
	// secrets.yaml, and writeFile's own MkdirAll would settle for 0750.
	if err := os.MkdirAll(target.ConfigsDirectory, 0o700); err != nil {
		return PromptResult{}, fmt.Errorf(
			"creating configs directory %s: %w", target.ConfigsDirectory, err)
	}

	if err := writeConfigFiles(target.ConfigsDirectory, cfg); err != nil {
		return PromptResult{}, fmt.Errorf("writing config files: %w", err)
	}
	if err := removePromptState(target.ConfigsDirectory); err != nil {
		return PromptResult{}, fmt.Errorf("removing prompt state: %w", err)
	}

	// With the GitHub App, the keys go on the repo now, so bootstrap finds them there.
	target.GitHubApp = githubapp.Enabled(cfg.KubeaidConfigForkURL) && !cfg.KeysByHand
	if target.GitHubApp {
		target.KeysOnRepo, target.AgentNote, keys = addKeysOnGitHub(cfg, keys)
	}

	// The caller prints these as next steps, under what was written.
	target.DeployKeysStep = deployKeysStep(cfg.KubeaidConfigForkURL, keys)
	target.DeployKeysToAdd = len(keys)
	target.RepoName = repoDisplayName(cfg.KubeaidConfigForkURL)
	target.NetBirdStep = netBirdPolicyStep(cfg)
	return target, nil
}

func defaultPromptedConfig(detected *autoDetectedConfig) *PromptedConfig {
	return &PromptedConfig{
		ClusterType:           constants.ClusterTypeWorkload,
		SSHUsername:           "git",
		KubeaidForkURL:        constants.KubeAidPublicHTTPSURL,
		K8sVersion:            detected.K8sVersion,
		KubePrometheusVersion: detected.KubePrometheusVersion,
		KubeaidVersion:        detected.KubeAidVersion,
		HetznerMode:           "hcloud",
		HetznerHCloudZone:     "eu-central",
		HetznerCPMachineType:  "cax21",
		HetznerRegion:         "hel1",
	}
}

type promptSession struct {
	configsDirectory string
	detected         *autoDetectedConfig
	cfg              *PromptedConfig
	state            *promptState
	dockerErr        error
	// False when the cluster picker in config generate already asked for the name.
	askClusterName bool
	// The step whose header was printed last, so a step with several forms gets one header.
	lastStep string
}

func (s *promptSession) loadExistingConfigIfRequested() error {
	if !ExistingConfigPresent(s.configsDirectory) {
		return nil
	}

	loadExisting, err := confirmLoadExistingConfig(s.configsDirectory)
	if err != nil {
		return fmt.Errorf("confirming existing config load: %w", err)
	}
	if !loadExisting {
		// Starting fresh means the operator is not continuing this config,
		// and the cluster name pre-filled from the directory they landed in
		// is part of it. Clearing it puts the question back on the screen
		// instead of offering the old cluster as the answer — and the name
		// they give then decides where this config is written.
		s.cfg.ClusterName = ""
		s.askClusterName = true
		return nil
	}

	loadedState, stateLoaded, err := loadPromptState(s.configsDirectory)
	if err != nil {
		return fmt.Errorf("loading prompt state: %w", err)
	}
	loadedConfig, err := loadExistingPromptedConfigIfPresent(s.configsDirectory, s.cfg)
	if err != nil {
		return fmt.Errorf("loading existing config: %w", err)
	}

	switch {
	case !loadedConfig:
		*s.state = promptState{}
	case stateLoaded:
		*s.state = loadedState
	default:
		*s.state = completedPromptStateFromValues(s.cfg)
	}

	return nil
}

func (s *promptSession) pickK8sProfileIfNeeded() error {
	if s.state.K8sProfile && s.cfg.K8sVersion != "" {
		return nil
	}

	s.beginStep(stepK8sVersion)
	pickedK8s, err := pickK8sProfile(s.detected, s.cfg.K8sVersion)
	if err != nil {
		return fmt.Errorf("picking K8s profile: %w", err)
	}
	if pickedK8s != "" {
		s.cfg.K8sVersion = pickedK8s
		// Detected for the auto-detected K8s version, so it may not work with the one picked.
		s.cfg.KubePrometheusVersion = kubePrometheusFor(pickedK8s, s.cfg.KubePrometheusVersion)
	}
	s.state.K8sProfile = true

	return nil
}

// adjustLocalK8sVersion moves Local to the newest version K3s has released up to the one picked, or
// local-k0s from a .0 to the .1, and says so, so general.yaml says what the cluster runs. Other
// providers keep the version picked.
func (s *promptSession) adjustLocalK8sVersion() {
	if !isLocal(s.cfg) {
		return
	}
	label, version := "Local", localK8sVersion(s.cfg.K8sVersion)
	why := "K3s has no image for " + s.cfg.K8sVersion + " yet"
	if isLocalK0s(s.cfg) {
		label, version = constants.CloudProviderLocalK0sLabel, k0sK8sVersion(s.cfg.K8sVersion)
		why = "k0s hasn't released " + s.cfg.K8sVersion + " yet"
		if v, err := semver.NewVersion(s.cfg.K8sVersion); err == nil && v.Patch() == 0 {
			why = "k0s releases each Kubernetes version from .1, not " + s.cfg.K8sVersion
		}
	}
	if version == s.cfg.K8sVersion {
		return
	}
	fmt.Printf("  %s runs Kubernetes %s: %s.\n", label, version, why)
	s.cfg.K8sVersion = version
	s.cfg.KubePrometheusVersion = kubePrometheusFor(version, s.cfg.KubePrometheusVersion)
}

func (s *promptSession) runPromptLoop() error {
	for {
		if err := s.runPromptSteps(); err != nil {
			return err
		}
		printSummary(s.cfg, s.state)

		confirmed, err := runConfirm()
		if err != nil {
			return fmt.Errorf("confirming config: %w", err)
		}
		if confirmed {
			if err := s.collectObmondoSupportIfNeeded(); err != nil {
				return err
			}
			return nil
		}

		// Operator picked No — loop back; all cfg fields carry the
		// last-entered values so the form reopens pre-filled.
		*s.state = promptState{}
		s.askClusterName = true
		s.lastStep = ""
	}
}

func (s *promptSession) runPromptSteps() error {
	// Every provider runs the same versions, so the version comes before the provider.
	if err := s.pickK8sProfileIfNeeded(); err != nil {
		return err
	}
	if err := s.collectBasicsIfNeeded(); err != nil {
		return err
	}
	// Local k0s creates no K3D cluster, like bare metal : Docker only builds KubePrometheus.
	if !isLocalK0s(s.cfg) {
		if err := requireDocker(s.cfg.CloudProvider, s.dockerErr); err != nil {
			return err
		}
	}
	s.adjustLocalK8sVersion()
	if err := s.collectClusterAuthIfNeeded(); err != nil {
		return err
	}

	if err := s.collectNetBirdDNSZoneIfNeeded(); err != nil {
		return err
	}

	prompter := prompterForProvider(s.cfg.CloudProvider)
	if err := s.collectProviderCredentialsIfNeeded(prompter); err != nil {
		return err
	}

	// Runs after provider credentials so cfg.HetznerMode is known — lockdown
	// only applies to Hetzner bare-metal / hybrid workload clusters.
	if err := s.collectWorkloadLockdownIfNeeded(); err != nil {
		return err
	}

	if err := s.collectSecurityIfNeeded(); err != nil {
		return err
	}

	if err := s.collectGitSSHIfNeeded(); err != nil {
		return err
	}

	if azure, ok := prompter.(*azurePrompter); ok {
		if err := azure.postProcess(s.cfg); err != nil {
			return err
		}
	}

	return nil
}

func (s *promptSession) collectBasicsIfNeeded() error {
	if s.state.Basics && !missingBasics(s.cfg) {
		return nil
	}

	s.beginStep(stepBasics)
	provider, wasLocalK3d := s.cfg.CloudProvider, isLocalK3d(s.cfg)
	if err := runBasicsFormFn(s.cfg, s.askClusterName); err != nil {
		return fmt.Errorf("collecting cluster basics: %w", err)
	}
	// The security answers' defaults depend on the provider, and Local K3D isn't asked: a new
	// provider, or k3d and k0s swapped, starts from its own defaults, so K3D doesn't silently keep
	// what another provider turned on.
	if provider != "" && (s.cfg.CloudProvider != provider || isLocalK3d(s.cfg) != wasLocalK3d) {
		s.cfg.VulnerabilityScanning = nil
		s.cfg.RuntimeDetection = nil
	}
	s.state.Basics = true

	return nil
}

// runBasicsFormFn is the test seam for the cluster basics form.
var runBasicsFormFn = runBasicsForm

func (s *promptSession) collectClusterAuthIfNeeded() error {
	if s.cfg.ClusterType == constants.ClusterTypeVPN {
		return s.collectVPNConfigIfNeeded()
	}
	// Workload clusters have no Keycloak/OIDC step — access is via the
	// NetBird mesh, collected in collectWorkloadLockdownIfNeeded.
	return nil
}

// collectNetBirdDNSZoneIfNeeded collects the cluster's NetBird configuration.
// VPN clusters host NetBird, so they always supply the required mesh DNS zone.
// Workload clusters are first asked whether they join a mesh at all: on yes
// they give the Management URL, mesh domain and operator API key; on no they
// get no cluster.netbird block and no operator.
func (s *promptSession) collectNetBirdDNSZoneIfNeeded() error {
	if s.cfg.ClusterType == constants.ClusterTypeWorkload {
		return s.collectWorkloadNetBirdIfNeeded()
	}
	return s.collectVPNNetBirdZoneIfNeeded()
}

// collectVPNNetBirdZoneIfNeeded asks a VPN cluster for its required mesh DNS
// zone (NetBird --dns-domain); the zone drives --dns-domain and the apiserver
// cert SAN. Operator-supplied and required.
func (s *promptSession) collectVPNNetBirdZoneIfNeeded() error {
	if s.state.NetBirdDNSZone && netBirdStepDone(s.cfg) {
		return nil
	}

	s.beginStep(stepVPN)
	if err := runNetBirdZoneForm(s.cfg); err != nil {
		return fmt.Errorf("collecting NetBird mesh DNS zone: %w", err)
	}
	s.state.NetBirdDNSZone = true

	return nil
}

// collectWorkloadNetBirdIfNeeded gates a workload cluster's NetBird join. The
// step is marked done even when the operator declines (fields left empty, no
// cluster.netbird block) so a resumed session doesn't re-ask. netBirdStepDone
// re-opens the gate for a legacy zone-only config (zone set, no Mgmt URL) so it
// can't silently render a half netbird block that installs no operator.
func (s *promptSession) collectWorkloadNetBirdIfNeeded() error {
	if s.state.NetBirdDNSZone && netBirdStepDone(s.cfg) {
		return nil
	}

	// A Local K3D cluster rarely joins a mesh, so it isn't asked about one it doesn't have. A mesh it
	// does have, from general.yaml or an earlier answer, gets the join form pre-filled: a half-filled
	// block is finished or cleared there, not kept.
	joined := false
	if !isLocalK3d(s.cfg) || s.cfg.NetBirdDNS != "" {
		s.beginStep(stepNetBird)
		var err error
		if joined, err = runNetBirdJoinForm(s.cfg); err != nil {
			return fmt.Errorf("collecting NetBird mesh join: %w", err)
		}
	}
	if !joined {
		// Clear any values carried in from a resume / edit-loop redo so the
		// decline is authoritative — no cluster.netbird block is rendered.
		s.cfg.NetBirdDNS, s.cfg.NetBirdDNSZone, s.cfg.NetBirdAPIKey = "", "", ""
		s.state.NetBirdDNSZone = true
		return nil
	}
	s.cfg.NetBirdDNS = strings.TrimSpace(s.cfg.NetBirdDNS)
	s.cfg.NetBirdDNSZone = strings.TrimSpace(s.cfg.NetBirdDNSZone)
	s.cfg.NetBirdAPIKey = strings.TrimSpace(s.cfg.NetBirdAPIKey)
	s.state.NetBirdDNSZone = true

	return nil
}

func (s *promptSession) collectVPNConfigIfNeeded() error {
	if !s.state.VPNKeycloak || missingVPNKeycloak(s.cfg) {
		s.beginStep(stepVPN)
		if err := runVPNKeycloakForm(s.cfg); err != nil {
			return fmt.Errorf("collecting VPN Keycloak setup: %w", err)
		}
		s.state.VPNKeycloak = true
	}

	applyVPNDefaults(s.cfg)

	if !s.state.VPNEndpoints || missingVPNEndpoints(s.cfg) {
		s.beginStep(stepVPN)
		if err := runVPNEndpointsForm(s.cfg); err != nil {
			return fmt.Errorf("collecting VPN endpoints: %w", err)
		}
		s.state.VPNEndpoints = true
	}

	s.cfg.KeycloakRealm = deriveRealmFromDNS(s.cfg.KeycloakDNS)

	return nil
}

// collectWorkloadLockdownIfNeeded asks workload Hetzner bare-metal / hybrid
// clusters that joined a NetBird mesh whether to apply the Host Firewall (CCNP)
// at bootstrap. The Mgmt DNS + API key were already collected by the NetBird
// join form. Clusters not on a mesh, or on other providers, skip lockdown.
func (s *promptSession) collectWorkloadLockdownIfNeeded() error {
	if s.cfg.ClusterType != constants.ClusterTypeWorkload {
		return nil
	}
	if s.state.WorkloadLockdown {
		return nil
	}
	// Lockdown only matters on the mesh: the Host Firewall closes the public
	// NIC and cluster access falls back to NetBird. A cluster that declined the
	// mesh (no Mgmt endpoint) has nothing to fall back to.
	if s.cfg.NetBirdDNS == "" {
		s.state.WorkloadLockdown = true
		return nil
	}
	if !hetznerUsesBareMetal(s.cfg.HetznerMode) {
		s.state.WorkloadLockdown = true
		return nil
	}

	s.beginStep(stepSecurity)
	if err := runLockdownForm(s.cfg); err != nil {
		return fmt.Errorf("collecting lockdown config: %w", err)
	}
	s.state.WorkloadLockdown = true

	return nil
}

func (s *promptSession) collectProviderCredentialsIfNeeded(prompter ProviderPrompter) error {
	if s.state.ProviderCredentials && !missingProviderPromptConfig(s.cfg) {
		return nil
	}

	if title := providerStepTitle(s.cfg.CloudProvider); title != "" {
		s.beginStep(title)
	}
	if err := prompter.RunCredentialsForm(s.cfg, s.detected); err != nil {
		return fmt.Errorf("collecting provider credentials: %w", err)
	}
	s.state.ProviderCredentials = true

	return nil
}

func (s *promptSession) collectGitSSHIfNeeded() error {
	if s.state.GitSSH && !missingGitSSH(s.cfg) {
		s.cfg.KeysByHand, s.cfg.AgentPushKey = s.state.KeysByHand, s.state.AgentPushKey
		return nil
	}

	s.beginStep(stepGit)
	for {
		err := runGitSSHForm(s.cfg, s.detected)
		// A full disk or read-only folder shouldn't cost the answers to every earlier step.
		if errors.Is(err, errKeyNotWritten) {
			fmt.Fprintf(os.Stderr, "\n  %v\n  Pick another path.\n", err)
			continue
		}
		if err != nil {
			return fmt.Errorf("collecting Git/SSH config: %w", err)
		}
		s.state.GitSSH = true
		s.state.KeysByHand, s.state.AgentPushKey = s.cfg.KeysByHand, s.cfg.AgentPushKey
		return nil
	}
}

func (s *promptSession) collectObmondoSupportIfNeeded() error {
	if s.state.ObmondoSupport && !missingObmondoSupportConfig(s.cfg) {
		return nil
	}
	// Not asked for Local K3D, unless general.yaml turns support on without the cert and key it needs.
	if isLocalK3d(s.cfg) && !missingObmondoSupportConfig(s.cfg) {
		s.state.ObmondoSupport = true
		return nil
	}

	s.beginStep(stepObmondo)
	if err := runObmondoSupportFormFn(s.cfg); err != nil {
		return fmt.Errorf("collecting Obmondo support config: %w", err)
	}
	s.state.ObmondoSupport = true

	return nil
}

// collectSecurityIfNeeded asks which optional security Apps to deploy. Applies
// to every cluster type — CVEs and runtime events are not provider-specific.
func (s *promptSession) collectSecurityIfNeeded() error {
	if s.state.Security {
		return nil
	}
	// Local K3D doesn't ask: on a laptop both stay off, and general.yaml turns them on.
	if isLocalK3d(s.cfg) {
		vulnerabilityScanning, runtimeDetection := securityDefaults(s.cfg)
		s.cfg.VulnerabilityScanning = &vulnerabilityScanning
		s.cfg.RuntimeDetection = &runtimeDetection
		s.state.Security = true
		return nil
	}
	s.beginStep(stepSecurity)
	if err := runSecurityFormFn(s.cfg); err != nil {
		return fmt.Errorf("collecting security config: %w", err)
	}
	s.state.Security = true

	return nil
}

// runSecurityFormFn is the test seam for the security form.
var runSecurityFormFn = runSecurityForm

// runObmondoSupportFormFn is the test seam for the Obmondo support form.
var runObmondoSupportFormFn = runObmondoSupportForm

// runSecurityForm asks which optional security Apps to deploy.
//
// Risk-exposure monitoring defaults to yes: it is two lightweight workloads
// and the alert it enables only fires when a fix is actually available.
// Runtime detection defaults to no — Tetragon is a per-node DaemonSet and,
// without TracingPolicy resources, produces an event stream rather than
// alerts.
// securityDefaults is where the security questions start: the config's answers when it has them,
// else on for risk scans and off for Tetragon. Local K3D isn't asked and keeps both off: on a laptop,
// trivy-operator scanning every image and Tetragon watching every process cost more than most people want.
func securityDefaults(cfg *PromptedConfig) (vulnerabilityScanning, runtimeDetection bool) {
	vulnerabilityScanning = !isLocalK3d(cfg)
	if cfg.VulnerabilityScanning != nil {
		vulnerabilityScanning = *cfg.VulnerabilityScanning
	}
	if cfg.RuntimeDetection != nil {
		runtimeDetection = *cfg.RuntimeDetection
	}
	return vulnerabilityScanning, runtimeDetection
}

func runSecurityForm(cfg *PromptedConfig) error {
	vulnerabilityScanning, runtimeDetection := securityDefaults(cfg)

	if err := ui.NewForm(
		huh.NewGroup(
			ui.NewConfirm().
				Title("Enable risk exposure monitoring?").
				Description("Deploys trivy-operator and version-checker together.\n"+
					"Alerts when a running image has fixable Critical/High CVEs\n"+
					"AND a newer tag exists upstream — so every alert has an\n"+
					"upgrade you can actually apply.").
				Affirmative("Yes").
				Negative("No").
				Value(&vulnerabilityScanning),
		).Description(docsLink("reference/config-reference.md#securityconfig")),
		huh.NewGroup(
			ui.NewConfirm().
				Title("Enable runtime detection (Tetragon)?").
				Description("eBPF process, network and file events from every node,\n"+
					"exported to your log stack. Observability-only until you\n"+
					"apply TracingPolicy resources.\n\n"+
					"Needs a BTF-enabled kernel (>= 5.4) on every node.").
				Affirmative("Yes").
				Negative("No").
				Value(&runtimeDetection),
		).Description(docsLink("reference/config-reference.md#securityconfig")),
	).Run(); err != nil {
		return err
	}

	cfg.VulnerabilityScanning = &vulnerabilityScanning
	cfg.RuntimeDetection = &runtimeDetection

	return nil
}

// runLockdownForm is the test seam for the workload lockdown form.
var runLockdownForm = runWorkloadLockdownForm

// runWorkloadLockdownForm asks whether to lock the cluster down with the Host
// Firewall (CCNP) at bootstrap. Mesh access (Mgmt DNS + API key) is collected
// earlier by the NetBird join form, so this only records the lockdown choice.
func runWorkloadLockdownForm(cfg *PromptedConfig) error {
	lockdown := false
	if err := ui.NewForm(
		huh.NewGroup(
			ui.NewConfirm().
				Title("Lock down this cluster with the Host Firewall (CCNP)?").
				Description("Lock this cluster down at the end of bootstrap: a host-firewall\n" +
					"CiliumClusterwideNetworkPolicy restricts every node's public\n" +
					"interface, and cluster access goes through the NetBird mesh\n" +
					"(the netbird-operator clusterProxy).").
				Affirmative("Yes").
				Negative("No").
				Value(&lockdown),
		).Description(docsLink("reference/config-reference.md#clusterconfig")),
	).Run(); err != nil {
		return err
	}
	cfg.Lockdown = &lockdown

	return nil
}

// netBirdPolicyStep is the next step that lets the operator's laptop reach a locked-down workload
// cluster over the NetBird mesh. nil for VPN clusters and workload clusters that didn't lock down.
func netBirdPolicyStep(cfg *PromptedConfig) *ui.Step {
	if cfg.ClusterType != constants.ClusterTypeWorkload || !cfg.LockdownValue() {
		return nil
	}
	return &ui.Step{
		Text: "Let your laptop reach the cluster through NetBird:",
		Body: []string{
			"     In https://" + cfg.NetBirdDNS + "/, add a policy that lets your laptop's group",
			"     reach the cluster's routing peers, usually the group \"k8s-" + cfg.ClusterName + "\", on TCP 6443.",
		},
	}
}

// runBasicsForm asks for the provider, the cluster name unless askName is false, and the cluster kind.
func runBasicsForm(cfg *PromptedConfig, askName bool) error {
	const (
		optVPN      = "A new VPN cluster (Phase 0 — hosts Keycloak + NetBird mesh)"
		optWorkload = "A workload cluster (joins a NetBird mesh; optional lockdown)"
	)

	clusterKindChoice := optWorkload
	if cfg.ClusterType == constants.ClusterTypeVPN {
		clusterKindChoice = optVPN
	}

	providerChoice := cfg.CloudProvider
	if isLocalK0s(cfg) {
		providerChoice = localK0sChoice
	}

	clusterKindGroup := huh.NewGroup(
		huh.NewSelect[string]().
			Title("What are you setting up?").
			Options(
				huh.NewOption(optWorkload, optWorkload),
				huh.NewOption(optVPN, optVPN),
			).
			Value(&clusterKindChoice),
	).Description(docsLink("architecture/netbird-vpn-architecture.md")).WithHideFunc(func() bool {
		// VPN clusters are only supported on Hetzner today.
		return providerChoice != constants.CloudProviderHetzner
	})

	providerOptions := []huh.Option[string]{
		huh.NewOption(constants.CloudProviderAWS, constants.CloudProviderAWS),
		huh.NewOption(constants.CloudProviderAzure, constants.CloudProviderAzure),
		huh.NewOption(constants.CloudProviderHetzner, constants.CloudProviderHetzner),
		// BYOH: Bring Your Own Host. clusteraid installs Kubernetes on the operator's own machines.
		huh.NewOption(constants.CloudProviderBYOH+" (Ubuntu servers you already have, experimental)", constants.CloudProviderBYOH),
		huh.NewOption(constants.CloudProviderLocalLabel+" ("+constants.CloudProviderLocalDescription+")", constants.CloudProviderLocal),
	}
	// k0s runs on Linux only.
	if hostOS == "linux" {
		providerOptions = append(providerOptions,
			huh.NewOption(constants.CloudProviderLocalK0sLabel+" ("+constants.CloudProviderLocalK0sDescription+")", localK0sChoice))
	}
	// Last: nobody should pick it for a new cluster.
	providerOptions = append(providerOptions,
		huh.NewOption(constants.CloudProviderBareMetal+" (KubeOne, deprecated)", constants.CloudProviderBareMetal))

	basics := []huh.Field{
		huh.NewSelect[string]().
			Title("Cloud provider:").
			Options(providerOptions...).
			Value(&providerChoice),
	}
	if askName {
		basics = append(basics, huh.NewInput().
			Title("Cluster name:").
			Description("Lowercase letters, digits and '-'. No dots — the name becomes a DNS label (NetBird peer k8s-<name>, HCloud / Robot resource names).").
			Value(&cfg.ClusterName).
			Validate(clusterName))
	}

	err := ui.NewForm(
		huh.NewGroup(basics...).Description(docsLink("setup/README.md")),
		clusterKindGroup,
	).Run()
	if err != nil {
		return err
	}

	cfg.CloudProvider, cfg.LocalDistribution = providerChoice, ""
	if providerChoice == localK0sChoice {
		cfg.CloudProvider, cfg.LocalDistribution = constants.CloudProviderLocal, constants.LocalDistributionK0s
	}

	switch {
	case cfg.CloudProvider != constants.CloudProviderHetzner:
		cfg.ClusterType = constants.ClusterTypeWorkload
	case clusterKindChoice == optVPN:
		cfg.ClusterType = constants.ClusterTypeVPN
	default:
		cfg.ClusterType = constants.ClusterTypeWorkload
	}

	return nil
}

// applyVPNDefaults fills NetBirdDNS, ControlPlaneEndpoint, and ACMEEmail from
// KeycloakDNS when those fields are currently empty (first run) or when
// KeycloakDNS has changed (edit loop). On an edit loop the operator may have
// already typed custom values — we don't overwrite non-empty custom values
// unless they look like they were auto-derived from the old KeycloakDNS.
func applyVPNDefaults(cfg *PromptedConfig) {
	base := stripFirstLabel(cfg.KeycloakDNS)
	if base == "" {
		return
	}
	if cfg.NetBirdDNS == "" {
		cfg.NetBirdDNS = "netbird." + base
	}
	if cfg.ControlPlaneEndpoint == "" {
		cfg.ControlPlaneEndpoint = "api." + base
	}
	if cfg.ACMEEmail == "" {
		cfg.ACMEEmail = deriveACMEEmailFromDNS(base)
	}
}

// runVPNKeycloakForm asks for the Keycloak mode and DNS.
func runVPNKeycloakForm(cfg *PromptedConfig) error {
	const (
		optManaged  = "managed (clusteraid installs Keycloak on this cluster)"
		optExternal = "external (use my existing Keycloak elsewhere)"
	)

	keycloakModeChoice := optManaged
	if cfg.KeycloakMode == constants.KeycloakModeExternal {
		keycloakModeChoice = optExternal
	}

	fields := []huh.Field{
		huh.NewSelect[string]().
			Title("Keycloak mode:").
			Options(
				huh.NewOption(optManaged, optManaged),
				huh.NewOption(optExternal, optExternal),
			).
			Value(&keycloakModeChoice),
		huh.NewInput().
			Title("Keycloak DNS (e.g. keycloak.vpn.acme.com):").
			Value(&cfg.KeycloakDNS).
			Validate(nonEmpty),
	}

	// Only show the client-secret field when external mode is selected; we
	// can't use WithHideFunc here because it's per-group not per-field, so
	// we collect the secret in a separate one-field form run after mode is known.
	err := ui.NewForm(
		huh.NewGroup(fields...).
			Title("VPN — Keycloak setup").
			Description(docsLink("architecture/keycloak-bootstrap.md")),
	).Run()
	if err != nil {
		return err
	}

	if keycloakModeChoice == optManaged {
		cfg.KeycloakMode = constants.KeycloakModeManaged
	} else {
		cfg.KeycloakMode = constants.KeycloakModeExternal
	}

	// Collect the external client secret in its own run so it can be
	// shown only when the mode is external — huh has no per-field hide.
	if cfg.KeycloakMode == constants.KeycloakModeExternal {
		return ui.NewForm(
			huh.NewGroup(
				huh.NewNote().
					Title("External Keycloak as NetBird's IdP").
					Description("Your Keycloak must be set up as NetBird's identity provider —\n"+
						"follow https://docs.netbird.io/selfhosted/identity-providers/keycloak\n"+
						"(the netbird-backend client and its secret come from that setup)."),
				huh.NewInput().
					Title("netbird-backend client secret (from your external Keycloak):").
					EchoMode(huh.EchoModePassword).
					Value(&cfg.NetBirdBackendClientSecret).
					Validate(nonEmpty),
			).Title("VPN — external Keycloak secret").Description(docsLink("architecture/keycloak-bootstrap.md")),
		).Run()
	}

	return nil
}

// runVPNEndpointsForm asks for the NetBird DNS, control plane endpoint and ACME email.
// These are pre-filled by applyVPNDefaults before this form renders.
func runVPNEndpointsForm(cfg *PromptedConfig) error {
	return ui.NewForm(
		huh.NewGroup(
			huh.NewInput().
				Title("NetBird Mgmt DNS (e.g. netbird.vpn.acme.com):").
				Value(&cfg.NetBirdDNS).
				Validate(nonEmpty),
			huh.NewInput().
				Title("Control-plane endpoint FQDN (e.g. api.vpn.acme.com):").
				Value(&cfg.ControlPlaneEndpoint).
				Validate(nonEmpty),
			huh.NewInput().
				Title("ACME email for Let's Encrypt (e.g. ops@acme.com):").
				Value(&cfg.ACMEEmail).
				Validate(nonEmpty),
		).Title("VPN — endpoints").Description(docsLink("architecture/hetzner-hcloud-vpn-cluster.md")),
	).Run()
}

// runNetBirdZoneForm is the test seam for the VPN mesh DNS zone form.
var runNetBirdZoneForm = runNetBirdDNSZoneForm

// runNetBirdJoinForm is the test seam for the workload NetBird join gate.
var runNetBirdJoinForm = runWorkloadNetBirdJoinForm

// netBirdJoinDefault picks the join-gate confirm's default from cfg so an
// edit-loop redo (runPromptLoop resets state but keeps cfg) preserves the
// operator's earlier choice: previously joined (dns/zone set) → Yes, fresh or
// previously declined → No.
func netBirdJoinDefault(cfg *PromptedConfig) bool {
	return cfg.NetBirdDNS != "" || cfg.NetBirdDNSZone != ""
}

// netBirdZoneValidator validates the mesh DNS zone (NetBird --dns-domain):
// non-empty and distinct from the control-plane and Mgmt domains. NetBird
// rejects a --dns-domain that collides with a real service domain (domain
// mismatch), so it can't be the apiserver endpoint or the Mgmt domain.
func netBirdZoneValidator(cfg *PromptedConfig) func(string) error {
	return func(s string) error {
		if err := nonEmpty(s); err != nil {
			return err
		}
		switch s {
		case cfg.ControlPlaneEndpoint:
			return fmt.Errorf("must differ from the control-plane endpoint (%s)", cfg.ControlPlaneEndpoint)
		case cfg.NetBirdDNS:
			return fmt.Errorf("must differ from the NetBird Mgmt domain (%s)", cfg.NetBirdDNS)
		}
		return nil
	}
}

// runNetBirdDNSZoneForm asks a VPN cluster for the required mesh DNS zone
// (NetBird --dns-domain). Operator-supplied, no pre-filled default.
func runNetBirdDNSZoneForm(cfg *PromptedConfig) error {
	return ui.NewForm(
		huh.NewGroup(
			huh.NewInput().
				Title("Internal domain for apps on the VPN (e.g. mesh.acme.com):").
				Description("Apps exposed over the VPN are reachable under this domain. Must differ from the control-plane and Mgmt domains.").
				Value(&cfg.NetBirdDNSZone).
				Validate(netBirdZoneValidator(cfg)),
		).Title("NetBird — internal apps domain"),
	).Run()
}

// runWorkloadNetBirdJoinForm asks whether a workload cluster joins a NetBird
// mesh. On yes it collects the Management URL, the internal-apps mesh domain
// (NetBird --dns-domain) and the operator's service-user API key — with the
// same dashboard token-creation steps the lockdown form used to show. On no it
// collects nothing: the cluster renders no cluster.netbird block and installs
// no netbird-operator. Returns whether the cluster joined.
func runWorkloadNetBirdJoinForm(cfg *PromptedConfig) (bool, error) {
	joining := netBirdJoinDefault(cfg)
	if err := ui.NewForm(
		huh.NewGroup(
			ui.NewConfirm().
				Title("Is this cluster joining a NetBird mesh?").
				Description("Join this cluster to an existing NetBird mesh so the\n" +
					"netbird-operator can reach and expose it over the VPN.\n" +
					"Skip this if the cluster isn't on a NetBird mesh.").
				Affirmative("Yes").
				Negative("No").
				Value(&joining),
		).Description(docsLink("architecture/netbird-vpn-architecture.md")),
	).Run(); err != nil {
		return false, err
	}
	if !joining {
		return false, nil
	}

	steps := fmt.Sprintf(
		"clusteraid needs your NetBird Management endpoint and a service-user\n"+
			"API token so the netbird-operator can join this cluster to the mesh.\n\n"+
			"Create the token in the NetBird dashboard:\n"+
			"  https://<netbird-mgmt-dns>/  →  Team  →  Service Users  →  + Create Service User\n"+
			"    Name:  k8s-operator        Role:  Admin\n"+
			"  From the new user's row  →  ⋮  →  Tokens  →  + Generate Token\n"+
			"    Name:  kubeaid-%s   Expiration:  the longest offered\n"+
			"    (the token is shown only once — copy it)",
		cfg.ClusterName,
	)
	if err := ui.NewForm(
		huh.NewGroup(
			huh.NewNote().
				Title("NetBird operator API key").
				Description(steps),
			huh.NewInput().
				Title("NetBird Management URL (e.g. netbird.vpn.acme.com):").
				Value(&cfg.NetBirdDNS).
				Validate(nonEmpty),
			huh.NewInput().
				Title("Internal domain for apps on the mesh (e.g. mesh.acme.com):").
				Description("Apps exposed over the VPN are reachable under this domain. Must differ from the Mgmt domain.").
				Value(&cfg.NetBirdDNSZone).
				Validate(netBirdZoneValidator(cfg)),
			huh.NewInput().
				Title("NetBird service-user token:").
				EchoMode(huh.EchoModePassword).
				Value(&cfg.NetBirdAPIKey).
				Validate(nonEmpty),
		).Title("NetBird — mesh join").Description(docsLink("architecture/netbird-vpn-architecture.md")),
	).Run(); err != nil {
		return false, err
	}

	return true, nil
}

// gitSSHFormPlan is which of the step's key questions are still open.
type gitSSHFormPlan struct {
	deployKey bool
	pushKey   bool
}

// planGitSSHForm skips the key questions general.yaml already answers, since the step re-runs when any field is missing.
func planGitSSHForm(cfg *PromptedConfig) (gitSSHFormPlan, error) {
	deployKeyConfigured, err := configuredSSHKeyPath(
		"cluster.argoCD.deployKeys.kubeaidConfig.privateKeyFilePath",
		cfg.KubeaidConfigDeployKeyPath,
	)
	if err != nil {
		return gitSSHFormPlan{}, err
	}

	pushKeyConfigured, err := configuredSSHKeyPath("git.privateKeyFilePath", cfg.SSHKeyPath)
	if err != nil {
		return gitSSHFormPlan{}, err
	}

	return gitSSHFormPlan{
		deployKey: !deployKeyConfigured,
		pushKey:   !cfg.UseSSHAgent && !pushKeyConfigured,
	}, nil
}

// foundKey is the key file an earlier run left at newKeyPath, "" when there's none or the config
// names its own key.
func foundKey(newKeyPath, configuredPath string) string {
	if configuredPath == "" && validateNewKeyPath(newKeyPath) != nil {
		return newKeyPath
	}
	return ""
}

// freeKeyPath is keyPath-2, keyPath-3 and so on, the first that no file has taken.
func freeKeyPath(keyPath string) string {
	for i := 2; i < 100; i++ {
		if candidate := fmt.Sprintf("%s-%d", keyPath, i); validateNewKeyPath(candidate) == nil {
			return candidate
		}
	}
	return keyPath
}

// keyOptions always recommends a new key. It works with any repo, and an earlier run's key may still
// be sealed in an old cluster, which could then read the new repo. A key an earlier run left at the
// default path comes second, for a re-run against a repo that has it already.
func keyOptions(foundPath string) []huh.Option[string] {
	existing := "Use a key file I already have"
	if foundPath != "" {
		existing = "Use the key from an earlier run: " + foundPath
	}
	return []huh.Option[string]{
		huh.NewOption("Create a new key (recommended)", keyCreate),
		huh.NewOption(existing, keyExisting),
	}
}

func keyPathGroups(choice, newPath, existingPath *string, newTitle, existingTitle string,
	validateNew, validateExisting func(string) error,
) []*huh.Group {
	return []*huh.Group{
		huh.NewGroup(
			huh.NewInput().
				Title(newTitle).
				Description("Any folder works, /root/.ssh too when you run as root. Keep the file: clusteraid reads it at bootstrap and later.").
				Value(newPath).
				Validate(validateNew),
		).WithHideFunc(func() bool { return *choice != keyCreate }),
		huh.NewGroup(
			huh.NewInput().
				Title(existingTitle).
				Value(existingPath).
				Validate(validateExisting),
		).WithHideFunc(func() bool { return *choice != keyExisting }),
	}
}

// runGitSSHForm asks for the repo and keys. Both keys are deploy keys of the one repo, so no key with access to the whole account is needed.
// With the GitHub App in the build, a repo on GitHub is picked from a list and its keys made for the operator.
func runGitSSHForm(cfg *PromptedConfig, detected *autoDetectedConfig) error {
	plan, err := planGitSSHForm(cfg)
	if err != nil {
		return err
	}
	if githubapp.ClientID != "" {
		onGitHub, err := runGitHubForm(cfg, detected, plan)
		if err != nil {
			return err
		}
		if onGitHub {
			populateGitKnownHosts(cfg)
			return nil
		}
	}
	if err := runRepoAndKeysForm(cfg, detected, plan, true); err != nil {
		return err
	}
	// Auto-populate git.knownHosts for self-hosted forge URLs whose
	// host keys aren't shipped in the embedded common-providers
	// list. Silent for HTTPS / public-forge URLs.
	populateGitKnownHosts(cfg)
	return nil
}

// repoURLField asks for the repo's SSH URL.
func repoURLField(cfg *PromptedConfig) huh.Field {
	description := "No repo yet? Create an empty, private one: " + keysLinkStyle.Render("https://github.com/new") + "\n" +
		"Then paste its SSH URL here."
	placeholder := "git@github.com:YOUR_USER/kubeaid-config.git"
	// With the GitHub App, the operator who gets here said the repo is on another server.
	if githubapp.ClientID != "" {
		description = "Create an empty, private repo there first, then paste its SSH URL. You need to be its admin."
		placeholder = "git@gitlab.example.com:YOUR_USER/kubeaid-config.git"
	}
	return huh.NewInput().
		Title("Your kubeaid-config repo:").
		Description(description).
		Placeholder(placeholder).
		Value(&cfg.KubeaidConfigForkURL).
		Validate(validateKubeaidConfigRepoURL)
}

// runRepoAndKeysForm asks for the repo's SSH URL when askRepo is set, and the key files the plan needs.
// Without askRepo it's the GitHub path's "Choose the key files myself", where the SSH agent has its own
// option already.
func runRepoAndKeysForm(cfg *PromptedConfig, detected *autoDetectedConfig, plan gitSSHFormPlan, askRepo bool) error {
	// huh seeds each field from the value its pointer holds when the field is
	// built, so the defaults are set first.
	deployKeyChoice, pushKeyChoice := keyCreate, keyCreate
	newDeployKeyPath := "~/.ssh/" + configpkg.ClusterKeyName(cfg.ClusterName, "argocd")
	foundDeployKey := foundKey(newDeployKeyPath, cfg.KubeaidConfigDeployKeyPath)
	existingDeployKeyPath := cmp.Or(foundDeployKey, cfg.KubeaidConfigDeployKeyPath)
	newPushKeyPath := "~/.ssh/" + configpkg.ClusterKeyName(cfg.ClusterName, "push")
	foundPushKey := foundKey(newPushKeyPath, cfg.SSHKeyPath)
	existingPushKeyPath := cmp.Or(foundPushKey, cfg.SSHKeyPath)
	// An earlier run's key holds the default path, so a new key gets a free one.
	if foundDeployKey != "" {
		newDeployKeyPath = freeKeyPath(newDeployKeyPath)
	}
	if foundPushKey != "" {
		newPushKeyPath = freeKeyPath(newPushKeyPath)
	}

	// The push key fields come after the ArgoCD ones, so they check against its answer.
	argoCDKeyPath := func() string {
		switch {
		case !plan.deployKey:
			return cfg.KubeaidConfigDeployKeyPath
		case deployKeyChoice == keyCreate:
			return newDeployKeyPath
		default:
			return existingDeployKeyPath
		}
	}
	notArgoCDKey := func(validate func(string) error) func(string) error {
		return func(keyPath string) error {
			if utils.SamePath(keyPath, argoCDKeyPath()) {
				return errSameKey
			}
			return validate(keyPath)
		}
	}

	var fields []huh.Field
	if askRepo {
		fields = append(fields, repoURLField(cfg))
	}
	if plan.deployKey {
		fields = append(fields, huh.NewSelect[string]().
			Title("ArgoCD deploy key:").
			Description("ArgoCD's own read-only key. It's stored in the cluster, so not your SSH agent.").
			Options(keyOptions(foundDeployKey)...).
			Value(&deployKeyChoice))
	}
	if plan.pushKey {
		options := keyOptions(foundPushKey)
		if askRepo && detected.SSHAgentAvail {
			options = append(options, huh.NewOption("Use my SSH agent", keyAgent))
		}
		fields = append(fields, huh.NewSelect[string]().
			Title("Push key:").
			Description("clusteraid pushes with a key that can write to this repo only.").
			Options(options...).
			Value(&pushKeyChoice))
	}

	if len(fields) == 0 {
		return nil
	}
	firstGroup := huh.NewGroup(fields...).Title("Key files")
	if askRepo {
		firstGroup = huh.NewGroup(fields...).Title("Git / SSH").Description(docsLink("setup/git-ssh-keys.md"))
	}
	groups := []*huh.Group{firstGroup}
	if plan.deployKey {
		groups = append(groups, keyPathGroups(&deployKeyChoice, &newDeployKeyPath, &existingDeployKeyPath,
			"Save the new ArgoCD deploy key as:", "ArgoCD deploy key's private key file:",
			validateNewKeyPath, validateDeployKeyPath)...)
	}
	if plan.pushKey {
		groups = append(groups, keyPathGroups(&pushKeyChoice, &newPushKeyPath, &existingPushKeyPath,
			"Save the new push key as:", "Push key's private key file:",
			notArgoCDKey(validateNewKeyPath), notArgoCDKey(validatePushKeyPath))...)
	}

	if err := ui.NewForm(groups...).Run(); err != nil {
		return err
	}
	// A GitHub address from the browser becomes its SSH URL. An SSH URL stays as it is.
	cfg.KubeaidConfigForkURL = sshRepoURL(cfg.KubeaidConfigForkURL)

	if plan.deployKey {
		cfg.KubeaidConfigDeployKeyPath = existingDeployKeyPath
		if deployKeyChoice == keyCreate {
			if err := createClusterKey(newDeployKeyPath, configpkg.DeployKeyTitle(newDeployKeyPath, cfg.ClusterName, "argocd")); err != nil {
				return err
			}
			cfg.KubeaidConfigDeployKeyPath = newDeployKeyPath
		}
	}
	if plan.pushKey {
		cfg.SSHKeyPath = existingPushKeyPath
		switch pushKeyChoice {
		case keyCreate:
			if err := createClusterKey(newPushKeyPath, configpkg.DeployKeyTitle(newPushKeyPath, cfg.ClusterName, "push")); err != nil {
				return err
			}
			cfg.SSHKeyPath = newPushKeyPath
		case keyAgent:
			cfg.UseSSHAgent = true
			cfg.SSHKeyPath = ""
		}
	}
	return nil
}

func runObmondoSupportForm(cfg *PromptedConfig) error {
	obmondoSupport := obmondoSupportEnabled(cfg)
	if err := ui.NewForm(
		huh.NewGroup(
			ui.NewConfirm().
				Title("Do you want Obmondo support?").
				Affirmative("Yes").
				Negative("No").
				Value(&obmondoSupport),
		).Description(docsLink("reference/config-reference.md#generalconfig")),
	).Run(); err != nil {
		return err
	}
	if !obmondoSupport {
		cfg.Obmondo = nil
		return nil
	}

	obmondo := ensureObmondoConfig(cfg)
	obmondo.Monitoring = true

	return ui.NewForm(
		huh.NewGroup(
			huh.NewInput().
				Title("Obmondo mTLS cert path:").
				Value(&obmondo.CertPath).
				Validate(validateObmondoCertPath),
			huh.NewInput().
				Title("Obmondo mTLS key path:").
				Value(&obmondo.KeyPath).
				Validate(func(keyPath string) error {
					return validateObmondoKeyPath(obmondo.CertPath, keyPath)
				}),
		).Title("Obmondo support details").Description(docsLink("reference/config-reference.md#generalconfig")),
	).Run()
}

func obmondoSupportEnabled(cfg *PromptedConfig) bool {
	return cfg.Obmondo != nil && cfg.Obmondo.Monitoring
}

func ensureObmondoConfig(cfg *PromptedConfig) *configpkg.ObmondoConfig {
	if cfg.Obmondo == nil {
		cfg.Obmondo = &configpkg.ObmondoConfig{}
	}
	return cfg.Obmondo
}

// runConfirm shows the "Looks good?" confirm and returns the operator's choice.
func runConfirm() (bool, error) {
	confirmed := true
	err := ui.NewForm(
		huh.NewGroup(
			ui.NewConfirm().
				Title("Looks good?").
				Value(&confirmed),
		),
	).Run()
	if err != nil {
		return false, err
	}
	return confirmed, nil
}

// writeConfigFiles renders the config templates with prompted values and writes them to disk.
func writeConfigFiles(configsDirectory string, cfg *PromptedConfig) error {
	general, secrets, err := Render(cfg)
	if err != nil {
		return err
	}

	generalPath := path.Join(configsDirectory, "general.yaml")
	if err := writeFile(generalPath, general, 0o600); err != nil {
		return fmt.Errorf("writing general config: %w", err)
	}

	secretsPath := path.Join(configsDirectory, "secrets.yaml")
	if err := writeFile(secretsPath, secrets, 0o600); err != nil {
		return fmt.Errorf("writing secrets config: %w", err)
	}

	return nil
}

func isLocal(cfg *PromptedConfig) bool {
	return cfg.CloudProvider == constants.CloudProviderLocal
}

// localK0sChoice is Local k0s in the provider question : cloud.local with distribution k0s.
const localK0sChoice = constants.CloudProviderLocalK0sLabel

// hostOS is the OS clusteraid runs on. Tests replace it.
var hostOS = runtime.GOOS

func isLocalK0s(cfg *PromptedConfig) bool {
	return isLocal(cfg) && cfg.LocalDistribution == constants.LocalDistributionK0s
}

// isLocalK3d is Local in Docker, a throwaway cluster on a laptop : it skips the NetBird, security
// and Obmondo support questions. Local k0s, a cluster someone keeps, is asked them.
func isLocalK3d(cfg *PromptedConfig) bool {
	return isLocal(cfg) && !isLocalK0s(cfg)
}

const docsBaseURL = "https://github.com/Obmondo/clusteraid/blob/main/docs/"

// docsPages names each docs page the questions link to, so the link reads as a title, not a URL.
var docsPages = map[string]string{
	"setup/README.md":       "Setup guide",
	"setup/git-ssh-keys.md": "Git and SSH keys",
	"setup/local-k3d.md#reach-the-cluster-from-your-lan": "Reach the cluster from your LAN",
	"reference/kubernetes-version-support.md":            "Kubernetes versions",
	"reference/config-reference.md#awsconfig":            "AWS settings",
	"reference/config-reference.md#azureconfig":          "Azure settings",
	"reference/config-reference.md#hetznerconfig":        "Hetzner settings",
	"reference/config-reference.md#securityconfig":       "Security settings",
	"reference/config-reference.md#clusterconfig":        "Cluster settings",
	"reference/config-reference.md#generalconfig":        "Config reference",
	"architecture/keycloak-bootstrap.md":                 "Keycloak setup",
	"architecture/hetzner-hcloud-vpn-cluster.md":         "VPN cluster on Hetzner",
	"architecture/netbird-vpn-architecture.md":           "NetBird and VPN clusters",
	"setup/local-k0s.md#reach-the-cluster-from-your-lan": "Reach the cluster from your LAN",
}

// docsLink goes in a question group's description: the page's title, as a link terminals open on
// Ctrl/Cmd+click. A terminal without link support shows just the title.
func docsLink(path string) string {
	title, ok := docsPages[path]
	if !ok {
		title = path
	}
	return "Docs: " + ui.Link(docsBaseURL+path, title+" ↗")
}

const (
	stepBasics     = "Cluster basics"
	stepK8sVersion = "Kubernetes version"
	stepVPN        = "VPN cluster"
	stepNetBird    = "NetBird mesh"
	stepSecurity   = "Security"
	stepGit        = "Git repo and keys"
	stepObmondo    = "Obmondo support"
)

// providerStepTitle is "" for a provider with no questions of its own.
func providerStepTitle(provider string) string {
	switch provider {
	case constants.CloudProviderAWS:
		return "AWS settings"
	case constants.CloudProviderAzure:
		return "Azure settings"
	case constants.CloudProviderHetzner:
		return "Hetzner settings"
	case constants.CloudProviderBareMetal:
		return "Bare metal hosts"
	case constants.CloudProviderBYOH:
		return "BYOH hosts"
	case constants.CloudProviderLocal:
		return "Local cluster access"
	}
	return ""
}

// promptSteps lists the steps this provider and cluster kind go through, in order.
func promptSteps(cfg *PromptedConfig) []string {
	steps := []string{stepK8sVersion, stepBasics}
	switch {
	case cfg.ClusterType == constants.ClusterTypeVPN:
		steps = append(steps, stepVPN)
	case !isLocalK3d(cfg):
		steps = append(steps, stepNetBird)
	}
	if title := providerStepTitle(cfg.CloudProvider); title != "" {
		steps = append(steps, title)
	}
	if !isLocalK3d(cfg) {
		steps = append(steps, stepSecurity)
	}
	steps = append(steps, stepGit)
	if !isLocalK3d(cfg) {
		steps = append(steps, stepObmondo)
	}
	return steps
}

// stepHeader is "● [3/7] Hetzner settings" and a rule under it, like bootstrap's steps. The first two
// steps come first for every provider, so before the provider is picked they're "[1]" and "[2]",
// the total still unknown. A step outside the plan, like NetBird on Local K3D when a mesh is already
// set, has no number rather than a wrong one.
func stepHeader(cfg *PromptedConfig, step string) string {
	steps := promptSteps(cfg)
	if !slices.Contains(steps, step) {
		return progress.StepHeader(0, 0, step)
	}
	if cfg.CloudProvider == "" {
		return progress.StepHeader(slices.Index(steps, step)+1, 0, step)
	}
	return progress.StepHeader(slices.Index(steps, step)+1, len(steps), step)
}

func (s *promptSession) beginStep(step string) {
	if step == s.lastStep {
		return
	}
	s.lastStep = step
	fmt.Println()
	fmt.Println(stepHeader(s.cfg, step))
}

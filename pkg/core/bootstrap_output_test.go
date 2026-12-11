// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/go-git/go-git/v5/plumbing/transport"
	"github.com/muesli/termenv"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/Obmondo/kubeaid-cli/pkg/cloud/hetzner"
	"github.com/Obmondo/kubeaid-cli/pkg/config"
	"github.com/Obmondo/kubeaid-cli/pkg/constants"
	"github.com/Obmondo/kubeaid-cli/pkg/globals"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/kubernetes"
)

// useBootstrapGlobals sets the provider and parsed config for one test, and
// restores them afterwards.
func useBootstrapGlobals(t *testing.T, provider string, generalConfig *config.GeneralConfig) {
	t.Helper()

	savedProviderName, savedProvider, savedConfig := globals.CloudProviderName, globals.CloudProvider, config.ParsedGeneralConfig
	t.Cleanup(func() {
		globals.CloudProviderName, globals.CloudProvider, config.ParsedGeneralConfig = savedProviderName, savedProvider, savedConfig
	})

	globals.CloudProviderName = provider
	globals.CloudProvider = nil
	if provider == constants.CloudProviderHetzner {
		globals.CloudProvider = &hetzner.Hetzner{}
	}
	config.ParsedGeneralConfig = generalConfig
}

func writeKubeconfigWithServer(t *testing.T, server string) string {
	t.Helper()

	kubeconfig := clientcmdapi.NewConfig()
	kubeconfig.Clusters["test"] = &clientcmdapi.Cluster{Server: server}
	kubeconfig.Contexts["test"] = &clientcmdapi.Context{Cluster: "test"}
	kubeconfig.CurrentContext = "test"

	path := filepath.Join(t.TempDir(), "kubeconfig.yaml")
	require.NoError(t, clientcmd.WriteToFile(*kubeconfig, path))
	return path
}

// Each count is the number of bar.Describe calls BootstrapCluster makes for
// that setup, so the step headers end at [n/n].
func TestBootstrapStepCount(t *testing.T) {
	withDisasterRecovery := &config.GeneralConfig{
		Cloud: config.CloudConfig{DisasterRecovery: &config.DisasterRecoveryConfig{}},
	}

	tests := []struct {
		name                   string
		provider               string
		generalConfig          *config.GeneralConfig
		partOfDisasterRecovery bool
		want                   int
	}{
		{
			// Creating the K3s cluster, then syncing ArgoCD apps.
			name:          "local",
			provider:      constants.CloudProviderLocal,
			generalConfig: &config.GeneralConfig{},
			want:          3,
		},
		{
			name:          "AWS",
			provider:      constants.CloudProviderAWS,
			generalConfig: &config.GeneralConfig{},
			want:          5,
		},
		{
			name:          "bare metal",
			provider:      constants.CloudProviderBareMetal,
			generalConfig: &config.GeneralConfig{},
			want:          5,
		},
		{
			name:          "Hetzner",
			provider:      constants.CloudProviderHetzner,
			generalConfig: &config.GeneralConfig{},
			want:          6,
		},
		{
			name:          "Hetzner with disaster recovery",
			provider:      constants.CloudProviderHetzner,
			generalConfig: withDisasterRecovery,
			want:          8,
		},
		{
			// Stops after setting up disaster recovery, to restore a backup.
			name:                   "Hetzner, recovering from a disaster",
			provider:               constants.CloudProviderHetzner,
			generalConfig:          withDisasterRecovery,
			partOfDisasterRecovery: true,
			want:                   6,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			useBootstrapGlobals(t, tc.provider, tc.generalConfig)

			args := BootstrapClusterArgs{
				CreateDevEnvArgs: &CreateDevEnvArgs{IsPartOfDisasterRecovery: tc.partOfDisasterRecovery},
			}
			assert.Equal(t, tc.want, bootstrapStepCount(args))
		})
	}
}

func TestGeneralNextStepsWarnWhenTheClusterDidNotAnswer(t *testing.T) {
	useBootstrapGlobals(t, constants.CloudProviderLocal, &config.GeneralConfig{
		Cloud: config.CloudConfig{Local: &config.LocalConfig{}},
	})

	const warning = "The cluster didn't answer"

	reachable := generalNextSteps(t.Context(), "/configs/kubeconfigs/management/host.yaml", true, 0)
	assert.NotContains(t, reachable, warning)
	assert.Contains(t, reachable, "export KUBECONFIG=/configs/kubeconfigs/management/host.yaml")

	unreachable := generalNextSteps(t.Context(), "/configs/kubeconfigs/management/host.yaml", false, 0)
	assert.Contains(t, unreachable, warning)
	assert.Less(t, strings.Index(unreachable, warning), strings.Index(unreachable, "export KUBECONFIG="),
		"the warning must come before the commands it's about")
}

// Every kubeaid-cli command finds the config, and the ArgoCD password comes before the port-forward that holds the terminal.
func TestGeneralNextSteps(t *testing.T) {
	general := &config.GeneralConfig{
		Cluster: config.ClusterConfig{Name: "test"},
		Cloud:   config.CloudConfig{Local: &config.LocalConfig{}},
	}
	general.Forks.KubeaidConfigFork.URL = "git@github.com:acme/kubeaid-config.git"
	general.Forks.KubeaidConfigFork.Directory = "test"
	useBootstrapGlobals(t, constants.CloudProviderLocal, general)
	savedDirectory := globals.ConfigsDirectory
	t.Cleanup(func() { globals.ConfigsDirectory = savedDirectory })
	globals.ConfigsDirectory = "/tmp/kubeaid-demo"

	out := generalNextSteps(t.Context(), "/tmp/kubeaid-demo/kubeconfigs/management/host.yaml", true, 0)
	lines := strings.Split(out, "\n")
	assert.Contains(t, out, "Bootstrap complete")
	assert.Contains(t, lines, "       kubeaid-cli cluster status --configs-directory /tmp/kubeaid-demo")
	// On GitHub the repo and the cluster's folder are named owner/repo; TestRepoLinks covers their links.
	assert.Contains(t, out, "Edit k8s/test/ in acme/kubeaid-config ↗")
	assert.Contains(t, out, "Config repo  acme/kubeaid-config ↗")
	assert.Less(t, strings.Index(out, "argocd-initial-admin-secret"), strings.Index(out, "kubectl -n argocd port-forward"))
	assert.NotContains(t, out, "cluster sync", "Local has no sync step")

	// 'cluster upgrade' refuses Local, so a new version means deleting and bootstrapping again.
	assert.NotContains(t, out, "cluster upgrade")
	assert.Contains(t, lines, "       kubeaid-cli cluster delete management --configs-directory /tmp/kubeaid-demo")

	// Bare metal upgrades in place, and syncs what ArgoCD can't change.
	useBootstrapGlobals(t, constants.CloudProviderBareMetal, general)
	out = generalNextSteps(t.Context(), "/tmp/kubeaid-demo/kubeconfigs/main.yaml", true, 0)
	lines = strings.Split(out, "\n")
	assert.Contains(t, lines, "       kubeaid-cli cluster upgrade --configs-directory /tmp/kubeaid-demo")
	assert.Contains(t, lines, "       kubeaid-cli cluster sync --configs-directory /tmp/kubeaid-demo")
	assert.NotContains(t, out, "cluster delete")

	// EKS: AWS upgrades the managed control plane, from kubeaid-config.
	general.Cloud = config.CloudConfig{AWS: &config.AWSConfig{EKS: true}}
	useBootstrapGlobals(t, constants.CloudProviderAWS, general)
	out = generalNextSteps(t.Context(), "/tmp/kubeaid-demo/kubeconfigs/main.yaml", true, 0)
	assert.Contains(t, out, "change global.kubernetes.version in k8s/test/argocd-apps/values-capi-cluster.yaml")
	assert.NotContains(t, out, "cluster upgrade")
}

func TestLANAccessLines(t *testing.T) {
	tests := []struct {
		name, lanAddress, hostServer, lanServer, want string
	}{
		{name: "local only", hostServer: "https://127.0.0.1:35993"},
		{
			name: "cluster created with the lanAddress", lanAddress: "192.168.1.251",
			hostServer: "https://127.0.0.1:35993", lanServer: "https://192.168.1.251:35993",
			want: "Other machines on your LAN: use a copy of",
		},
		{
			name: "lanAddress set after the cluster was created", lanAddress: "192.168.1.251",
			hostServer: "https://127.0.0.1:35993", want: "created before lanAddress was 192.168.1.251",
		},
		{
			name: "older cluster on 0.0.0.0", hostServer: "https://0.0.0.0:35993",
			want: "listens on every network interface",
		},
		{
			name: "lanAddress changed", lanAddress: "192.168.1.252",
			hostServer: "https://127.0.0.1:35993", lanServer: "https://192.168.1.251:35993",
			want: "still listens on the LAN at 192.168.1.251, not at lanAddress 192.168.1.252",
		},
		{
			name:       "lanAddress removed",
			hostServer: "https://127.0.0.1:35993", lanServer: "https://192.168.1.251:35993",
			want: "still listens on the LAN at 192.168.1.251, lanAddress is no longer set",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			useBootstrapGlobals(t, constants.CloudProviderLocal, &config.GeneralConfig{
				Cloud: config.CloudConfig{Local: &config.LocalConfig{LANAddress: tc.lanAddress}},
			})

			lanKubeconfig := filepath.Join(t.TempDir(), "lan.yaml")
			if tc.lanServer != "" {
				lanKubeconfig = writeKubeconfigWithServer(t, tc.lanServer)
			}
			lines := strings.Join(lanAccessLines(writeKubeconfigWithServer(t, tc.hostServer), lanKubeconfig), "\n")
			if tc.want == "" {
				assert.Empty(t, lines)
				return
			}
			assert.Contains(t, lines, tc.want)
		})
	}
}

// 'devenv create' has no closing panel, so on Local it must still print how
// to reach ArgoCD. Only a bootstrap that ends with the panel leaves it out.
func TestArgoCDAccessCoveredByClosingPanel(t *testing.T) {
	tests := []struct {
		name                string
		provider            string
		closingPanelFollows bool
		want                bool
	}{
		{name: "local bootstrap", provider: constants.CloudProviderLocal, closingPanelFollows: true, want: true},
		{name: "local devenv create", provider: constants.CloudProviderLocal, closingPanelFollows: false, want: false},
		{name: "AWS bootstrap", provider: constants.CloudProviderAWS, closingPanelFollows: true, want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			useBootstrapGlobals(t, tc.provider, &config.GeneralConfig{})

			args := SetupClusterArgs{
				CreateDevEnvArgs: &CreateDevEnvArgs{ClosingPanelFollows: tc.closingPanelFollows},
			}
			assert.Equal(t, tc.want, argoCDAccessCoveredByClosingPanel(args))
		})
	}
}

// The check can take up to clusterReachableTimeout after the bar is
// finished, so it says what it's waiting for, then erases that line.
func TestCheckClusterReachableOnScreen(t *testing.T) {
	var screen strings.Builder
	checkErr := errors.New("dial tcp: i/o timeout")

	err := checkClusterReachableOnScreen(&screen, func() error {
		assert.Contains(t, screen.String(), "Checking that the cluster answers (up to 15s)",
			"the line must be on screen while the check runs")
		return checkErr
	})

	assert.ErrorIs(t, err, checkErr)
	assert.True(t, strings.HasSuffix(screen.String(), "\033[2K\r"), "the line must be erased afterwards")
}

// Hetzner bills for what it provisions, so the key checks must come first.
func TestPrepareBootstrapChecksGitAccessFirst(t *testing.T) {
	useBootstrapGlobals(t, constants.CloudProviderHetzner, &config.GeneralConfig{})
	stubPivot(t, kubernetes.Pivot{State: kubernetes.PivotStateNotProvisioned})

	savedCheck, savedProvision := checkGitAccessFn, provisionHetznerInfrastructureFn
	t.Cleanup(func() { checkGitAccessFn, provisionHetznerInfrastructureFn = savedCheck, savedProvision })

	var order []string
	checkGitAccessFn = func(context.Context) transport.AuthMethod {
		order = append(order, "check git access")
		return nil
	}
	provisionHetznerInfrastructureFn = func(context.Context) {
		order = append(order, "provision Hetzner")
	}

	devEnvArgs := &CreateDevEnvArgs{}
	prepareBootstrap(t.Context(), devEnvArgs)

	assert.Equal(t, []string{"check git access", "provision Hetzner"}, order)
	assert.True(t, devEnvArgs.GitAccessChecked, "CreateDevEnv must not check the keys again")
}

func TestVPNClusterNextSteps(t *testing.T) {
	general := &config.GeneralConfig{Cluster: config.ClusterConfig{
		Name:     "vpn",
		Type:     constants.ClusterTypeVPN,
		Keycloak: &config.KeycloakConfig{Mode: constants.KeycloakModeManaged, DNS: "keycloak.acme.com", Realm: "acme"},
		NetBird:  &config.NetBirdConfig{DNS: "netbird.acme.com"},
	}}
	useBootstrapGlobals(t, constants.CloudProviderHetzner, general)

	out := vpnClusterNextSteps("s3cret", 0)
	lines := strings.Split(out, "\n")
	assert.Contains(t, out, "https://keycloak.acme.com/auth/admin/")
	assert.Contains(t, lines, "       s3cret", "the password on its own line, to copy")
	assert.Contains(t, out, `in the "acme" realm`)
	assert.Contains(t, lines, "       netbird up --management-url https://netbird.acme.com")

	withoutPassword := vpnClusterNextSteps("", 0)
	assert.Contains(t, withoutPassword, "Read the password with:")
	assert.Contains(t, withoutPassword, "keycloak-admin")

	// Not a managed-Keycloak VPN cluster: the general screen takes over.
	general.Cluster.Keycloak.Mode = constants.KeycloakModeExternal
	assert.Empty(t, vpnClusterNextSteps("s3cret", 0))
}

// Off GitHub there's no web page to link, so the repo is its URL.
func TestRepoLinks(t *testing.T) {
	// In a terminal, GitHub's repo and folder link to their web pages.
	orig := lipgloss.ColorProfile()
	t.Cleanup(func() { lipgloss.SetColorProfile(orig) })
	lipgloss.SetColorProfile(termenv.TrueColor)
	repo, folder := repoLinks("git@github.com:acme/kubeaid-config.git", "prod")
	assert.Contains(t, repo, "\x1b]8;;https://github.com/acme/kubeaid-config\x1b\\")
	assert.Contains(t, folder, "\x1b]8;;https://github.com/acme/kubeaid-config/tree/HEAD/k8s/prod/\x1b\\")
	assert.Contains(t, folder, "k8s/prod/ in acme/kubeaid-config ↗")

	repo, folder = repoLinks("ssh://git@gitea.acme.com:2222/ops/kubeaid-config.git", "prod")
	assert.Equal(t, "ssh://git@gitea.acme.com:2222/ops/kubeaid-config.git", repo)
	assert.Equal(t, "k8s/prod/ in ssh://git@gitea.acme.com:2222/ops/kubeaid-config.git", folder)
}

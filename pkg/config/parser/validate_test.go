// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package parser

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Obmondo/clusteraid/pkg/config"
	"github.com/Obmondo/clusteraid/pkg/constants"
	"github.com/Obmondo/clusteraid/pkg/globals"
)

// hetznerBareMetalConfigWithVLANID builds a HetznerConfig with every
// other validate-tagged field satisfied, nesting vlanID at its real
// production depth (HetznerConfig.BareMetal.VSwitch.VLANID) so a passing
// test proves the whole recursion chain — not just VSwitchConfig
// validated on its own — actually reaches it.
func hetznerBareMetalConfigWithVLANID(vlanID int) *config.HetznerConfig {
	return &config.HetznerConfig{
		Mode:       constants.HetznerModeBareMetal,
		SSHKeyPair: config.HetznerSSHKeyPair{Name: "test-key"},
		ControlPlane: config.HetznerControlPlane{
			Regions: []string{"fsn1"},
		},
		BareMetal: &config.HetznerBareMetalConfig{
			InstallImage: config.InstallImageConfig{
				ImagePath: "/root/.oldroot/nfs/images/test.tar.zst",
				VG0:       config.VG0Config{Size: 80, RootVolumeSize: 50},
			},
			ZFS: config.ZFSConfig{Size: 220},
			VSwitch: &config.VSwitchConfig{
				VLANID:          vlanID,
				Name:            "test-vswitch",
				SubnetCIDRBlock: "10.0.1.0/24",
			},
		},
	}
}

// TestVSwitchVLANIDRangeEnforcedAtParseTime proves the Hetzner vSwitch
// VLAN ID range (4000-4091) is enforced by validateConfigStructTags —
// the same check pkg/config/validate.HetznerVLANID runs interactively —
// so a config that never went through the prompt (hand-written, or
// rendered by the Obmondo API) still fails fast at parse time instead of
// erroring against Hetzner's webservice mid-bootstrap. Runs through
// validateConfigStructTags itself, with VLANID nested at its real
// production depth, rather than validating VSwitchConfig standalone.
func TestVSwitchVLANIDRangeEnforcedAtParseTime(t *testing.T) {
	tests := []struct {
		name    string
		vlanID  int
		wantErr bool
	}{
		{name: "below range", vlanID: 3999, wantErr: true},
		{name: "lower bound", vlanID: 4000, wantErr: false},
		{name: "upper bound", vlanID: 4091, wantErr: false},
		{name: "above range", vlanID: 4092, wantErr: true},
		{name: "zero value (unset)", vlanID: 0, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			general := minimalLocalConfig("bm-test")
			general.Cloud = config.CloudConfig{Hetzner: hetznerBareMetalConfigWithVLANID(tc.vlanID)}

			err := validateConfigStructTags(general, &config.SecretsConfig{})
			if tc.wantErr {
				assert.Error(t, err, "VLAN ID %d should be rejected", tc.vlanID)
				assert.Contains(t, err.Error(), "VLANID")
				return
			}
			assert.NoError(t, err, "VLAN ID %d should be accepted", tc.vlanID)
		})
	}
}

// TestZFSPoolSizeValidatedAtParseTime pins that any positive zfs.size in
// general.yaml passes validateConfigStructTags: there is no 200 GB floor,
// whether it fits on the disks is the storage planner's check.
func TestZFSPoolSizeValidatedAtParseTime(t *testing.T) {
	tests := []struct {
		name    string
		size    int
		wantErr bool
	}{
		{name: "below the old 200 GB floor", size: 150, wantErr: false},
		{name: "exactly 200 GB", size: 200, wantErr: false},
		{name: "default", size: constants.ZFSPoolDefaultSize, wantErr: false},
		{name: "zero value (unset)", size: 0, wantErr: true},
		{name: "negative", size: -1, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			hetznerConfig := hetznerBareMetalConfigWithVLANID(4000)
			hetznerConfig.BareMetal.ZFS.Size = tc.size

			general := minimalLocalConfig("bm-test")
			general.Cloud = config.CloudConfig{Hetzner: hetznerConfig}

			err := validateConfigStructTags(general, &config.SecretsConfig{})
			if tc.wantErr {
				assert.Error(t, err, "zfs.size %d should be rejected", tc.size)
				assert.Contains(t, err.Error(), "BareMetal.ZFS")
				return
			}
			assert.NoError(t, err, "zfs.size %d should be accepted", tc.size)
		})
	}
}

func stubK8sVersionDeps(t *testing.T) {
	t.Helper()
	resetNowFn(t)
	resetLifecyclesFn(t)
	resetLatestStableK8sReleaseFn(t)

	frozen := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	farFutureEOL := "2099-12-31"

	nowFn = func() time.Time { return frozen }
	lifecyclesFn = func() (map[string]k8sLifecycle, error) {
		entries := map[string]k8sLifecycle{}
		for major := 1; major <= 1; major++ {
			for minor := 30; minor <= 40; minor++ {
				cycle := stubCycle(major, minor)
				entries[cycle] = k8sLifecycle{Cycle: cycle, EOL: farFutureEOL}
			}
		}
		return entries, nil
	}
	latestStableK8sReleaseFn = func() (string, error) {
		return "v9.99.99", nil
	}
}

func stubCycle(major, minor int) string {
	return fmt.Sprintf("%d.%d", major, minor)
}

func withParsedConfig(
	t *testing.T, general *config.GeneralConfig, secrets *config.SecretsConfig,
) {
	t.Helper()
	origGeneral, origSecrets := config.ParsedGeneralConfig, config.ParsedSecretsConfig
	t.Cleanup(func() {
		config.ParsedGeneralConfig = origGeneral
		config.ParsedSecretsConfig = origSecrets
	})
	config.ParsedGeneralConfig = general
	config.ParsedSecretsConfig = secrets
}

func minimalLocalConfig(clusterName string) *config.GeneralConfig {
	return &config.GeneralConfig{
		Git: config.GitConfig{
			SSHUsername: "git",
		},
		Forks: config.ForksConfig{
			KubeaidFork: config.KubeAidForkConfig{
				URL:     "git@github.com:example/kubeaid.git",
				Version: "v1.0.0",
			},
			KubeaidConfigFork: config.KubeaidConfigForkConfig{
				URL: "git@github.com:example/kubeaid-config.git",
			},
		},
		Cluster: config.ClusterConfig{
			Name:       clusterName,
			Type:       "workload",
			K8sVersion: "v1.35.0",
			ArgoCD: config.ArgoCDConfig{
				DeployKeys: config.DeployKeysConfig{
					Kubeaid: &config.SSHKeyPairConfig{
						PrivateKeyFilePath: "kubeaid-key",
					},
					KubeaidConfig: config.SSHKeyPairConfig{
						PrivateKeyFilePath: "kubeaid-config-key",
					},
				},
			},
		},
		Cloud: config.CloudConfig{
			Local: &config.LocalConfig{},
		},
	}
}

func TestValidateConfigs(t *testing.T) {
	tests := []struct {
		name        string
		clusterName string
	}{
		{name: "single embedded dot", clusterName: "kube.cluster.name"},
		{name: "leading dot", clusterName: ".cluster"},
		{name: "trailing dot", clusterName: "cluster."},
		{name: "only a dot", clusterName: "."},
		{name: "subdomain style", clusterName: "prod.eu.k8s"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			originalGeneral := config.ParsedGeneralConfig
			originalSecrets := config.ParsedSecretsConfig
			t.Cleanup(func() {
				config.ParsedGeneralConfig = originalGeneral
				config.ParsedSecretsConfig = originalSecrets
			})

			config.ParsedGeneralConfig = minimalLocalConfig(tc.clusterName)
			config.ParsedSecretsConfig = &config.SecretsConfig{}

			err := validateConfigs(context.Background())
			require.Error(t, err)
			assert.EqualError(t, err, "cluster name cannot contain any dots")
		})
	}
}

// A hand-edited lanAddress that fails says why, not only that the lan_address tag failed.
func TestValidateConfigsLocalLANAddress(t *testing.T) {
	stubK8sVersionDeps(t)

	tests := []struct {
		name       string
		lanAddress string
		wantErrSub string
	}{
		{name: "unset: only this machine", lanAddress: ""},
		{name: "LAN IP", lanAddress: "192.168.1.251"},
		{
			name:       "loopback",
			lanAddress: "127.0.0.1",
			wantErrSub: `cloud.local.lanAddress: "127.0.0.1" only works on this machine`,
		},
		{
			name:       "stray space",
			lanAddress: " 192.168.1.251",
			wantErrSub: `cloud.local.lanAddress: " 192.168.1.251" isn't an IPv4 address or a hostname`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			general := minimalLocalConfig("acme")
			general.Cloud.Local.LANAddress = tc.lanAddress
			withParsedConfig(t, general, &config.SecretsConfig{})

			origProvider := globals.CloudProviderName
			t.Cleanup(func() { globals.CloudProviderName = origProvider })
			globals.CloudProviderName = constants.CloudProviderLocal

			err := validateConfigs(context.Background())
			if tc.wantErrSub != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErrSub)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestValidateConfigsHetznerControlPlaneLoadBalancerEndpoint(t *testing.T) {
	stubK8sVersionDeps(t)

	tests := []struct {
		name       string
		endpoint   string
		wantErr    bool
		wantErrSub string
	}{
		{
			// Optional (omitempty): Hetzner assigns the node/LB IP, so the
			// operator may leave the endpoint empty or set a DNS name.
			name:     "empty endpoint is allowed",
			endpoint: "",
		},
		{
			name:     "fqdn endpoint passes",
			endpoint: "api.example.com",
		},
		{
			name:       "short endpoint is rejected",
			endpoint:   "api",
			wantErr:    true,
			wantErrSub: "Endpoint",
		},
		{
			name:       "endpoint with scheme is rejected",
			endpoint:   "https://api.example.com",
			wantErr:    true,
			wantErrSub: "Endpoint",
		},
		{
			name:       "endpoint with port is rejected",
			endpoint:   "api.example.com:6443",
			wantErr:    true,
			wantErrSub: "Endpoint",
		},
		{
			name:       "endpoint with whitespace is rejected",
			endpoint:   "api example.com",
			wantErr:    true,
			wantErrSub: "Endpoint",
		},
		{
			name:       "ip address is rejected",
			endpoint:   "1.2.3.4",
			wantErr:    true,
			wantErrSub: "Endpoint",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			general := minimalLocalConfig("demo")
			general.Cloud = config.CloudConfig{
				Hetzner: &config.HetznerConfig{
					Mode: constants.HetznerModeHCloud,
					SSHKeyPair: config.HetznerSSHKeyPair{
						Name: "demo",
						SSHKeyPairConfig: config.SSHKeyPairConfig{
							PrivateKeyFilePath: "hetzner-key",
						},
					},
					HCloud: &config.HCloudConfig{
						Zone:                 "eu-central",
						ImageName:            "ubuntu-26.04",
						NATGatewayServerType: "cpx22",
						HetznerNetwork: config.HetznerNetworkConfig{
							CIDR:                    "10.0.0.0/16",
							HCloudServersSubnetCIDR: "10.0.0.0/24",
						},
					},
					ControlPlane: config.HetznerControlPlane{
						Regions: []string{"hel1"},
						HCloud: &config.HCloudControlPlane{
							MachineType: "cax11",
							// Multi-CP so this exercises the LB-endpoint validation, not the
							// single-node public control-plane path (which has no LB).
							Replicas: 3,
							LoadBalancer: config.HCloudControlPlaneLoadBalancer{
								Enabled:  true,
								Region:   "hel1",
								Endpoint: tc.endpoint,
							},
						},
					},
				},
			}
			secrets := &config.SecretsConfig{
				Hetzner: &config.HetznerCredentials{
					APIToken: "token",
				},
			}
			withParsedConfig(t, general, secrets)

			origProvider := globals.CloudProviderName
			t.Cleanup(func() { globals.CloudProviderName = origProvider })
			globals.CloudProviderName = constants.CloudProviderHetzner

			err := validateConfigs(context.Background())
			if tc.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErrSub)
				return
			}
			require.NoError(t, err)
		})
	}
}

// TestValidateHCloudSingleNodePublicEndpointRequired: the single-node public
// control-plane has no load balancer, and CAPH needs the apiserver endpoint at
// manifest time (before the node's IP exists), so an empty
// controlPlane.hcloud.loadBalancer.endpoint must be rejected. The check runs
// before the API-backed RAM check, so no cloud-provider stub is needed.
func TestValidateHCloudSingleNodePublicEndpointRequired(t *testing.T) {
	orig := config.ParsedGeneralConfig
	t.Cleanup(func() { config.ParsedGeneralConfig = orig })

	singleNodeCP := func(endpoint string) *config.GeneralConfig {
		return &config.GeneralConfig{
			Cluster: config.ClusterConfig{Type: constants.ClusterTypeVPN},
			Cloud: config.CloudConfig{
				Hetzner: &config.HetznerConfig{
					Mode: constants.HetznerModeHCloud,
					ControlPlane: config.HetznerControlPlane{
						HCloud: &config.HCloudControlPlane{
							Replicas:     1,
							MachineType:  "cpx41",
							LoadBalancer: config.HCloudControlPlaneLoadBalancer{Endpoint: endpoint},
						},
					},
				},
			},
		}
	}

	t.Run("empty endpoint is rejected", func(t *testing.T) {
		config.ParsedGeneralConfig = singleNodeCP("")
		err := validateHCloudSingleNodePublic(context.Background())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "endpoint")
	})

	t.Run("not the single-node topology: check is a no-op", func(t *testing.T) {
		// An HCloud worker node-group disqualifies the single-node topology, so
		// the guard returns nil before any endpoint or RAM check.
		cfg := singleNodeCP("")
		cfg.Cloud.Hetzner.NodeGroups.HCloud = []config.HCloudAutoScalableNodeGroup{{}}
		config.ParsedGeneralConfig = cfg
		assert.NoError(t, validateHCloudSingleNodePublic(context.Background()))
	})
}

func TestValidateLabelsAndTaints(t *testing.T) {
	tests := []struct {
		name       string
		labels     map[string]string
		wantErr    bool
		wantErrSub string
	}{
		{
			name:   "no labels",
			labels: map[string]string{},
		},
		{
			name: "node-role label",
			labels: map[string]string{
				"node-role.kubernetes.io/worker": "",
			},
		},
		{
			name: "node-restriction label",
			labels: map[string]string{
				"node-restriction.kubernetes.io/region": "eu-west",
			},
		},
		{
			name: "cluster.x-k8s.io label",
			labels: map[string]string{
				"node.cluster.x-k8s.io/role": "worker",
			},
		},
		{
			name: "label outside allowed domains is rejected",
			labels: map[string]string{
				"example.com/team": "platform",
			},
			wantErr:    true,
			wantErrSub: "should belong to one of these domains",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateLabelsAndTaints("ng-test", tc.labels, nil)
			if tc.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErrSub)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestValidateKnownHostsEntries(t *testing.T) {
	validKey := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIHZLLpBn+ig1bdyf+9SLB0wbIMcfaNs+M+Co7ZW0ykzl"
	validPlainHost := "gitea.example.com " + validKey
	validPortHost := "[gitea.example.com]:2223 " + validKey

	tests := []struct {
		name       string
		entries    []string
		wantErr    bool
		wantErrMsg string
	}{
		{
			name:    "nil slice passes",
			entries: nil,
		},
		{
			name:    "empty slice passes",
			entries: []string{},
		},
		{
			name:    "single valid hostname entry passes",
			entries: []string{validPlainHost},
		},
		{
			name:    "valid entry with bracketed host:port passes",
			entries: []string{validPortHost},
		},
		{
			name:    "mix of valid entries passes",
			entries: []string{validPlainHost, validPortHost},
		},
		{
			name:       "empty entry is rejected",
			entries:    []string{""},
			wantErr:    true,
			wantErrMsg: "entry 0 is empty",
		},
		{
			name:       "whitespace-only entry is rejected",
			entries:    []string{"   \t  "},
			wantErr:    true,
			wantErrMsg: "entry 0 is empty",
		},
		{
			name:       "malformed entry is rejected",
			entries:    []string{"this is not a known_hosts line"},
			wantErr:    true,
			wantErrMsg: "entry 0",
		},
		{
			name:       "multi-line entry is rejected",
			entries:    []string{validPlainHost + "\n" + validPortHost},
			wantErr:    true,
			wantErrMsg: "contains multiple lines",
		},
		{
			name:       "second entry invalid reports correct index",
			entries:    []string{validPlainHost, "garbage"},
			wantErr:    true,
			wantErrMsg: "entry 1",
		},
		{
			name: "multiple distinct valid entries pass",
			entries: []string{
				validPlainHost,
				validPortHost,
				"gitlab.example.com " + validKey,
			},
		},
		{
			name:       "comment-only line is rejected",
			entries:    []string{"# this is just a comment"},
			wantErr:    true,
			wantErrMsg: "entry 0",
		},
		{
			name:    "valid entry with surrounding whitespace passes",
			entries: []string{"\t  " + validPlainHost + "  "},
		},
		{
			name:       "entry with carriage-return + newline rejected as multi-line",
			entries:    []string{validPlainHost + "\r\n" + validPortHost},
			wantErr:    true,
			wantErrMsg: "contains multiple lines",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateKnownHostsEntries(context.Background(), tc.entries)
			if tc.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErrMsg)
				return
			}
			require.NoError(t, err)
		})
	}
}

// The deprecation notice is logged and printed even when validation fails, e.g. on a K8s
// version past what KubeOne supports.
func TestValidateConfigsWarnsBareMetalDeprecated(t *testing.T) {
	tests := []struct {
		provider string
		wantWarn bool
	}{
		{provider: constants.CloudProviderBareMetal, wantWarn: true},
		{provider: constants.CloudProviderHetzner, wantWarn: false},
	}

	for _, tc := range tests {
		t.Run(tc.provider, func(t *testing.T) {
			originalGeneral := config.ParsedGeneralConfig
			originalSecrets := config.ParsedSecretsConfig
			originalProvider := globals.CloudProviderName
			t.Cleanup(func() {
				config.ParsedGeneralConfig = originalGeneral
				config.ParsedSecretsConfig = originalSecrets
				globals.CloudProviderName = originalProvider
			})

			// Fails the very first field check (no dots in the cluster name).
			config.ParsedGeneralConfig = &config.GeneralConfig{
				Cluster: config.ClusterConfig{Name: "acme.com"},
			}
			config.ParsedSecretsConfig = &config.SecretsConfig{}
			globals.CloudProviderName = tc.provider
			out := captureSlog(t)
			printed := captureOperatorOutput(t)

			require.Error(t, validateConfigs(context.Background()))
			if !tc.wantWarn {
				assert.NotContains(t, out.String(), "deprecated")
				assert.Empty(t, printed.String())
				return
			}
			assert.Contains(t, out.String(), "The Bare Metal (KubeOne) provider is deprecated")
			assert.Contains(t, out.String(), constants.MaxKubeOneSupportedK8sVersion)
			assert.Contains(t, printed.String(), "The Bare Metal (KubeOne) provider is deprecated")
		})
	}
}

func TestValidateK8sVersion(t *testing.T) {
	tests := []struct {
		name       string
		provider   string // Bare Metal when empty.
		k8sVersion string
		wantErr    bool
		wantErrSub string
	}{
		{
			name:       "min supported passes on a Cluster API cloud",
			provider:   constants.CloudProviderHetzner,
			k8sVersion: constants.MinSupportedK8sVersion + ".0",
		},
		{
			name:       "v1.37 passes on a Cluster API cloud",
			provider:   constants.CloudProviderHetzner,
			k8sVersion: "v1.37.0",
		},
		{
			name:       "v1.34 is rejected on a Cluster API cloud: below the minimum",
			provider:   constants.CloudProviderHetzner,
			k8sVersion: "v1.34.9",
			wantErr:    true,
			wantErrSub: "K8s version must be v1.35 or newer, not v1.34.9",
		},
		{
			name:       "min supported (KubeOne) passes",
			k8sVersion: constants.MinKubeOneSupportedK8sVersion + ".0",
		},
		{
			name:       "max supported (KubeOne) passes",
			k8sVersion: constants.MaxKubeOneSupportedK8sVersion + ".0",
		},
		{
			name:       "non-zero patch within max minor passes",
			k8sVersion: constants.MaxKubeOneSupportedK8sVersion + ".5",
		},
		{
			name:       "missing v prefix is rejected",
			k8sVersion: "1.31.0",
			wantErr:    true,
			wantErrSub: "K8s version must start with 'v'",
		},
		{
			name:       "malformed version is rejected",
			k8sVersion: "vbroken",
			wantErr:    true,
			wantErrSub: "parsing K8s semantic version",
		},
		{
			name:       "v1.37 is rejected for bare-metal: KubeOne is frozen at v1.36",
			k8sVersion: "v1.37.0",
			wantErr:    true,
			wantErrSub: "K8s version must be in the range",
		},
		{
			name:       "above max bare-metal is rejected",
			k8sVersion: "v1.99.0",
			wantErr:    true,
			wantErrSub: "K8s version must be in the range",
		},
		{
			name:       "below the minimum is rejected on bare metal",
			k8sVersion: "v1.0.0",
			wantErr:    true,
			wantErrSub: "K8s version must be v1.35 or newer",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			originalProvider := globals.CloudProviderName
			t.Cleanup(func() { globals.CloudProviderName = originalProvider })
			globals.CloudProviderName = constants.CloudProviderBareMetal
			if tc.provider != "" {
				globals.CloudProviderName = tc.provider
			}
			stubK8sVersionDeps(t)

			err := validateK8sVersion(context.Background(), tc.k8sVersion)
			if tc.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErrSub)
				return
			}
			require.NoError(t, err)
		})
	}
}

func runCloudCredentialsValidator(
	t *testing.T,
	cases []struct {
		name       string
		secrets    *config.SecretsConfig
		general    *config.GeneralConfig
		wantErr    bool
		wantErrSub string
	},
	validate func() error,
) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withParsedConfig(t, tc.general, tc.secrets)

			err := validate()
			if tc.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErrSub)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestValidateAWSConfig(t *testing.T) {
	runCloudCredentialsValidator(t, []struct {
		name       string
		secrets    *config.SecretsConfig
		general    *config.GeneralConfig
		wantErr    bool
		wantErrSub string
	}{
		{
			name:       "missing AWS credentials is rejected",
			secrets:    &config.SecretsConfig{},
			general:    &config.GeneralConfig{Cloud: config.CloudConfig{AWS: &config.AWSConfig{}}},
			wantErr:    true,
			wantErrSub: "AWS credentials not provided",
		},
		{
			name:    "AWS credentials with no node-groups passes",
			secrets: &config.SecretsConfig{AWS: &config.AWSCredentials{}},
			general: &config.GeneralConfig{Cloud: config.CloudConfig{AWS: &config.AWSConfig{
				SSHKeyName:   "deploy-key",
				ControlPlane: &config.AWSControlPlane{AMI: config.AMIConfig{ID: "ami-123"}},
			}}},
		},
		{
			name:       "self-managed without controlPlane is rejected",
			secrets:    &config.SecretsConfig{AWS: &config.AWSCredentials{}},
			general:    &config.GeneralConfig{Cloud: config.CloudConfig{AWS: &config.AWSConfig{}}},
			wantErr:    true,
			wantErrSub: "cloud.aws.controlPlane is required",
		},
		{
			name:    "EKS with a node-group passes",
			secrets: &config.SecretsConfig{AWS: &config.AWSCredentials{}},
			general: &config.GeneralConfig{
				Cluster: config.ClusterConfig{K8sVersion: "v1.35.0"},
				Cloud: config.CloudConfig{AWS: &config.AWSConfig{
					EKS: true,
					NodeGroups: []config.AWSAutoScalableNodeGroup{
						{InstanceType: "m5.large"},
					},
				}},
			},
		},
		{
			name:    "EKS with controlPlane set is rejected",
			secrets: &config.SecretsConfig{AWS: &config.AWSCredentials{}},
			general: &config.GeneralConfig{
				Cluster: config.ClusterConfig{K8sVersion: "v1.35.0"},
				Cloud: config.CloudConfig{AWS: &config.AWSConfig{
					EKS:          true,
					ControlPlane: &config.AWSControlPlane{},
				}},
			},
			wantErr:    true,
			wantErrSub: "cloud.aws.controlPlane must not be set",
		},
		{
			name:    "EKS with a node-group AMI is rejected",
			secrets: &config.SecretsConfig{AWS: &config.AWSCredentials{}},
			general: &config.GeneralConfig{
				Cluster: config.ClusterConfig{K8sVersion: "v1.35.0"},
				Cloud: config.CloudConfig{AWS: &config.AWSConfig{
					EKS: true,
					NodeGroups: []config.AWSAutoScalableNodeGroup{
						{InstanceType: "m5.large", AMI: &config.AMIConfig{ID: "ami-123"}},
					},
				}},
			},
			wantErr:    true,
			wantErrSub: "ami must not be set",
		},
		{
			name:    "EKS without node-groups is rejected",
			secrets: &config.SecretsConfig{AWS: &config.AWSCredentials{}},
			general: &config.GeneralConfig{
				Cluster: config.ClusterConfig{K8sVersion: "v1.35.0"},
				Cloud:   config.CloudConfig{AWS: &config.AWSConfig{EKS: true}},
			},
			wantErr:    true,
			wantErrSub: "at least one node-group is required",
		},
	}, validateAWSConfig)
}

func TestValidateAzureConfig(t *testing.T) {
	runCloudCredentialsValidator(t, []struct {
		name       string
		secrets    *config.SecretsConfig
		general    *config.GeneralConfig
		wantErr    bool
		wantErrSub string
	}{
		{
			name:       "missing Azure credentials is rejected",
			secrets:    &config.SecretsConfig{},
			general:    &config.GeneralConfig{Cloud: config.CloudConfig{Azure: &config.AzureConfig{}}},
			wantErr:    true,
			wantErrSub: "azure credentials not provided",
		},
		{
			name:    "self-managed with the kubeadm fields passes",
			secrets: &config.SecretsConfig{Azure: &config.AzureCredentials{}},
			general: &config.GeneralConfig{Cloud: config.CloudConfig{Azure: selfManagedAzureConfig()}},
		},
		{
			name:    "self-managed without controlPlane is rejected",
			secrets: &config.SecretsConfig{Azure: &config.AzureCredentials{}},
			general: &config.GeneralConfig{Cloud: config.CloudConfig{Azure: func() *config.AzureConfig {
				c := selfManagedAzureConfig()
				c.ControlPlane = nil
				return c
			}()}},
			wantErr:    true,
			wantErrSub: "cloud.azure.controlPlane is required",
		},
		{
			name:    "self-managed without workloadIdentity is rejected",
			secrets: &config.SecretsConfig{Azure: &config.AzureCredentials{}},
			general: &config.GeneralConfig{Cloud: config.CloudConfig{Azure: func() *config.AzureConfig {
				c := selfManagedAzureConfig()
				c.WorkloadIdentity = nil
				return c
			}()}},
			wantErr:    true,
			wantErrSub: "cloud.azure.workloadIdentity is required",
		},
		{
			name:    "AKS with a node-group passes",
			secrets: &config.SecretsConfig{Azure: &config.AzureCredentials{}},
			general: &config.GeneralConfig{Cloud: config.CloudConfig{Azure: &config.AzureConfig{
				AKS: true,
				NodeGroups: []config.AzureAutoScalableNodeGroup{
					aksNodeGroup("pool0"),
				},
			}}},
		},
		{
			name:    "AKS with controlPlane set is rejected",
			secrets: &config.SecretsConfig{Azure: &config.AzureCredentials{}},
			general: &config.GeneralConfig{Cloud: config.CloudConfig{Azure: &config.AzureConfig{
				AKS:          true,
				ControlPlane: &config.AzureControlPlane{},
			}}},
			wantErr:    true,
			wantErrSub: "cloud.azure.controlPlane must not be set",
		},
		{
			name:    "AKS with sshPublicKey set is rejected",
			secrets: &config.SecretsConfig{Azure: &config.AzureCredentials{}},
			general: &config.GeneralConfig{Cloud: config.CloudConfig{Azure: &config.AzureConfig{
				AKS:          true,
				SSHPublicKey: "ssh-ed25519 AAAA",
			}}},
			wantErr:    true,
			wantErrSub: "cloud.azure.sshPublicKey must not be set",
		},
		{
			name:    "AKS with storageAccount set is rejected",
			secrets: &config.SecretsConfig{Azure: &config.AzureCredentials{}},
			general: &config.GeneralConfig{Cloud: config.CloudConfig{Azure: &config.AzureConfig{
				AKS:            true,
				StorageAccount: "clustersa",
			}}},
			wantErr:    true,
			wantErrSub: "cloud.azure.storageAccount must not be set",
		},
		{
			name:    "AKS with workloadIdentity set is rejected",
			secrets: &config.SecretsConfig{Azure: &config.AzureCredentials{}},
			general: &config.GeneralConfig{Cloud: config.CloudConfig{Azure: &config.AzureConfig{
				AKS:              true,
				WorkloadIdentity: &config.WorkloadIdentity{},
			}}},
			wantErr:    true,
			wantErrSub: "cloud.azure.workloadIdentity must not be set",
		},
		{
			name:    "AKS with disasterRecovery set is rejected",
			secrets: &config.SecretsConfig{Azure: &config.AzureCredentials{}},
			general: &config.GeneralConfig{Cloud: config.CloudConfig{
				Azure: &config.AzureConfig{
					AKS: true,
					NodeGroups: []config.AzureAutoScalableNodeGroup{
						aksNodeGroup("pool0"),
					},
				},
				DisasterRecovery: &config.DisasterRecoveryConfig{},
			}},
			wantErr:    true,
			wantErrSub: "cloud.disasterRecovery isn't supported",
		},
		{
			name:    "AKS without node-groups is rejected",
			secrets: &config.SecretsConfig{Azure: &config.AzureCredentials{}},
			general: &config.GeneralConfig{Cloud: config.CloudConfig{Azure: &config.AzureConfig{
				AKS: true,
			}}},
			wantErr:    true,
			wantErrSub: "at least one node-group is required",
		},
		{
			name:    "AKS with an invalid agent-pool name is rejected",
			secrets: &config.SecretsConfig{Azure: &config.AzureCredentials{}},
			general: &config.GeneralConfig{Cloud: config.CloudConfig{Azure: &config.AzureConfig{
				AKS: true,
				NodeGroups: []config.AzureAutoScalableNodeGroup{
					aksNodeGroup("Primary-Pool"),
				},
			}}},
			wantErr:    true,
			wantErrSub: "is not a valid AKS agent-pool name",
		},
	}, validateAzureConfig)
}

// selfManagedAzureConfig returns an AzureConfig carrying every field the
// self-managed (kubeadm) validation path requires.
func selfManagedAzureConfig() *config.AzureConfig {
	return &config.AzureConfig{
		SSHPublicKey:         "ssh-ed25519 AAAA",
		StorageAccount:       "clustersa",
		AADApplication:       &config.AADApplication{PrincipalID: "principal"},
		WorkloadIdentity:     &config.WorkloadIdentity{},
		CanonicalUbuntuImage: &config.CanonicalUbuntuImage{Offer: "offer", SKU: "sku"},
		ControlPlane:         &config.AzureControlPlane{},
	}
}

// aksNodeGroup returns a minimal AKS node-group with the given agent-pool name.
func aksNodeGroup(name string) config.AzureAutoScalableNodeGroup {
	return config.AzureAutoScalableNodeGroup{
		AutoScalableNodeGroup: config.AutoScalableNodeGroup{
			NodeGroup: config.NodeGroup{Name: name},
			MinSize:   1,
			Maxsize:   3,
		},
		VMSize:     "Standard_D2s_v3",
		DiskSizeGB: 128,
	}
}

func TestValidateHetznerConfig(t *testing.T) {
	tests := []struct {
		name       string
		secrets    *config.SecretsConfig
		general    *config.GeneralConfig
		wantErr    bool
		wantErrSub string
	}{
		{
			name:    "missing Hetzner credentials is rejected",
			secrets: &config.SecretsConfig{},
			general: &config.GeneralConfig{
				Cloud: config.CloudConfig{
					Hetzner: &config.HetznerConfig{Mode: constants.HetznerModeHCloud},
				},
			},
			wantErr:    true,
			wantErrSub: "hetzner credentials not provided",
		},
		{
			name: "missing API token is rejected (bare-metal still needs it)",
			secrets: &config.SecretsConfig{Hetzner: &config.HetznerCredentials{
				APIToken: "",
			}},
			general: &config.GeneralConfig{
				Cloud: config.CloudConfig{
					Hetzner: &config.HetznerConfig{Mode: constants.HetznerModeBareMetal},
				},
			},
			wantErr:    true,
			wantErrSub: "hetzner.apiToken is required",
		},
		{
			name: "VPN cluster type with non-hcloud mode is rejected",
			secrets: &config.SecretsConfig{Hetzner: &config.HetznerCredentials{
				APIToken: "test-token",
			}},
			general: &config.GeneralConfig{
				Cluster: config.ClusterConfig{Type: constants.ClusterTypeVPN},
				Cloud: config.CloudConfig{Hetzner: &config.HetznerConfig{
					Mode:             constants.HetznerModeBareMetal,
					HCloudVPNCluster: &config.HCloudVPNClusterConfig{Name: "vpn"},
				}},
			},
			wantErr:    true,
			wantErrSub: "VPN cluster can only exist in HCloud",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			withParsedConfig(t, tc.general, tc.secrets)

			err := validateHetznerConfig(context.Background())
			if tc.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErrSub)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestValidateHCloudConfig(t *testing.T) {
	tests := []struct {
		name       string
		general    *config.GeneralConfig
		secrets    *config.SecretsConfig
		wantErr    bool
		wantErrSub string
	}{
		{
			name: "missing HCloud details is rejected",
			general: &config.GeneralConfig{
				Cloud: config.CloudConfig{
					Hetzner: &config.HetznerConfig{Mode: constants.HetznerModeHCloud},
				},
			},
			wantErr:    true,
			wantErrSub: "HCloud specific details not provided",
		},
		{
			name: "control-plane in HCloud but no HCloud control-plane details is rejected",
			general: &config.GeneralConfig{
				Cloud: config.CloudConfig{
					Hetzner: &config.HetznerConfig{
						Mode:   constants.HetznerModeHCloud,
						HCloud: &config.HCloudConfig{},
					},
				},
			},
			wantErr:    true,
			wantErrSub: "HCloud specific control-plane details not provided",
		},
		{
			name: "HCloud + control-plane provided passes",
			general: &config.GeneralConfig{
				Cloud: config.CloudConfig{
					Hetzner: &config.HetznerConfig{
						Mode:         constants.HetznerModeHCloud,
						HCloud:       &config.HCloudConfig{},
						ControlPlane: config.HetznerControlPlane{HCloud: &config.HCloudControlPlane{}},
					},
				},
			},
		},
		{
			name: "HCloud control-plane load-balancer endpoint cannot be an IP address",
			general: &config.GeneralConfig{
				Cloud: config.CloudConfig{
					Hetzner: &config.HetznerConfig{
						Mode:   constants.HetznerModeHCloud,
						HCloud: &config.HCloudConfig{},
						ControlPlane: config.HetznerControlPlane{
							HCloud: &config.HCloudControlPlane{
								LoadBalancer: config.HCloudControlPlaneLoadBalancer{
									Endpoint: "1.2.3.4",
								},
							},
						},
					},
				},
			},
			wantErr:    true,
			wantErrSub: "must be a DNS name, not an IP address",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			origGeneral := config.ParsedGeneralConfig
			origSecrets := config.ParsedSecretsConfig
			t.Cleanup(func() {
				config.ParsedGeneralConfig = origGeneral
				config.ParsedSecretsConfig = origSecrets
			})
			config.ParsedGeneralConfig = tc.general

			// Default to a valid stub secrets so cases that don't
			// care about the apiToken precondition still exercise
			// their original assertion. The "missing token"
			// regression overrides this with an empty token.
			secrets := tc.secrets
			if secrets == nil {
				secrets = &config.SecretsConfig{
					Hetzner: &config.HetznerCredentials{APIToken: "stub-token"},
				}
			}
			config.ParsedSecretsConfig = secrets

			err := validateHCloudConfig()
			if tc.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErrSub)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestValidateHetznerBareMetalConfig(t *testing.T) {
	tests := []struct {
		name       string
		secrets    *config.SecretsConfig
		general    *config.GeneralConfig
		wantErr    bool
		wantErrSub string
	}{
		{
			name:    "missing robot user/password is rejected",
			secrets: &config.SecretsConfig{Hetzner: &config.HetznerCredentials{}},
			general: &config.GeneralConfig{
				Cloud: config.CloudConfig{
					Hetzner: &config.HetznerConfig{Mode: constants.HetznerModeBareMetal},
				},
			},
			wantErr:    true,
			wantErrSub: "hetzner robot user and password not provided",
		},
		{
			name: "missing BareMetal section is rejected",
			secrets: &config.SecretsConfig{
				Hetzner: &config.HetznerCredentials{Robot: &config.HetznerRobotCredentials{}},
			},
			general: &config.GeneralConfig{
				Cloud: config.CloudConfig{
					Hetzner: &config.HetznerConfig{Mode: constants.HetznerModeBareMetal},
				},
			},
			wantErr:    true,
			wantErrSub: "hetzner bare metal specific details not provided",
		},
		{
			name: "hybrid mode without VSwitch is rejected",
			secrets: &config.SecretsConfig{
				Hetzner: &config.HetznerCredentials{Robot: &config.HetznerRobotCredentials{}},
			},
			general: &config.GeneralConfig{
				Cloud: config.CloudConfig{
					Hetzner: &config.HetznerConfig{
						Mode:      constants.HetznerModeHybrid,
						BareMetal: &config.HetznerBareMetalConfig{},
					},
				},
			},
			wantErr:    true,
			wantErrSub: "VSwitch details not provided",
		},
		{
			name: "control-plane in bare metal but no bare-metal CP details is rejected",
			secrets: &config.SecretsConfig{
				Hetzner: &config.HetznerCredentials{Robot: &config.HetznerRobotCredentials{}},
			},
			general: &config.GeneralConfig{
				Cloud: config.CloudConfig{
					Hetzner: &config.HetznerConfig{
						Mode:      constants.HetznerModeBareMetal,
						BareMetal: &config.HetznerBareMetalConfig{},
					},
				},
			},
			wantErr:    true,
			wantErrSub: "hetzner bare metal specific control-plane details not provided",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			withParsedConfig(t, tc.general, tc.secrets)

			err := validateHetznerBareMetalConfig()
			if tc.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErrSub)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestValidateAutoScalableNodeGroup(t *testing.T) {
	tests := []struct {
		name       string
		ng         *config.AutoScalableNodeGroup
		wantErr    bool
		wantErrSub string
	}{
		{
			name: "min <= max passes",
			ng: &config.AutoScalableNodeGroup{
				NodeGroup: config.NodeGroup{Name: "ng-a"},
				MinSize:   1,
				Maxsize:   3,
			},
		},
		{
			name: "min == max passes",
			ng: &config.AutoScalableNodeGroup{
				NodeGroup: config.NodeGroup{Name: "ng-b"},
				MinSize:   2,
				Maxsize:   2,
			},
		},
		{
			name: "min > max is rejected",
			ng: &config.AutoScalableNodeGroup{
				NodeGroup: config.NodeGroup{Name: "ng-c"},
				MinSize:   5,
				Maxsize:   2,
			},
			wantErr:    true,
			wantErrSub: `node-group "ng-c"`,
		},
		{
			name: "invalid label propagates from validateNodeGroup",
			ng: &config.AutoScalableNodeGroup{
				NodeGroup: config.NodeGroup{
					Name:   "ng-d",
					Labels: map[string]string{"example.com/team": "platform"},
				},
				MinSize: 1,
				Maxsize: 1,
			},
			wantErr:    true,
			wantErrSub: "should belong to one of these domains",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateAutoScalableNodeGroup(tc.ng)
			if tc.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErrSub)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestValidateNodeGroup(t *testing.T) {
	tests := []struct {
		name       string
		ng         *config.NodeGroup
		wantErr    bool
		wantErrSub string
	}{
		{
			name: "node-group with no labels/taints passes",
			ng:   &config.NodeGroup{Name: "ng-a"},
		},
		{
			name: "node-group with invalid label is rejected",
			ng: &config.NodeGroup{
				Name:   "ng-b",
				Labels: map[string]string{"example.com/team": "platform"},
			},
			wantErr:    true,
			wantErrSub: "should belong to one of these domains",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateNodeGroup(tc.ng)
			if tc.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErrSub)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestValidateObmondoMonitoringConfig(t *testing.T) {
	tests := []struct {
		name       string
		setup      func(t *testing.T) *config.ObmondoConfig
		wantErr    bool
		wantErrSub string
	}{
		{
			// monitoring alone is an opensource-legal request for
			// kube-prometheus; the Obmondo wiring keys off the certificate
			// instead (see config.ObmondoIntegrationEnabled).
			name: "monitoring without any cert is allowed",
			setup: func(t *testing.T) *config.ObmondoConfig {
				return &config.ObmondoConfig{Monitoring: true}
			},
			wantErr: false,
		},
		{
			name: "a key without its certificate is rejected",
			setup: func(t *testing.T) *config.ObmondoConfig {
				keyPath := filepath.Join(t.TempDir(), "key.pem")
				require.NoError(t, os.WriteFile(keyPath, []byte("k"), 0o600))
				return &config.ObmondoConfig{Monitoring: true, KeyPath: keyPath}
			},
			wantErr:    true,
			wantErrSub: "obmondo.certPath is empty",
		},
		{
			name: "empty KeyPath is rejected",
			setup: func(t *testing.T) *config.ObmondoConfig {
				certPath := filepath.Join(t.TempDir(), "cert.pem")
				require.NoError(t, os.WriteFile(certPath, []byte("c"), 0o600))
				return &config.ObmondoConfig{Monitoring: true, CertPath: certPath}
			},
			wantErr:    true,
			wantErrSub: "obmondo.keyPath is empty",
		},
		{
			name: "missing Cert file is rejected",
			setup: func(t *testing.T) *config.ObmondoConfig {
				return &config.ObmondoConfig{
					Monitoring: true,
					CertPath:   "/non/existent/cert.pem",
					KeyPath:    "/non/existent/key.pem",
				}
			},
			wantErr:    true,
			wantErrSub: "obmondo.certPath",
		},
		{
			name: "valid Cert + Key passes",
			setup: func(t *testing.T) *config.ObmondoConfig {
				dir := t.TempDir()
				certPath := filepath.Join(dir, "c.pem")
				key := filepath.Join(dir, "k.pem")
				require.NoError(t, os.WriteFile(certPath, testCertPEM(t, "demo.acme"), 0o600))
				require.NoError(t, os.WriteFile(key, []byte("k"), 0o600))
				return &config.ObmondoConfig{Monitoring: true, CertPath: certPath, KeyPath: key}
			},
		},
		{
			// A file that exists but is not a certificate would otherwise
			// surface as a render failure, after the operator has stopped
			// looking at their config.
			name: "a certPath that is not an X.509 cert is rejected",
			setup: func(t *testing.T) *config.ObmondoConfig {
				dir := t.TempDir()
				certPath := filepath.Join(dir, "c.pem")
				key := filepath.Join(dir, "k.pem")
				require.NoError(t, os.WriteFile(certPath, []byte("not a certificate"), 0o600))
				require.NoError(t, os.WriteFile(key, []byte("k"), 0o600))
				return &config.ObmondoConfig{Monitoring: true, CertPath: certPath, KeyPath: key}
			},
			wantErr:    true,
			wantErrSub: "not a readable X.509 certificate",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateObmondoMonitoring(tc.setup(t), os.Stat)
			if tc.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErrSub)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestValidateConfigHelpers(t *testing.T) {
	tests := []struct {
		name       string
		validate   func() error
		wantErr    bool
		wantErrSub string
	}{
		{
			name:       "cluster name rejects dots",
			validate:   func() error { return validateClusterName("prod.eu") },
			wantErr:    true,
			wantErrSub: "dots",
		},
		{
			name:       "cluster type rejects VPN for non-Hetzner provider",
			validate:   func() error { return validateClusterType(constants.ClusterTypeVPN, constants.CloudProviderAWS) },
			wantErr:    true,
			wantErrSub: "Hetzner",
		},
		{
			name: "KubeAid version is required for non-local providers",
			validate: func() error {
				return validateKubeAidForkVersion(t.Context(),
					config.KubeAidForkConfig{Version: ""}, constants.CloudProviderAWS)
			},
			wantErr:    true,
			wantErrSub: "non-local",
		},
		{
			name: "KubeAid version is optional for local provider",
			validate: func() error {
				return validateKubeAidForkVersion(t.Context(),
					config.KubeAidForkConfig{Version: ""}, constants.CloudProviderLocal)
			},
		},
		{
			name: "KubeAid version rejects literal latest",
			validate: func() error {
				return validateKubeAidForkVersion(t.Context(),
					config.KubeAidForkConfig{Version: "latest"}, constants.CloudProviderLocal)
			},
			wantErr:    true,
			wantErrSub: "latest",
		},
		{
			name: "KubeAid version rejects 40-char hex commit hash",
			validate: func() error {
				return validateKubeAidForkVersion(t.Context(),
					config.KubeAidForkConfig{Version: "0123456789abcdef0123456789abcdef01234567"},
					constants.CloudProviderLocal)
			},
			wantErr:    true,
			wantErrSub: "commit hash",
		},
		{
			name: "KubeAid version rejects 64-char hex commit hash",
			validate: func() error {
				return validateKubeAidForkVersion(t.Context(),
					config.KubeAidForkConfig{Version: strings.Repeat("a", 64)},
					constants.CloudProviderLocal)
			},
			wantErr:    true,
			wantErrSub: "commit hash",
		},
		{
			name: "additional users rejects ubuntu user",
			validate: func() error {
				return validateAdditionalUsers([]config.UserConfig{{Name: "ubuntu", SSHPublicKey: validSSHPublicKey}})
			},
			wantErr:    true,
			wantErrSub: "ubuntu",
		},
		{
			name: "additional users rejects invalid SSH public key",
			validate: func() error {
				return validateAdditionalUsers([]config.UserConfig{{Name: "alice", SSHPublicKey: "not-a-key"}})
			},
			wantErr:    true,
			wantErrSub: "alice",
		},
		{
			name: "Obmondo monitoring alone needs no cert",
			validate: func() error {
				return validateObmondoMonitoring(&config.ObmondoConfig{Monitoring: true}, statOK)
			},
			wantErr: false,
		},
		{
			name: "Obmondo monitoring requires key path",
			validate: func() error {
				return validateObmondoMonitoring(
					&config.ObmondoConfig{Monitoring: true, CertPath: "cert.pem"},
					statOK,
				)
			},
			wantErr:    true,
			wantErrSub: "keyPath",
		},
		{
			name: "Obmondo monitoring returns stat error",
			validate: func() error {
				return validateObmondoMonitoring(
					&config.ObmondoConfig{Monitoring: true, CertPath: "cert.pem", KeyPath: "key.pem"},
					func(string) (os.FileInfo, error) { return nil, errors.New("missing") },
				)
			},
			wantErr:    true,
			wantErrSub: "certPath",
		},
		{
			name: "config struct tags returns validation errors",
			validate: func() error {
				return validateConfigStructTags(&config.GeneralConfig{}, &config.SecretsConfig{})
			},
			wantErr:    true,
			wantErrSub: "general config",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.validate()
			if tc.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErrSub)
				return
			}
			require.NoError(t, err)
		})
	}
}

const validSSHPublicKey = "ssh-ed25519 " +
	"AAAAC3NzaC1lZDI1NTE5AAAAIKfOCyJYhRVTYzdoqhk0h/kyRfd58+EmrBHqvq4ML8rf test@example"

func statOK(string) (os.FileInfo, error) {
	return nil, nil
}

func TestValidateACMEDNS01(t *testing.T) {
	dns01 := &config.ACMEDNS01Config{Provider: "cloudflare", DNSZones: []string{"acme.com"}}
	token := &config.ACMECredentials{CloudflareAPIToken: "cf-token"}

	tests := []struct {
		name       string
		cluster    config.ClusterConfig
		acmeCreds  *config.ACMECredentials
		wantErrSub string
	}{
		{
			name:    "block absent: no-op regardless of credentials",
			cluster: config.ClusterConfig{},
		},
		{
			name:       "dns01 without acmeEmail: rejected",
			cluster:    config.ClusterConfig{ACMEDNS01: dns01},
			acmeCreds:  token,
			wantErrSub: "cluster.acmeEmail is required",
		},
		{
			name:       "dns01 without the acme secrets block: rejected",
			cluster:    config.ClusterConfig{ACMEEmail: "ops@acme.com", ACMEDNS01: dns01},
			acmeCreds:  nil,
			wantErrSub: "acme.cloudflareApiToken is required",
		},
		{
			name:       "dns01 with empty token: rejected",
			cluster:    config.ClusterConfig{ACMEEmail: "ops@acme.com", ACMEDNS01: dns01},
			acmeCreds:  &config.ACMECredentials{},
			wantErrSub: "acme.cloudflareApiToken is required",
		},
		{
			name:      "fully configured: accepted",
			cluster:   config.ClusterConfig{ACMEEmail: "ops@acme.com", ACMEDNS01: dns01},
			acmeCreds: token,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateACMEDNS01(tc.cluster, tc.acmeCreds)
			if tc.wantErrSub != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErrSub)
				return
			}
			require.NoError(t, err)
		})
	}
}

// The struct tag validation can't catch this ('required' passes for an empty
// non-nil slice, which is what 'hosts: []' parses to) — so
// validateBareMetalConfig must.
func TestValidateBareMetalConfigRejectsZeroControlPlaneHosts(t *testing.T) {
	originalGeneralConfig := config.ParsedGeneralConfig
	t.Cleanup(func() { config.ParsedGeneralConfig = originalGeneralConfig })

	config.ParsedGeneralConfig = &config.GeneralConfig{
		Cloud: config.CloudConfig{
			BareMetal: &config.BareMetalConfig{
				ControlPlane: config.BareMetalControlPlane{
					Hosts: []*config.BareMetalHost{},
				},
			},
		},
	}

	err := validateBareMetalConfig()

	require.Error(t, err)
	assert.Contains(t, err.Error(), "control-plane hosts")
}

// testCertPEM mints a self-signed certificate carrying cn, so validation
// that parses the file has something real to parse.
func testCertPEM(t *testing.T, cn string) []byte {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: cn},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}

	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)

	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func TestValidateKubeaidConfigRepoURL(t *testing.T) {
	assert.NoError(t, validateKubeaidConfigRepoURL("git@github.com:you/kubeaid-config.git"))
	assert.NoError(t, validateKubeaidConfigRepoURL("ssh://git@gitea.example.com:2222/you/kubeaid-config.git"))
	assert.ErrorContains(t, validateKubeaidConfigRepoURL("https://github.com/you/kubeaid-config.git"), "SSH URL")
}

func TestValidateSeparateGitKeys(t *testing.T) {
	ctx := context.Background()
	argoCDKey := config.SSHKeyPairConfig{PrivateKeyFilePath: "~/.ssh/kubeaid-demo-argocd"}
	samePath := config.GitConfig{SSHKeyPairConfig: &config.SSHKeyPairConfig{PrivateKeyFilePath: "~/.ssh/kubeaid-demo-argocd"}}

	t.Run("bootstrap refuses one key for both", func(t *testing.T) {
		resetRejectSharedGitKey(t)
		RejectSharedGitKey = true
		assert.ErrorContains(t, validateSeparateGitKeys(ctx, samePath, argoCDKey), "must be read-only")
	})

	// A cluster made with one key must still be upgraded, recovered or deleted.
	t.Run("other commands warn", func(t *testing.T) {
		resetRejectSharedGitKey(t)
		RejectSharedGitKey = false
		printed := captureOperatorOutput(t)
		assert.NoError(t, validateSeparateGitKeys(ctx, samePath, argoCDKey))
		assert.Contains(t, printed.String(), "must be read-only")
		assert.Contains(t, printed.String(), "`cluster bootstrap` refuses")
	})

	pushKey := config.GitConfig{SSHKeyPairConfig: &config.SSHKeyPairConfig{PrivateKeyFilePath: "~/.ssh/kubeaid-demo-push"}}
	assert.NoError(t, validateSeparateGitKeys(ctx, pushKey, argoCDKey))

	agent := config.GitConfig{SSHKeyPairConfig: &config.SSHKeyPairConfig{UseSSHAgent: true}}
	assert.NoError(t, validateSeparateGitKeys(ctx, agent, argoCDKey))
}

func resetRejectSharedGitKey(t *testing.T) {
	t.Helper()
	prev := RejectSharedGitKey
	t.Cleanup(func() { RejectSharedGitKey = prev })
}

// k0s installs on the machine clusteraid runs on, so a macOS machine can only run K3D.
func TestValidateLocalConfig(t *testing.T) {
	t.Parallel()

	k0s := &config.LocalConfig{Distribution: constants.LocalDistributionK0s}
	require.NoError(t, validateLocalConfig(k0s, "v1.36.8", "linux"))
	require.ErrorContains(t, validateLocalConfig(k0s, "v1.36.8", "darwin"), "this machine runs darwin: set cloud.local.distribution to k3d")
	require.ErrorContains(t, validateLocalConfig(k0s, "v1.37.0", "linux"), "set cluster.k8sVersion to v1.37.1 or later")
	require.NoError(t, validateLocalConfig(&config.LocalConfig{Distribution: constants.LocalDistributionK3d}, "v1.37.0", "darwin"))
}

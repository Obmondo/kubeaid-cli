// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package prompt

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/creasty/defaults"
	validatorV10 "github.com/go-playground/validator/v10"
	nonStandardValidators "github.com/go-playground/validator/v10/non-standard/validators"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/Obmondo/kubeaid-cli/pkg/config"
)

// TestRenderHetznerBareMetalWorkload renders the prompt templates
// against a realistic acme-style config and asserts the resulting
// general.yaml carries the bare-metal block — proves the validation
// failure the operator hit in the prompt UX is fixed
// (cloud.hetzner.controlPlane.bareMetal + bareMetalHosts now render).
func TestRenderHetznerBareMetalWorkload(t *testing.T) {
	lockdown := true
	cfg := &PromptedConfig{
		SSHUsername:                "git",
		UseSSHAgent:                true,
		HetznerUseSSHAgent:         true,
		KubeaidForkURL:             "https://github.com/Obmondo/kubeaid.git",
		KubeaidVersion:             "29.0.9",
		KubeaidConfigForkURL:       "git@github.com:acme/kubeaid-config.git",
		ClusterName:                "bm-acme",
		ClusterType:                "workload",
		K8sVersion:                 "v1.35.4",
		Lockdown:                   &lockdown,
		NetBirdDNS:                 "netbird.vpn.acme.com",
		NetBirdDNSZone:             "bm-acme.local",
		NetBirdAPIKey:              "nbp_faketoken",
		KubeaidConfigDeployKeyPath: "/tmp/ssh-priv",

		CloudProvider:     "hetzner",
		HetznerMode:       "bare-metal",
		HetznerSSHKeyName: "bm-acme",
		HetznerCPReplicas: "3",

		HetznerVSwitchName:       "bm-acme-vswitch",
		HetznerVSwitchVLANID:     "4002",
		HetznerVSwitchSubnetCIDR: "10.0.1.0/24",

		HetznerBMCPServerIDs:          []string{"1234567", "1234568", "1234569"},
		HetznerBMCPPrivateIPs:         []string{"10.0.1.1", "10.0.1.2", "10.0.1.3"},
		HetznerBMCPRegions:            []string{"fsn1"},
		HetznerBMNodeGroupName:        "workers",
		HetznerBMNodeGroupServerIDs:   []string{"1234570"},
		HetznerBMNodeGroupPrivateIPs:  []string{"10.0.1.10"},
		HetznerBMEndpointHost:         "1.2.3.4",
		HetznerBMEndpointIsFailoverIP: true,
		HetznerBMServerPublicIPs: map[string]string{
			"1234567": "5.5.5.1",
			"1234568": "5.5.5.2",
			"1234569": "5.5.5.3",
			"1234570": "5.5.5.4",
		},

		HetznerAPIToken:      "fake-token",
		HetznerRobotUser:     "fake-user",
		HetznerRobotPassword: "fake-pass",
	}

	dir := t.TempDir()
	require.NoError(t, writeConfigFiles(dir, cfg))

	body, err := os.ReadFile(filepath.Join(dir, "general.yaml"))
	require.NoError(t, err)
	general := string(body)
	t.Logf("--- rendered general.yaml ---\n%s", general)

	// Sanity: hcloud fields must NOT leak into a bare-metal render
	// (the bug that prevented `kubeaid-cli cluster bootstrap` from
	// passing validation).
	assert.NotContains(t, general, "machineType:", "hcloud machineType leaked into bare-metal render")
	assert.NotContains(t, general, "loadBalancer:", "hcloud loadBalancer block leaked into bare-metal render")
	assert.NotContains(t, general, "hcloudServersSubnetCIDR", "hcloud subnet leaked into bare-metal render")

	// Bare-metal control plane.
	assert.Contains(t, general, "bareMetal:")
	assert.Contains(t, general, "isFailoverIP: true")
	assert.Contains(t, general, "host: 1.2.3.4")
	assert.Contains(t, general, `serverID: "1234567"`)
	assert.Contains(t, general, `serverID: "1234568"`)
	assert.Contains(t, general, `serverID: "1234569"`)
	assert.Contains(t, general, "privateIP: 10.0.1.1")
	assert.Contains(t, general, "privateIP: 10.0.1.2")
	assert.Contains(t, general, "privateIP: 10.0.1.3")
	// Robot lookup IPs appear as informational comments.
	assert.Contains(t, general, "Robot main IP: 5.5.5.1")

	// vSwitch block rendered so the operator has the network plumbing
	// captured alongside the cluster — follow-up branch will wire
	// kubeaid-cli's CreateVSwitch into the pure-BM path and pick this
	// up automatically.
	assert.Contains(t, general, "vSwitch:")
	assert.Contains(t, general, "name: bm-acme-vswitch")
	assert.Contains(t, general, "vlanID: 4002")
	assert.Contains(t, general, `subnetCIDRBlock: "10.0.1.0/24"`)

	// Workload lockdown: NetBird Mgmt DNS + cluster.lockdown rendered;
	// no apiServer.oidc / keycloak block on a workload cluster.
	assert.Contains(t, general, "dns: netbird.vpn.acme.com")
	assert.Contains(t, general, "lockdown: true")
	assert.NotContains(t, general, "oidc:")
	assert.NotContains(t, general, "keycloak:")

	// Cilium host-firewall block rendered with its defaults (enabled, empty
	// allowSshFrom + allowPublic) so prompt-generated configs document the
	// public-NIC lockdown knobs; see docs/architecture/hetzner-bare-metal-network-surface.md.
	// Note: allowPublic is not rendered into the CCNP (publicPorts is fixed
	// in the chart) — the field is preserved for operators to migrate to the
	// chart overlay; kubeaid-cli warns at parse time if it is non-empty.
	assert.Contains(t, general, "firewall:")
	assert.Contains(t, general, "allowSshFrom: []")
	assert.Contains(t, general, "allowPublic: []")

	// Bare-metal node group.
	assert.Contains(t, general, "name: workers")
	assert.Contains(t, general, `serverID: "1234570"`)
	assert.Contains(t, general, "privateIP: 10.0.1.10")

	// Control-plane regions populated from the chosen Robot servers'
	// DCs — without this the rendered values-capi-cluster.yaml carries
	// `regions: []` and ArgoCD's CAPH schema check (minItems: 1)
	// rejects the sync.
	assert.Contains(t, general, "regions:")
	assert.Contains(t, general, "- fsn1")
	assert.NotContains(t, general, "regions: []", "bare-metal must NOT emit an empty regions list")

	// Rendered general.yaml must NOT carry static zfs blocks anywhere —
	// the storage-plan approval flow is what owns the value, and the
	// `default:"220"` struct tags supply 220 if the file omits it. A
	// static literal here misleads operators into thinking 220 is baked
	// in (it isn't; struct default is) and would silently drift if any
	// of the three positions were hand-edited.
	assert.NotContains(t, general, "zfs:",
		"general.yaml.tmpl must not bake any static zfs blocks; struct defaults supply the value")

	// Cluster-level fields rendered the same way as hcloud.
	assert.Contains(t, general, "name: bm-acme")
	assert.Contains(t, general, "type: workload")
	assert.Contains(t, general, "mode: bare-metal")
	assert.NotContains(t, general, "issuerUrl:", "no apiServer.oidc on a workload cluster")

	secrets, err := os.ReadFile(filepath.Join(dir, "secrets.yaml"))
	require.NoError(t, err)
	// Values are %q-quoted in secrets.yaml so Hetzner Robot tokens
	// containing YAML metacharacters (#, :, leading -, etc.) survive
	// round-tripping; see render_secrets_test.go for the bug-fix
	// regression cases.
	assert.Contains(t, string(secrets), `user: "fake-user"`)
	assert.Contains(t, string(secrets), `password: "fake-pass"`)

	// The crux of the original bug: the rendered general.yaml must
	// pass struct-level validation. validateConfigStructTags is the
	// exact path bootstrap took when it produced
	// `'GeneralConfig.Cloud.Hetzner.ControlPlane' Error:Field validation for 'ControlPlane' failed on the 'required' tag`.
	parsed := &config.GeneralConfig{}
	//nolint:musttag // GeneralConfig has hydrated runtime fields without yaml tags by design — same waiver as pkg/config/parser/parse.go.
	require.NoError(t, yaml.Unmarshal(body, parsed),
		"rendered general.yaml should unmarshal cleanly")

	// Apply creasty/defaults same as pkg/config/parser/parse.go:63 does in
	// production. Without this step, struct fields tagged with `default:"…"`
	// stay zero-valued after yaml.Unmarshal, so validators that rely on
	// the default (e.g. ZFSConfig.Size's `required,gt=0` default:"220")
	// would fail here even though the production parse path satisfies them.
	require.NoError(t, defaults.Set(parsed),
		"rendered general.yaml should accept defaults.Set (matches parse.go path)")

	v := validatorV10.New(validatorV10.WithRequiredStructEnabled())
	require.NoError(t, v.RegisterValidation("notblank", nonStandardValidators.NotBlank))

	// Validating the Cloud.Hetzner sub-struct in isolation keeps the
	// test focused on the bug we're fixing (the rest of the struct
	// has required ArgoCD / Forks / etc. that aren't load-bearing
	// for this regression).
	require.NotNil(t, parsed.Cloud.Hetzner, "rendered YAML must include cloud.hetzner")
	err = v.Struct(parsed.Cloud.Hetzner)
	assert.NoError(t, err, "rendered Hetzner bare-metal block must satisfy validate tags")
}

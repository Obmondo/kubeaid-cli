// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package parser

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/creasty/defaults"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/Obmondo/kubeaid-cli/pkg/config"
	"github.com/Obmondo/kubeaid-cli/pkg/constants"
	"github.com/Obmondo/kubeaid-cli/pkg/globals"
)

func TestConfigFilesExist(t *testing.T) {
	original := globals.ConfigsDirectory
	t.Cleanup(func() { globals.ConfigsDirectory = original })

	tests := []struct {
		name    string
		setup   func(t *testing.T) string
		want    bool
		wantErr bool
	}{
		{
			name: "both files present",
			setup: func(t *testing.T) string {
				dir := t.TempDir()
				require.NoError(t, os.WriteFile(
					filepath.Join(dir, "general.yaml"), []byte(""), 0o600,
				))
				require.NoError(t, os.WriteFile(
					filepath.Join(dir, "secrets.yaml"), []byte(""), 0o600,
				))
				return dir
			},
			want: true,
		},
		{
			name: "general.yaml missing",
			setup: func(t *testing.T) string {
				dir := t.TempDir()
				require.NoError(t, os.WriteFile(
					filepath.Join(dir, "secrets.yaml"), []byte(""), 0o600,
				))
				return dir
			},
			want: false,
		},
		{
			name: "secrets.yaml missing",
			setup: func(t *testing.T) string {
				dir := t.TempDir()
				require.NoError(t, os.WriteFile(
					filepath.Join(dir, "general.yaml"), []byte(""), 0o600,
				))
				return dir
			},
			want: false,
		},
		{
			name: "neither file present",
			setup: func(t *testing.T) string {
				return t.TempDir()
			},
			want: false,
		},
		{
			name: "ConfigsDirectory points at a regular file errors",
			setup: func(t *testing.T) string {
				p := filepath.Join(t.TempDir(), "not-a-dir")
				require.NoError(t, os.WriteFile(p, []byte(""), 0o600))
				return p
			},
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			globals.ConfigsDirectory = tc.setup(t)

			got, err := ConfigFilesExist(globals.ConfigsDirectory)
			if tc.wantErr {
				require.Error(t, err)
				assert.True(
					t,
					strings.Contains(err.Error(), "checking"),
					"unexpected error message: %v",
					err,
				)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestDetectCloudProviderName(t *testing.T) {
	tests := []struct {
		name string
		cfg  config.CloudConfig
		want string
	}{
		{
			name: "AWS",
			cfg:  config.CloudConfig{AWS: &config.AWSConfig{}},
			want: constants.CloudProviderAWS,
		},
		{
			name: "Azure",
			cfg:  config.CloudConfig{Azure: &config.AzureConfig{}},
			want: constants.CloudProviderAzure,
		},
		{
			name: "Hetzner",
			cfg:  config.CloudConfig{Hetzner: &config.HetznerConfig{}},
			want: constants.CloudProviderHetzner,
		},
		{
			name: "BareMetal",
			cfg:  config.CloudConfig{BareMetal: &config.BareMetalConfig{}},
			want: constants.CloudProviderBareMetal,
		},
		{
			name: "BYOH",
			cfg:  config.CloudConfig{BYOH: &config.BYOHConfig{}},
			want: constants.CloudProviderBYOH,
		},
		{
			name: "Local",
			cfg:  config.CloudConfig{Local: &config.LocalConfig{}},
			want: constants.CloudProviderLocal,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			originalCfg := config.ParsedGeneralConfig
			originalProvider := globals.CloudProviderName
			t.Cleanup(func() {
				config.ParsedGeneralConfig = originalCfg
				globals.CloudProviderName = originalProvider
			})

			config.ParsedGeneralConfig = &config.GeneralConfig{Cloud: tc.cfg}
			globals.CloudProviderName = ""

			detectCloudProviderName()
			assert.Equal(t, tc.want, globals.CloudProviderName)
		})
	}
}

func TestHydrateCABundle(t *testing.T) {
	tests := []struct {
		name       string
		setup      func(t *testing.T) string
		wantBundle []byte
		wantPanic  bool
	}{
		{
			name:       "empty CABundlePath is a no-op",
			setup:      func(t *testing.T) string { return "" },
			wantBundle: nil,
		},
		{
			name: "valid CABundlePath populates the bundle",
			setup: func(t *testing.T) string {
				p := filepath.Join(t.TempDir(), "ca.pem")
				require.NoError(t, os.WriteFile(p, []byte("-----BEGIN CERT-----"), 0o600))
				return p
			},
			wantBundle: []byte("-----BEGIN CERT-----"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			originalCfg := config.ParsedGeneralConfig
			t.Cleanup(func() { config.ParsedGeneralConfig = originalCfg })

			config.ParsedGeneralConfig = &config.GeneralConfig{
				Git: config.GitConfig{CABundlePath: tc.setup(t)},
			}

			hydrateCABundle(context.Background())
			assert.Equal(t, tc.wantBundle, config.ParsedGeneralConfig.Git.CABundle)
		})
	}
}

// TestHydrateHetznerZFSSizes runs the parse-path order (unmarshal →
// hydrateHetznerZFSSizes → defaults.Set) over general.yaml snippets and
// checks the zfs.size each position ends up with.
func TestHydrateHetznerZFSSizes(t *testing.T) {
	tests := []struct {
		name             string
		hetznerYAML      string
		wantTop          int
		wantControlPlane int
		wantNodeGroups   []int
	}{
		{
			name: "nothing set: built-in default everywhere",
			hetznerYAML: `
    bareMetal: {}
    controlPlane:
      bareMetal: {}
    nodeGroups:
      bareMetal:
        - name: workers
`,
			wantTop:          constants.ZFSPoolDefaultSize,
			wantControlPlane: constants.ZFSPoolDefaultSize,
			wantNodeGroups:   []int{constants.ZFSPoolDefaultSize},
		},
		{
			name: "top-level only: every group inherits it",
			hetznerYAML: `
    bareMetal:
      zfs:
        size: 500
    controlPlane:
      bareMetal: {}
    nodeGroups:
      bareMetal:
        - name: workers-a
        - name: workers-b
`,
			wantTop:          500,
			wantControlPlane: 500,
			wantNodeGroups:   []int{500, 500},
		},
		{
			name: "per-group sizes are kept, below 200 GB included",
			hetznerYAML: `
    bareMetal:
      zfs:
        size: 500
    controlPlane:
      bareMetal:
        zfs:
          size: 300
    nodeGroups:
      bareMetal:
        - name: workers-a
          zfs:
            size: 150
        - name: workers-b
`,
			wantTop:          500,
			wantControlPlane: 300,
			wantNodeGroups:   []int{150, 500},
		},
		{
			name: "per-group size without a top-level one",
			hetznerYAML: `
    bareMetal: {}
    controlPlane:
      bareMetal:
        zfs:
          size: 300
    nodeGroups:
      bareMetal:
        - name: workers
`,
			wantTop:          constants.ZFSPoolDefaultSize,
			wantControlPlane: 300,
			wantNodeGroups:   []int{constants.ZFSPoolDefaultSize},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			originalCfg := config.ParsedGeneralConfig
			t.Cleanup(func() { config.ParsedGeneralConfig = originalCfg })

			config.ParsedGeneralConfig = &config.GeneralConfig{}
			//nolint:musttag
			require.NoError(t, yaml.Unmarshal([]byte("cloud:\n  hetzner:"+tc.hetznerYAML),
				config.ParsedGeneralConfig))

			hydrateHetznerZFSSizes()
			require.NoError(t, defaults.Set(config.ParsedGeneralConfig))

			hetznerConfig := config.ParsedGeneralConfig.Cloud.Hetzner
			assert.Equal(t, tc.wantTop, hetznerConfig.BareMetal.ZFS.Size, "top-level")
			assert.Equal(t, tc.wantControlPlane, hetznerConfig.ControlPlane.BareMetal.ZFS.Size,
				"control-plane")

			nodeGroupSizes := make([]int, 0, len(hetznerConfig.NodeGroups.BareMetal))
			for _, nodeGroup := range hetznerConfig.NodeGroups.BareMetal {
				nodeGroupSizes = append(nodeGroupSizes, nodeGroup.ZFS.Size)
			}
			assert.Equal(t, tc.wantNodeGroups, nodeGroupSizes, "node-groups")
		})
	}

	t.Run("tolerates missing bare-metal config and nil node-groups", func(t *testing.T) {
		originalCfg := config.ParsedGeneralConfig
		t.Cleanup(func() { config.ParsedGeneralConfig = originalCfg })

		for _, cloud := range []config.CloudConfig{
			{},
			{Hetzner: &config.HetznerConfig{}},
			{Hetzner: &config.HetznerConfig{
				BareMetal:  &config.HetznerBareMetalConfig{ZFS: config.ZFSConfig{Size: 500}},
				NodeGroups: config.HetznerNodeGroups{BareMetal: []*config.HetznerBareMetalNodeGroup{nil}},
			}},
		} {
			config.ParsedGeneralConfig = &config.GeneralConfig{Cloud: cloud}
			assert.NotPanics(t, hydrateHetznerZFSSizes)
		}
	})
}

func TestHydrateBYOHSSHPorts(t *testing.T) {
	originalCfg := config.ParsedGeneralConfig
	t.Cleanup(func() { config.ParsedGeneralConfig = originalCfg })

	config.ParsedGeneralConfig = &config.GeneralConfig{}
	//nolint:musttag
	require.NoError(t, yaml.Unmarshal([]byte(`
cloud:
  byoh:
    ssh:
      port: 2222
    controlPlane:
      hosts:
        - address: 10.0.0.1
          ssh: {privateKeyFilePath: /k}
    nodeGroups:
      - name: workers
        hosts:
          - address: 10.0.0.2
            ssh: {port: 2200}
`), config.ParsedGeneralConfig))

	hydrateBYOHSSHPorts()
	require.NoError(t, defaults.Set(config.ParsedGeneralConfig))

	byohConfig := config.ParsedGeneralConfig.Cloud.BYOH
	assert.Equal(t, uint(2222), byohConfig.ControlPlane.Hosts[0].SSH.Port, "a key-only override keeps the top-level port")
	assert.Equal(t, uint(2200), byohConfig.NodeGroups[0].Hosts[0].SSH.Port, "an explicit port is kept")
}

// A node group that leaves `labels` out keeps the defaults after it, in its own entry and in
// the entries that follow. Checked through zfs.size's default tag, without
// hydrateHetznerZFSSizes, which fills that one in anyway.
func TestNodeGroupsWithoutLabelsKeepLaterDefaults(t *testing.T) {
	tests := []struct {
		name        string
		hetznerYAML string
	}{
		{
			name: "in the same bare-metal group",
			hetznerYAML: `
    nodeGroups:
      bareMetal:
        - name: workers
`,
		},
		{
			name: "in a bare-metal group after an hcloud one",
			hetznerYAML: `
    nodeGroups:
      hcloud:
        - name: workers
      bareMetal:
        - name: storage
          labels:
            node-role.kubernetes.io/storage: ""
`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			generalConfig := &config.GeneralConfig{}
			//nolint:musttag
			require.NoError(t, yaml.Unmarshal([]byte("cloud:\n  hetzner:"+tc.hetznerYAML), generalConfig))
			require.NoError(t, defaults.Set(generalConfig))

			assert.Equal(t, 220, generalConfig.Cloud.Hetzner.NodeGroups.BareMetal[0].ZFS.Size)
		})
	}
}

// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package hetzner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/Obmondo/kubeaid-cli/pkg/config"
	"github.com/Obmondo/kubeaid-cli/pkg/globals"
	"github.com/Obmondo/kubeaid-cli/pkg/storageplanner/storageplan"
)

// writeGeneralYAML writes body as general.yaml in a temp configs
// directory and points globals.ConfigsDirectory at it for the test.
func writeGeneralYAML(t *testing.T, body string) string {
	t.Helper()

	dir := t.TempDir()
	path := filepath.Join(dir, "general.yaml")
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))

	orig := globals.ConfigsDirectory
	t.Cleanup(func() { globals.ConfigsDirectory = orig })
	globals.ConfigsDirectory = dir

	return path
}

// bareMetalConfig returns a HetznerConfig carrying only the top-level
// bareMetal zfs.size.
func bareMetalConfig(zfsSize int) *config.HetznerConfig {
	return &config.HetznerConfig{
		BareMetal: &config.HetznerBareMetalConfig{ZFS: config.ZFSConfig{Size: zfsSize}},
	}
}

// TestPersistApprovedZFSSizes covers the post-approval write-back into
// general.yaml. The yaml.Node tree manipulation is the load-bearing
// piece here — a bug in upsertYAMLIntField could corrupt the
// operator's config file, so each branch (insert / overwrite /
// preserve-comments) gets its own subtest.
func TestPersistApprovedZFSSizes(t *testing.T) {
	tests := []struct {
		name          string
		generalYAML   string
		size          int
		wantContains  []string
		wantUnchanged []string // substrings that must survive the rewrite
	}{
		{
			name: "inserts zfs.size when bareMetal exists but lacks zfs",
			generalYAML: `cloud:
  hetzner:
    bareMetal:
      wipeDisks: false
      installImage:
        imagePath: /foo
`,
			size:         220,
			wantContains: []string{"zfs:", "size: 220"},
			wantUnchanged: []string{
				"wipeDisks: false",
				"imagePath: /foo",
			},
		},
		{
			name: "overwrites existing zfs.size in place",
			generalYAML: `cloud:
  hetzner:
    bareMetal:
      wipeDisks: false
      zfs:
        size: 200
`,
			size:         440,
			wantContains: []string{"size: 440"},
			wantUnchanged: []string{
				"wipeDisks: false",
			},
		},
		{
			name: "preserves '# Robot main IP' comments and other host metadata",
			generalYAML: `cloud:
  hetzner:
    bareMetal:
      wipeDisks: false
    controlPlane:
      bareMetal:
        bareMetalHosts:
          # Robot main IP: 5.5.5.1
          - serverID: "1455726"
            privateIP: 10.0.1.1
`,
			size:         220,
			wantContains: []string{"size: 220"},
			wantUnchanged: []string{
				"# Robot main IP: 5.5.5.1",
				`serverID: "1455726"`,
				"privateIP: 10.0.1.1",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := writeGeneralYAML(t, tc.generalYAML)

			require.NoError(t, persistApprovedZFSSizes(t.Context(), bareMetalConfig(tc.size)))

			out, err := os.ReadFile(path)
			require.NoError(t, err)
			rewritten := string(out)

			for _, want := range tc.wantContains {
				assert.Contains(t, rewritten, want)
			}
			for _, want := range tc.wantUnchanged {
				assert.Contains(t, rewritten, want, "rewrite must preserve %q", want)
			}

			// Sanity: the rewrite must still be valid YAML and the
			// value must round-trip through yaml.Unmarshal at the
			// expected struct path.
			parsed := &config.GeneralConfig{}
			//nolint:musttag
			require.NoError(t, yaml.Unmarshal(out, parsed),
				"rewritten general.yaml must parse cleanly")
			require.NotNil(t, parsed.Cloud.Hetzner, "cloud.hetzner must survive the rewrite")
			require.NotNil(t, parsed.Cloud.Hetzner.BareMetal, "bareMetal must survive the rewrite")
			assert.Equal(t, tc.size, parsed.Cloud.Hetzner.BareMetal.ZFS.Size,
				"zfs.size must round-trip through unmarshal")
		})
	}
}

// TestPersistApprovedZFSSizesKeepsEachPosition pins that every position
// gets its own size: a control-plane / node-group zfs.size set in
// general.yaml survives approval instead of being overwritten by the
// top-level one, and an unset entry gets the size it inherited.
func TestPersistApprovedZFSSizesKeepsEachPosition(t *testing.T) {
	path := writeGeneralYAML(t, `cloud:
  hetzner:
    bareMetal:
      wipeDisks: false
    controlPlane:
      bareMetal:
        bareMetalHosts:
          - serverID: "1455726"
            privateIP: 10.0.1.1
        zfs:
          size: 300
    nodeGroups:
      hcloud: []
      bareMetal:
        - name: workers-a
          bareMetalHosts:
            - serverID: "1414813"
              privateIP: 10.0.1.4
          zfs:
            size: 150
        - name: workers-b
          bareMetalHosts:
            - serverID: "1454837"
              privateIP: 10.0.1.5
`)

	// As parsed: workers-b inherited the top-level size.
	hetznerConfig := bareMetalConfig(220)
	hetznerConfig.ControlPlane.BareMetal = &config.HetznerBareMetalControlPlane{
		ZFS: config.ZFSConfig{Size: 300},
	}
	hetznerConfig.NodeGroups.BareMetal = []*config.HetznerBareMetalNodeGroup{
		{ZFS: config.ZFSConfig{Size: 150}},
		{ZFS: config.ZFSConfig{Size: 220}},
	}

	require.NoError(t, persistApprovedZFSSizes(t.Context(), hetznerConfig))

	out, err := os.ReadFile(path)
	require.NoError(t, err)

	parsed := &config.GeneralConfig{}
	//nolint:musttag
	require.NoError(t, yaml.Unmarshal(out, parsed))
	require.NotNil(t, parsed.Cloud.Hetzner)
	require.NotNil(t, parsed.Cloud.Hetzner.BareMetal)
	require.NotNil(t, parsed.Cloud.Hetzner.ControlPlane.BareMetal,
		"controlPlane.bareMetal must survive the rewrite")
	require.Len(t, parsed.Cloud.Hetzner.NodeGroups.BareMetal, 2,
		"both node groups must survive the rewrite")

	assert.Equal(t, 220, parsed.Cloud.Hetzner.BareMetal.ZFS.Size,
		"top-level zfs.size must be set")
	assert.Equal(t, 300, parsed.Cloud.Hetzner.ControlPlane.BareMetal.ZFS.Size,
		"control-plane must keep its own zfs.size")
	assert.Equal(t, 150, parsed.Cloud.Hetzner.NodeGroups.BareMetal[0].ZFS.Size,
		"workers-a must keep its own zfs.size")
	assert.Equal(t, 220, parsed.Cloud.Hetzner.NodeGroups.BareMetal[1].ZFS.Size,
		"workers-b must get the size it inherited")
}

// TestPersistApprovedZFSSizesHCloudOnlyConfig pins the graceful-degrade
// path: in an hcloud-only config (no controlPlane.bareMetal, no
// nodeGroups.bareMetal sequence), the helper must still write the
// top-level field without erroring on the absent positions.
func TestPersistApprovedZFSSizesHCloudOnlyConfig(t *testing.T) {
	path := writeGeneralYAML(t, `cloud:
  hetzner:
    bareMetal:
      wipeDisks: false
    controlPlane:
      hcloud:
        machineType: cax21
    nodeGroups:
      hcloud:
        - name: workers
`)

	require.NoError(t, persistApprovedZFSSizes(t.Context(), bareMetalConfig(220)))

	out, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(out), "zfs:")
	assert.Contains(t, string(out), "size: 220")
	assert.Contains(t, string(out), "machineType: cax21", "hcloud CP fields must survive")
}

// TestPersistApprovedZFSSizesMissingBareMetal pins the error path: if
// general.yaml has no cloud.hetzner.bareMetal block at all (e.g. an
// HCloud-only config), persistApprovedZFSSizes returns an error
// instead of silently injecting one. The caller wraps this into the
// outer GenerateStoragePlans error so the operator sees what's wrong.
func TestPersistApprovedZFSSizesMissingBareMetal(t *testing.T) {
	writeGeneralYAML(t, `cloud:
  hetzner:
    controlPlane:
      regions: [hel1]
`)

	err := persistApprovedZFSSizes(t.Context(), bareMetalConfig(220))
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "bareMetal not found"),
		"error should name the missing path; got %q", err.Error())
}

// TestFindYAMLChild covers the navigator helper directly. Used as the
// safety net for any future rewrite that needs to walk a yaml.Node
// tree by key path.
func TestFindYAMLChild(t *testing.T) {
	doc := `
a:
  b:
    c: 42
  empty:
`
	var root yaml.Node
	require.NoError(t, yaml.Unmarshal([]byte(doc), &root))
	docRoot := root.Content[0]

	t.Run("walks present path to scalar", func(t *testing.T) {
		got := findYAMLChild(docRoot, "a", "b", "c")
		require.NotNil(t, got)
		assert.Equal(t, "42", got.Value)
	})
	t.Run("returns nil when key is absent", func(t *testing.T) {
		assert.Nil(t, findYAMLChild(docRoot, "a", "missing"))
	})
	t.Run("returns nil when a hop is the wrong kind", func(t *testing.T) {
		// `a.b.c` is a scalar; walking past it must fail cleanly.
		assert.Nil(t, findYAMLChild(docRoot, "a", "b", "c", "deeper"))
	})
}

// TestCollectAndSortWWNs pins the byte-stable-output contract: the
// helper must return WWNs in lexicographic order regardless of the
// input slice's enumeration. Without that ordering, kubeaid-cli's
// rendered values-capi-cluster.yaml churned on every re-run as
// lsblk's PCIe enumeration order flipped between boots.
func TestCollectAndSortWWNs(t *testing.T) {
	tests := []struct {
		name string
		in   []*storageplan.Disk
		want []string
	}{
		{
			name: "empty input yields empty (not nil — keep slice semantics)",
			in:   nil,
			want: []string{},
		},
		{
			name: "preserves single-element input",
			in:   []*storageplan.Disk{{WWN: "eui.002538b121b71e1e"}},
			want: []string{"eui.002538b121b71e1e"},
		},
		{
			name: "sorts two NVMe WWNs out of order",
			in: []*storageplan.Disk{
				{WWN: "eui.002538b341beb77c"}, // input arrives nvme1 first
				{WWN: "eui.002538b121b71e1e"},
			},
			want: []string{
				"eui.002538b121b71e1e",
				"eui.002538b341beb77c",
			},
		},
		{
			name: "sorts SATA-style 0x-prefixed WWNs",
			in: []*storageplan.Disk{
				{WWN: "0x5000cca25ede270a"},
				{WWN: "0x5000cca25eccbe9f"},
			},
			want: []string{
				"0x5000cca25eccbe9f",
				"0x5000cca25ede270a",
			},
		},
		{
			name: "stable when input is already sorted",
			in: []*storageplan.Disk{
				{WWN: "0x5000cca25eccbe9f"},
				{WWN: "0x5000cca25ede270a"},
			},
			want: []string{
				"0x5000cca25eccbe9f",
				"0x5000cca25ede270a",
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := collectAndSortWWNs(tc.in)
			assert.Equal(t, tc.want, got)
		})
	}
}

// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package k3d

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	k3dConfigTypes "github.com/k3d-io/k3d/v5/pkg/config/v1alpha5"
	k3dTypes "github.com/k3d-io/k3d/v5/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"

	"github.com/Obmondo/kubeaid-cli/pkg/config"
	"github.com/Obmondo/kubeaid-cli/pkg/constants"
	"github.com/Obmondo/kubeaid-cli/pkg/globals"
)

func newFakeReleasesServer(t *testing.T, tagName string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rel := GitHubRelease{TagName: tagName}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rel)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func overrideK3sReleasesURL(t *testing.T, url string) {
	t.Helper()
	original := k3sReleasesURL
	k3sReleasesURL = url
	t.Cleanup(func() { k3sReleasesURL = original })
}

// newFakeK3sTagsServer serves tags like Docker Hub, two per page.
func newFakeK3sTagsServer(t *testing.T, tags []string) string {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		start := min(page*2, len(tags))
		end := min(start+2, len(tags))
		next := ""
		if end < len(tags) {
			next = fmt.Sprintf("%s?page=%d", srv.URL, page+1)
		}
		results := []map[string]string{}
		for _, tag := range tags[start:end] {
			results = append(results, map[string]string{"name": tag})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"next": next, "results": results})
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func overrideK3sImageTagsURL(t *testing.T, url string) {
	t.Helper()
	original := k3sImageTagsURL
	k3sImageTagsURL = url
	t.Cleanup(func() { k3sImageTagsURL = original })
}

func readFileContent(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err, "reading generated config file")
	return string(data)
}

type fakeK3DRuntime struct {
	clusters         []*k3dTypes.Cluster
	clusterListErr   error
	clusterCreateErr error
	clusterDeleteErr error

	createCalled     bool
	deleteCalled     bool
	createConfigPath string
	deletedName      string

	writeKubeconfigCalled bool
	writeKubeconfigPath   string
	writeKubeconfigErr    error
}

func (f *fakeK3DRuntime) ClusterList(_ context.Context) ([]*k3dTypes.Cluster, error) {
	return f.clusters, f.clusterListErr
}

func (f *fakeK3DRuntime) ClusterCreate(configPath string) error {
	f.createCalled = true
	f.createConfigPath = configPath
	return f.clusterCreateErr
}

func (f *fakeK3DRuntime) ClusterDelete(_ context.Context, name string) error {
	f.deleteCalled = true
	f.deletedName = name
	return f.clusterDeleteErr
}

func (f *fakeK3DRuntime) WriteKubeconfig(_ context.Context, clusterName string, outputPath string) error {
	f.writeKubeconfigCalled = true
	f.writeKubeconfigPath = outputPath
	if f.writeKubeconfigErr != nil {
		return f.writeKubeconfigErr
	}
	// Write a minimal valid kubeconfig so downstream code can load it.
	content := fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- cluster:
    server: https://0.0.0.0:12345
  name: k3d-%s
contexts:
- context:
    cluster: k3d-%s
    user: admin
  name: k3d-%s
current-context: k3d-%s
users:
- name: admin
  user:
    token: fake-token
`, clusterName, clusterName, clusterName, clusterName)
	return os.WriteFile(outputPath, []byte(content), 0o600)
}

func TestCreateK3DClusterWithParams(t *testing.T) {
	// Mutates globals — sequential only.

	tests := []struct {
		name               string
		cloudProvider      string
		k8sVersion         string
		k3sTags            []string
		clusters           []*k3dTypes.Cluster
		clusterListErr     error
		clusterCreateErr   error
		writeKubeconfigErr error
		configPathOverride string
		wantCreateCalled   bool
		wantErr            bool
		wantInConfig       []string
	}{
		{
			name:             "cluster list empty — creates cluster and renders config",
			clusters:         nil,
			wantCreateCalled: true,
			wantInConfig: []string{
				"name: test-cluster",
				"network: k3d-test-cluster",
				"rancher/k3s:v1.30.0-k3s1",
			},
		},
		{
			name: "cluster already exists — skips creation",
			clusters: []*k3dTypes.Cluster{
				{Name: "test-cluster"},
			},
			wantCreateCalled: false,
		},
		{
			name: "cluster exists among multiple — skips creation",
			clusters: []*k3dTypes.Cluster{
				{Name: "other-1"},
				{Name: "test-cluster"},
				{Name: "other-2"},
			},
			wantCreateCalled: false,
		},
		{
			name: "no matching cluster name — creates cluster",
			clusters: []*k3dTypes.Cluster{
				{Name: "other-cluster"},
			},
			wantCreateCalled: true,
		},
		{
			name:           "returns error when ClusterList fails",
			clusterListErr: fmt.Errorf("docker daemon not running"),
			wantErr:        true,
		},
		{
			name:             "returns error when ClusterCreate fails",
			clusters:         nil,
			clusterCreateErr: fmt.Errorf("port already in use"),
			wantCreateCalled: true,
			wantErr:          true,
		},
		{
			name:               "returns error when WriteKubeconfig fails",
			clusters:           nil,
			writeKubeconfigErr: fmt.Errorf("disk full"),
			wantCreateCalled:   true,
			wantErr:            true,
		},
		{
			name:             "renders the pinned management cluster K3s image for cloud providers",
			cloudProvider:    constants.CloudProviderAWS,
			wantCreateCalled: true,
			wantInConfig:     []string{"rancher/k3s:" + constants.ManagementClusterK3sVersion},
		},
		{
			name:       "returns error when getK3sVersion fails",
			k8sVersion: "v1.38.0",
			k3sTags:    []string{"v1.38.0-rc1-k3s1"},
			wantErr:    true,
		},
		{
			name:               "returns error when config path is invalid",
			configPathOverride: "/nonexistent/deeply/nested/dir/k3d.yaml",
			wantErr:            true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			origProvider := globals.CloudProviderName
			origConfig := *config.ParsedGeneralConfig
			t.Cleanup(func() {
				globals.CloudProviderName = origProvider
				*config.ParsedGeneralConfig = origConfig
			})

			k8sVersion, k3sTags := "v1.30.0", []string{"v1.30.0-k3s1"}
			if tc.k8sVersion != "" {
				k8sVersion, k3sTags = tc.k8sVersion, tc.k3sTags
			}
			globals.CloudProviderName = constants.CloudProviderLocal
			config.ParsedGeneralConfig.Cluster.K8sVersion = k8sVersion
			overrideK3sImageTagsURL(t, newFakeK3sTagsServer(t, k3sTags))
			// Unreachable: cloud providers must not look up a K3s version.
			overrideK3sReleasesURL(t, "http://127.0.0.1:0")
			if tc.cloudProvider != "" {
				globals.CloudProviderName = tc.cloudProvider
			}

			tmpDir := t.TempDir()
			configPath := filepath.Join(tmpDir, "k3d-config.yaml")
			if tc.configPathOverride != "" {
				configPath = tc.configPathOverride
			}
			hostKubeconfig := filepath.Join(tmpDir, "host", "kubeconfig")
			containerKubeconfig := filepath.Join(tmpDir, "container", "kubeconfig")

			rt := &fakeK3DRuntime{
				clusters:           tc.clusters,
				clusterListErr:     tc.clusterListErr,
				clusterCreateErr:   tc.clusterCreateErr,
				writeKubeconfigErr: tc.writeKubeconfigErr,
			}

			// Override fixControlPlaneNodeLabelsFn to avoid needing a real cluster.
			origFixFn := fixControlPlaneNodeLabelsFn
			fixControlPlaneNodeLabelsFn = func(_ context.Context, _ string) error { return nil }
			t.Cleanup(func() { fixControlPlaneNodeLabelsFn = origFixFn })

			params := &createK3DClusterParams{
				Runtime:                 rt,
				ConfigPath:              configPath,
				HostKubeconfigPath:      hostKubeconfig,
				ContainerKubeconfigPath: containerKubeconfig,
			}

			err := createK3DClusterWithParams(context.Background(), "test-cluster", params)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)

			assert.Equal(t, tc.wantCreateCalled, rt.createCalled)
			require.True(t, rt.writeKubeconfigCalled)
			assert.Equal(t, hostKubeconfig, rt.writeKubeconfigPath)

			if len(tc.wantInConfig) > 0 {
				content := readFileContent(t, configPath)
				for _, want := range tc.wantInConfig {
					assert.Contains(t, content, want)
				}
			}
		})
	}
}

func TestCreateK3DCluster(t *testing.T) {
	// Mutates package globals and shared config — sequential only.
	origRuntime := DockerRuntime
	origFixFn := fixControlPlaneNodeLabelsFn
	origProvider := globals.CloudProviderName
	origConfig := *config.ParsedGeneralConfig
	origK3DConfigPath := constants.OutputPathManagementClusterK3DConfig
	origHostKubeconfigPath := constants.OutputPathManagementClusterHostKubeconfig
	origContainerKubeconfigPath := constants.OutputPathManagementClusterContainerKubeconfig
	t.Cleanup(func() {
		DockerRuntime = origRuntime
		fixControlPlaneNodeLabelsFn = origFixFn
		globals.CloudProviderName = origProvider
		*config.ParsedGeneralConfig = origConfig
		constants.OutputPathManagementClusterK3DConfig = origK3DConfigPath
		constants.OutputPathManagementClusterHostKubeconfig = origHostKubeconfigPath
		constants.OutputPathManagementClusterContainerKubeconfig = origContainerKubeconfigPath
	})

	tmpDir := t.TempDir()
	constants.OutputPathManagementClusterK3DConfig = filepath.Join(tmpDir, "k3d.config.yaml")
	constants.OutputPathManagementClusterHostKubeconfig = filepath.Join(tmpDir, "kubeconfigs", "host.yaml")
	constants.OutputPathManagementClusterContainerKubeconfig = filepath.Join(tmpDir, "kubeconfigs", "container.yaml")

	rt := &fakeK3DRuntime{}
	DockerRuntime = rt
	fixControlPlaneNodeLabelsFn = func(_ context.Context, _ string) error { return nil }
	globals.CloudProviderName = constants.CloudProviderLocal
	config.ParsedGeneralConfig.Cluster.K8sVersion = "v1.30.0"
	overrideK3sImageTagsURL(t, newFakeK3sTagsServer(t, []string{"v1.30.0-k3s1"}))

	err := CreateK3DCluster(context.Background(), "test-cluster")
	require.NoError(t, err)

	require.True(t, rt.createCalled)
	assert.Equal(t, constants.OutputPathManagementClusterK3DConfig, rt.createConfigPath)
	assert.Equal(t, constants.OutputPathManagementClusterHostKubeconfig, rt.writeKubeconfigPath)
	assert.Contains(t, readFileContent(t, constants.OutputPathManagementClusterK3DConfig), "name: test-cluster")
	assert.Contains(
		t,
		readFileContent(t, constants.OutputPathManagementClusterContainerKubeconfig),
		"server: https://k3d-test-cluster-server-0:6443",
	)
}

func TestDeleteK3DClusterWithRuntime(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name             string
		clusterDeleteErr error
		wantErr          bool
	}{
		{
			name: "deletes the named cluster",
		},
		{
			name:             "returns error when ClusterDelete fails",
			clusterDeleteErr: fmt.Errorf("cannot connect to the Docker daemon"),
			wantErr:          true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rt := &fakeK3DRuntime{clusterDeleteErr: tc.clusterDeleteErr}
			err := deleteK3DClusterWithRuntime(context.Background(), "mgmt-acme", rt)
			require.True(t, rt.deleteCalled, "ClusterDelete should have been called")
			assert.Equal(t, "mgmt-acme", rt.deletedName)

			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestDeleteK3DCluster(t *testing.T) {
	// Mutates package globals — sequential only.
	origRuntime := DockerRuntime
	t.Cleanup(func() { DockerRuntime = origRuntime })

	rt := &fakeK3DRuntime{}
	DockerRuntime = rt

	err := DeleteK3DCluster(context.Background(), "mgmt-acme")
	require.NoError(t, err)

	require.True(t, rt.deleteCalled)
	assert.Equal(t, "mgmt-acme", rt.deletedName)
}

func TestK3DClusterExists(t *testing.T) {
	// Mutates package globals — sequential only.
	origRuntime := DockerRuntime
	t.Cleanup(func() { DockerRuntime = origRuntime })

	DockerRuntime = &fakeK3DRuntime{clusters: []*k3dTypes.Cluster{{Name: "mgmt-acme"}}}

	exists, err := K3DClusterExists(context.Background(), "mgmt-acme")
	require.NoError(t, err)
	assert.True(t, exists)

	exists, err = K3DClusterExists(context.Background(), "mgmt-other")
	require.NoError(t, err)
	assert.False(t, exists)
}

func TestGenerateK3DClusterConfigFileRegistry(t *testing.T) {
	// Mutates globals and config — sequential only.
	origProvider := globals.CloudProviderName
	origK8sVersion := config.ParsedGeneralConfig.Cluster.K8sVersion
	t.Cleanup(func() {
		globals.CloudProviderName = origProvider
		config.ParsedGeneralConfig.Cluster.K8sVersion = origK8sVersion
	})
	globals.CloudProviderName = constants.CloudProviderLocal
	config.ParsedGeneralConfig.Cluster.K8sVersion = "v1.36.6"
	overrideK3sImageTagsURL(t, newFakeK3sTagsServer(t, []string{"v1.36.6-k3s1"}))

	configPath := filepath.Join(t.TempDir(), "k3d.config.yaml")
	k3sVersion, err := generateK3DClusterConfigFile(context.Background(), "test", configPath)
	require.NoError(t, err)
	assert.Equal(t, "v1.36.6-k3s1", k3sVersion)

	contents, err := os.ReadFile(configPath)
	require.NoError(t, err)

	var k3dConfig k3dConfigTypes.SimpleConfig
	require.NoError(t, yaml.Unmarshal(contents, &k3dConfig))

	registry := k3dConfig.Registries.Create
	require.NotNil(t, registry)
	assert.Equal(t, "127.0.0.1", registry.Host, "the registry shouldn't be open to the network")
	assert.NotContains(t, registry.Image, ":v0.8", "v0.8 can serve incomplete image layers")
}

func TestGetK3sVersion(t *testing.T) {
	// Mutates globals, config, and the K3s lookup URLs — sequential only.

	tests := []struct {
		name          string
		cloudProvider string
		k8sVer        string
		k3sTags       []string
		setupServer   func(t *testing.T) string
		want          string
		wantErr       bool
	}{
		{
			name:          "local provider uses the image for the config K8sVersion",
			cloudProvider: constants.CloudProviderLocal,
			k8sVer:        "v1.29.4",
			k3sTags:       []string{"v1.29.3-k3s1", "v1.29.4-k3s1", "v1.29.4-k3s1-amd64"},
			want:          "v1.29.4-k3s1",
		},
		{
			name:          "local provider picks the newest K3s build of a patch",
			cloudProvider: constants.CloudProviderLocal,
			k8sVer:        "v1.34.3",
			k3sTags: []string{
				"v1.34.3-k3s1", "v1.34.3-k3s3", "v1.34.3-rc1-k3s4", "v1.34.4-k3s1", "v1.34.30-k3s1",
			},
			want: "v1.34.3-k3s3",
		},
		{
			name:          "local provider falls back to an older patch before K3s publishes it",
			cloudProvider: constants.CloudProviderLocal,
			k8sVer:        "v1.36.8",
			k3sTags:       []string{"v1.36.6-k3s1", "v1.36.7-k3s1", "v1.36.8-rc1-k3s1", "v1.37.0-k3s1"},
			want:          "v1.36.7-k3s1",
		},
		{
			name:          "local provider fails when the minor version has no image",
			cloudProvider: constants.CloudProviderLocal,
			k8sVer:        "v1.38.0",
			k3sTags:       []string{"v1.38.0-rc1-k3s1"},
			wantErr:       true,
		},
		{
			name:          "local provider keeps an unusual K8s version as it is",
			cloudProvider: constants.CloudProviderLocal,
			k8sVer:        "v1.36",
			want:          "v1.36-k3s1",
		},
		{
			name:          "local provider guesses -k3s1 when Docker Hub is down",
			cloudProvider: constants.CloudProviderLocal,
			k8sVer:        "v1.30.0",
			setupServer: func(t *testing.T) string {
				t.Helper()
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusTooManyRequests)
				}))
				t.Cleanup(srv.Close)
				return srv.URL
			},
			want: "v1.30.0-k3s1",
		},
		{
			name:          "AWS provider uses the pinned management cluster K3s version",
			cloudProvider: constants.CloudProviderAWS,
			want:          constants.ManagementClusterK3sVersion,
		},
		{
			name:          "Hetzner provider uses the pinned management cluster K3s version",
			cloudProvider: constants.CloudProviderHetzner,
			want:          constants.ManagementClusterK3sVersion,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			origProvider := globals.CloudProviderName
			origK8sVer := config.ParsedGeneralConfig.Cluster.K8sVersion
			t.Cleanup(func() {
				globals.CloudProviderName = origProvider
				config.ParsedGeneralConfig.Cluster.K8sVersion = origK8sVer
			})

			globals.CloudProviderName = tc.cloudProvider
			config.ParsedGeneralConfig.Cluster.K8sVersion = tc.k8sVer

			// Unreachable unless a case serves them: cloud providers must not look up a K3s version.
			overrideK3sReleasesURL(t, "http://127.0.0.1:0")
			tagsURL := "http://127.0.0.1:0"
			if tc.cloudProvider == constants.CloudProviderLocal {
				tagsURL = newFakeK3sTagsServer(t, tc.k3sTags)
			}
			if tc.setupServer != nil {
				tagsURL = tc.setupServer(t)
			}
			overrideK3sImageTagsURL(t, tagsURL)

			got, err := getK3sVersion(t.Context())
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestGetMaxK3sSupportedK8sVersion(t *testing.T) {
	tests := []struct {
		name        string
		setupServer func(t *testing.T) string
		wantK8sVer  string
		wantErr     bool
	}{
		{
			name: "extracts version before dash from standard tag",
			setupServer: func(t *testing.T) string {
				t.Helper()
				return newFakeReleasesServer(t, "v1.29.4+k3s1").URL
			},
			wantK8sVer: "v1.29.4",
		},
		{
			name: "works with double-digit patch version",
			setupServer: func(t *testing.T) string {
				t.Helper()
				return newFakeReleasesServer(t, "v1.28.12+k3s1").URL
			},
			wantK8sVer: "v1.28.12",
		},
		{
			name: "works when already hyphenated (no plus in source)",
			setupServer: func(t *testing.T) string {
				t.Helper()
				return newFakeReleasesServer(t, "v1.30.0-k3s2").URL
			},
			wantK8sVer: "v1.30.0",
		},
		{
			name: "replaces every plus sign before extracting the version",
			setupServer: func(t *testing.T) string {
				t.Helper()
				return newFakeReleasesServer(t, "v1.29.4+k3s1+extra").URL
			},
			wantK8sVer: "v1.29.4",
		},
		{
			name: "returns error when the release has no tag",
			setupServer: func(t *testing.T) string {
				t.Helper()
				return newFakeReleasesServer(t, "").URL
			},
			wantErr: true,
		},
		{
			name: "returns error when server returns bad JSON",
			setupServer: func(t *testing.T) string {
				t.Helper()
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte("not valid json"))
				}))
				t.Cleanup(srv.Close)
				return srv.URL
			},
			wantErr: true,
		},
		{
			name: "returns error when server is unreachable",
			setupServer: func(t *testing.T) string {
				t.Helper()
				return "http://127.0.0.1:0"
			},
			wantErr: true,
		},
		{
			name: "returns error when version has no dash separator",
			setupServer: func(t *testing.T) string {
				t.Helper()
				return newFakeReleasesServer(t, "v1.29.4").URL
			},
			wantErr: true,
		},
		{
			name: "returns error when getLatestK3sVersion fails",
			setupServer: func(t *testing.T) string {
				t.Helper()
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusInternalServerError)
				}))
				t.Cleanup(srv.Close)
				return srv.URL
			},
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			overrideK3sReleasesURL(t, tc.setupServer(t))

			got, err := GetMaxK3sSupportedK8sVersion(context.Background())
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantK8sVer, got)
		})
	}
}

func TestConfiguredClusterName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		content string
		want    string
		wantErr string
	}{
		{
			name: "the name under metadata, not the registry's",
			content: "apiVersion: k3d.io/v1alpha5\nkind: Simple\nmetadata:\n  name: mgmt-acme\n" +
				"network: k3d-mgmt-acme\nregistries:\n  create:\n    name: registry-acme\n",
			want: "mgmt-acme",
		},
		{
			name:    "no metadata.name",
			content: "apiVersion: k3d.io/v1alpha5\nkind: Simple\n",
			wantErr: "has no metadata.name",
		},
		{
			name:    "not YAML",
			content: "metadata: [\n",
			wantErr: "parsing k3d config",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(t.TempDir(), "k3d.config.yaml")
			require.NoError(t, os.WriteFile(path, []byte(tc.content), 0o600))

			got, err := ConfiguredClusterName(path)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}

	t.Run("no config file", func(t *testing.T) {
		t.Parallel()

		got, err := ConfiguredClusterName(filepath.Join(t.TempDir(), "k3d.config.yaml"))
		require.NoError(t, err)
		assert.Empty(t, got)
	})
}

func TestOlderK3sPatchNote(t *testing.T) {
	origProvider := globals.CloudProviderName
	origConfig := *config.ParsedGeneralConfig
	t.Cleanup(func() {
		globals.CloudProviderName = origProvider
		*config.ParsedGeneralConfig = origConfig
	})
	config.ParsedGeneralConfig.Cluster.K8sVersion = "v1.36.8"

	globals.CloudProviderName = constants.CloudProviderLocal
	assert.Equal(t, "K3s has no image for v1.36.8 yet, so using v1.36.7-k3s1", olderK3sPatchNote("v1.36.7-k3s1"))
	assert.Empty(t, olderK3sPatchNote("v1.36.8-k3s2"), "same patch, newer K3s build")
	assert.Empty(t, olderK3sPatchNote("v1.36.8"), "not a K3s tag, like the Docker Hub fallback")

	globals.CloudProviderName = constants.CloudProviderAWS
	assert.Empty(t, olderK3sPatchNote(constants.ManagementClusterK3sVersion))
}

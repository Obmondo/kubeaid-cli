// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package k0s

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdAPI "k8s.io/client-go/tools/clientcmd/api"

	"github.com/Obmondo/clusteraid/pkg/config"
	"github.com/Obmondo/clusteraid/pkg/constants"
)

// Points general.yaml and the output paths at a Local k0s cluster in a temporary directory.
func useTestCluster(t *testing.T, k8sVersion, lanAddress string) {
	t.Helper()
	origConfig := config.ParsedGeneralConfig
	origK0sctl := constants.OutputPathLocalK0sctlConfig
	origHost, origLAN := constants.OutputPathManagementClusterHostKubeconfig, constants.OutputPathManagementClusterLANKubeconfig
	t.Cleanup(func() {
		config.ParsedGeneralConfig = origConfig
		constants.OutputPathLocalK0sctlConfig = origK0sctl
		constants.OutputPathManagementClusterHostKubeconfig, constants.OutputPathManagementClusterLANKubeconfig = origHost, origLAN
	})

	origNetworks := hostNetworksFn
	t.Cleanup(func() { hostNetworksFn = origNetworks })
	hostNetworksFn = func() ([]*net.IPNet, error) { return []*net.IPNet{mustCIDR(t, "192.168.1.20/24")}, nil }

	config.ParsedGeneralConfig = &config.GeneralConfig{}
	config.ParsedGeneralConfig.Cluster.Name = "home"
	config.ParsedGeneralConfig.Cluster.K8sVersion = k8sVersion
	config.ParsedGeneralConfig.Cloud.Local = &config.LocalConfig{
		Distribution: constants.LocalDistributionK0s, LANAddress: lanAddress,
	}

	dir := t.TempDir()
	constants.OutputPathLocalK0sctlConfig = filepath.Join(dir, "k0sctl.yaml")
	constants.OutputPathManagementClusterHostKubeconfig = filepath.Join(dir, "kubeconfigs", "host.yaml")
	constants.OutputPathManagementClusterLANKubeconfig = filepath.Join(dir, "kubeconfigs", "lan.yaml")
}

// The config installs k0s here, without SSH, as one node that runs workloads, and k0sctl accepts it.
func TestWriteConfig(t *testing.T) {
	useTestCluster(t, "v1.36.2", "192.168.1.20")

	cluster, err := WriteConfig(context.Background(), "v1.36.8+k0s.0", false)
	require.NoError(t, err)

	assert.Equal(t, "home", cluster.Metadata.Name)
	require.Len(t, cluster.Spec.Hosts, 1)
	host := cluster.Spec.Hosts[0]
	assert.True(t, bool(host.Localhost))
	assert.Nil(t, host.SSH)
	assert.Equal(t, "controller+worker", host.Role, "not single: it can take more hosts later")
	assert.True(t, host.NoTaints, "workloads run on it")
	assert.True(t, host.UploadBinary, "downloaded by k0sctl, with timeouts and a cache")
	assert.Equal(t, "v1.36.8+k0s.0", cluster.Spec.K0s.Version.String())
	assert.Equal(t, []any{"192.168.1.20"}, cluster.Spec.K0s.Config.Dig("spec", "api", "sans"))

	read, err := ReadConfig()
	require.NoError(t, err)
	assert.Equal(t, "v1.36.8+k0s.0", read.Spec.K0s.Version.String())
}

func mustCIDR(t *testing.T, cidr string) *net.IPNet {
	t.Helper()
	ip, network, err := net.ParseCIDR(cidr)
	require.NoError(t, err)
	network.IP = ip
	return network
}

// A machine inside k0s's default service CIDR, like a multipass VM on 10.97.0.0/24, gets another
// one, else k0s never approves its kubelet's serving certificate.
func TestWriteConfigMovesOverlappingCIDRs(t *testing.T) {
	useTestCluster(t, "v1.36.2", "")
	hostNetworksFn = func() ([]*net.IPNet, error) {
		return []*net.IPNet{mustCIDR(t, "10.97.0.137/24"), mustCIDR(t, "172.17.0.1/16")}, nil
	}

	cluster, err := WriteConfig(context.Background(), "v1.36.8+k0s.0", false)
	require.NoError(t, err)
	assert.Equal(t, "172.31.0.0/16", cluster.Spec.K0s.Config.Dig("spec", "network", "serviceCIDR"))
	assert.Nil(t, cluster.Spec.K0s.Config.Dig("spec", "network", "podCIDR"), "the default pod CIDR is free")

	// Installed, k0s's own pod network is on this machine: a rerun keeps the CIDRs.
	hostNetworksFn = func() ([]*net.IPNet, error) {
		return []*net.IPNet{mustCIDR(t, "10.97.0.137/24"), mustCIDR(t, "10.244.0.1/24")}, nil
	}
	cluster, err = WriteConfig(context.Background(), "v1.36.8+k0s.0", true)
	require.NoError(t, err)
	assert.Equal(t, "172.31.0.0/16", cluster.Spec.K0s.Config.Dig("spec", "network", "serviceCIDR"))
	assert.Nil(t, cluster.Spec.K0s.Config.Dig("spec", "network", "podCIDR"), "kept the default")

	// Not installed, the k0sctl config is left from a cluster that's gone: the CIDRs are picked
	// again, for the networks this machine is on now.
	hostNetworksFn = func() ([]*net.IPNet, error) { return []*net.IPNet{mustCIDR(t, "172.31.4.2/24")}, nil }
	cluster, err = WriteConfig(context.Background(), "v1.36.8+k0s.0", false)
	require.NoError(t, err)
	assert.Nil(t, cluster.Spec.K0s.Config.Dig("spec", "network", "serviceCIDR"), "the default is free again")

	// A wide network overlaps a candidate from outside it.
	_, err = freeCIDR(serviceCIDRs, []*net.IPNet{mustCIDR(t, "10.0.0.1/8"), mustCIDR(t, "172.16.0.1/12"), mustCIDR(t, "192.168.0.1/16")})
	require.ErrorContains(t, err, "overlap all of")
}

func TestWriteConfigWithoutLANAddress(t *testing.T) {
	useTestCluster(t, "v1.36.2", "")

	cluster, err := WriteConfig(context.Background(), "v1.36.8+k0s.0", false)
	require.NoError(t, err)
	assert.Empty(t, cluster.Spec.K0s.Config, "k0sctl generates the default k0s config")
}

func TestReadConfigWithoutOne(t *testing.T) {
	useTestCluster(t, "v1.36.2", "")

	cluster, err := ReadConfig()
	require.NoError(t, err)
	assert.Nil(t, cluster)
}

// This machine uses 127.0.0.1, others the LAN address, and a LAN address that's gone takes its
// kubeconfig with it.
func TestWriteKubeconfigs(t *testing.T) {
	useTestCluster(t, "v1.36.2", "192.168.1.20")

	kubeconfig := clientcmdAPI.NewConfig()
	kubeconfig.Clusters["home"] = &clientcmdAPI.Cluster{Server: APIAddress}
	kubeconfig.CurrentContext = "home"
	content, err := clientcmd.Write(*kubeconfig)
	require.NoError(t, err)

	require.NoError(t, WriteKubeconfigs(content))
	assert.Equal(t, APIAddress, serverIn(t, constants.OutputPathManagementClusterHostKubeconfig))
	assert.Equal(t, "https://192.168.1.20:6443", serverIn(t, constants.OutputPathManagementClusterLANKubeconfig))

	config.ParsedGeneralConfig.Cloud.Local.LANAddress = ""
	require.NoError(t, WriteKubeconfigs(content))
	assert.NoFileExists(t, constants.OutputPathManagementClusterLANKubeconfig)
}

func serverIn(t *testing.T, kubeconfigPath string) string {
	t.Helper()
	kubeconfig, err := clientcmd.LoadFromFile(kubeconfigPath)
	require.NoError(t, err)
	return kubeconfig.Clusters["home"].Server
}

// k0s releases every Kubernetes patch, so cluster.k8sVersion names the release, once it's out.
func TestRelease(t *testing.T) {
	released := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1.36.8+k0s.0", "/v1.36.6+k0s.0", "/v1.36.6+k0s.1", "/v1.36.6+k0s.2":
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(released.Close)
	orig := releaseURL
	t.Cleanup(func() { releaseURL = orig })
	releaseURL = released.URL + "/"

	useTestCluster(t, "v1.36.8", "")
	version, err := Release(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "v1.36.8+k0s.0", version)

	// k0s rebuilt the patch: the newest build.
	useTestCluster(t, "v1.36.6", "")
	version, err = Release(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "v1.36.6+k0s.2", version)

	useTestCluster(t, "v1.36.9", "")
	_, err = Release(context.Background())
	require.ErrorContains(t, err, "k0s hasn't released v1.36.9+k0s.0 yet")

	assert.Equal(t, "v1.36.8", NewestReleasedPatch(context.Background(), "v1.36.10"), "not out yet: the newest before it")
	assert.Equal(t, "v1.36.6", NewestReleasedPatch(context.Background(), "v1.36.7"), "skipped: the one before")
	assert.Equal(t, "v1.37.1", NewestReleasedPatch(context.Background(), "v1.37.1"), "none in its minor: kept")

	// Offline, k0sctl's download says what's wrong.
	useTestCluster(t, "v1.36.9", "")
	releaseURL = "http://127.0.0.1:1/"
	version, err = Release(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "v1.36.9+k0s.0", version)
	assert.Equal(t, "v1.36.9", NewestReleasedPatch(context.Background(), "v1.36.9"), "offline: kept")

	// Rate limited or down, GitHub says nothing about the release: not an unreleased patch.
	busy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(busy.Close)
	releaseURL = busy.URL + "/"
	version, err = Release(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "v1.36.9+k0s.0", version)
	assert.Equal(t, "v1.36.9", NewestReleasedPatch(context.Background(), "v1.36.9"))
}

// containerd needs more inotify instances than a desktop's default leaves.
func TestInotifySettings(t *testing.T) {
	dir := t.TempDir()
	orig := procSysDir
	t.Cleanup(func() { procSysDir = orig })
	procSysDir = dir

	write := func(key, value string) {
		path := filepath.Join(dir, strings.ReplaceAll(key, ".", "/"))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
		require.NoError(t, os.WriteFile(path, []byte(value+"\n"), 0o600))
	}
	write("fs.inotify.max_user_instances", "128")
	write("fs.inotify.max_user_watches", "1048576")

	// Every key, each at the higher of its value and the minimum : a later run that finds only
	// one low doesn't drop the other from the file.
	settings, low, err := inotifySettings()
	require.NoError(t, err)
	assert.True(t, low)
	assert.Equal(t, []string{"fs.inotify.max_user_instances=8192", "fs.inotify.max_user_watches=1048576"}, settings)

	write("fs.inotify.max_user_instances", "8192")
	_, low, err = inotifySettings()
	require.NoError(t, err)
	assert.False(t, low)
}

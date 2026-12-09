// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package k3d

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

func writeServerKubeconfig(t *testing.T, path, server string) {
	t.Helper()
	kubeConfig := clientcmdapi.NewConfig()
	kubeConfig.Clusters["k3d-demo"] = &clientcmdapi.Cluster{Server: server}
	require.NoError(t, clientcmd.WriteToFile(*kubeConfig, path))
}

func serverIn(t *testing.T, path string) string {
	t.Helper()
	kubeConfig, err := clientcmd.LoadFromFile(path)
	require.NoError(t, err)
	return kubeConfig.Clusters["k3d-demo"].Server
}

func TestSplitLANKubeconfig(t *testing.T) {
	dir := t.TempDir()
	hostPath := filepath.Join(dir, "host.yaml")
	lanPath := filepath.Join(dir, "lan.yaml")

	writeServerKubeconfig(t, hostPath, "https://kubeaid.lan:35993")
	require.NoError(t, splitLANKubeconfig(hostPath, lanPath, "demo"))
	assert.Equal(t, "https://127.0.0.1:35993", serverIn(t, hostPath))
	assert.Equal(t, "https://kubeaid.lan:35993", serverIn(t, lanPath))

	// A cluster recreated for this machine only drops the old LAN kubeconfig.
	writeServerKubeconfig(t, hostPath, "https://127.0.0.1:35993")
	require.NoError(t, splitLANKubeconfig(hostPath, lanPath, "demo"))
	assert.NoFileExists(t, lanPath)

	writeServerKubeconfig(t, hostPath, "https://192.168.1.251:35993")
	require.NoError(t, splitLANKubeconfig(hostPath, "", "demo"))
	assert.Equal(t, "https://192.168.1.251:35993", serverIn(t, hostPath))
}

func TestIsLANHost(t *testing.T) {
	for host, want := range map[string]bool{
		"192.168.1.251": true, "kubeaid.lan": true,
		"127.0.0.1": false, "localhost": false, "0.0.0.0": false, "::1": false, "": false,
	} {
		assert.Equal(t, want, IsLANHost(host), host)
	}
}

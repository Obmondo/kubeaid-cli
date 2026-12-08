// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// writeKubeconfigForServer writes a kubeconfig whose only cluster is serverURL.
func writeKubeconfigForServer(t *testing.T, serverURL string) string {
	t.Helper()

	kubeconfig := `apiVersion: v1
kind: Config
clusters:
- name: test
  cluster:
    server: ` + serverURL + `
users:
- name: test
  user:
    token: not-a-real-token
contexts:
- name: test
  context:
    cluster: test
    user: test
current-context: test
`
	path := filepath.Join(t.TempDir(), "kubeconfig.yaml")
	require.NoError(t, os.WriteFile(path, []byte(kubeconfig), 0o600))
	return path
}

func TestCheckClusterReachable(t *testing.T) {
	t.Run("the API server lists nodes", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "/api/v1/nodes", r.URL.Path)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"kind":"NodeList","apiVersion":"v1","items":[]}`)
		}))
		t.Cleanup(server.Close)

		assert.NoError(t, CheckClusterReachable(context.Background(), writeKubeconfigForServer(t, server.URL), 5*time.Second))
	})

	// What a disabled load balancer looks like from outside: nothing answers.
	t.Run("the API server never answers", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
		}))
		t.Cleanup(server.Close)

		started := time.Now()
		err := CheckClusterReachable(context.Background(), writeKubeconfigForServer(t, server.URL), 200*time.Millisecond)
		assert.Error(t, err)
		assert.Less(t, time.Since(started), 5*time.Second, "the check must give up at its timeout")
	})

	t.Run("the kubeconfig doesn't exist", func(t *testing.T) {
		err := CheckClusterReachable(context.Background(), filepath.Join(t.TempDir(), "missing.yaml"), time.Second)
		assert.ErrorContains(t, err, "loading kubeconfig")
	})
}

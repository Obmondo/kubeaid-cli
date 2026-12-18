// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestClusterKeyName(t *testing.T) {
	assert.Equal(t, "kubeaid-demo-argocd", ClusterKeyName("demo", "argocd"))
	assert.Equal(t, "kubeaid-demo-push", ClusterKeyName("kubeaid-demo", "push"))
}

func TestDeployKeyTitle(t *testing.T) {
	assert.Equal(t, "kubeaid-demo-argocd", DeployKeyTitle("~/.ssh/kubeaid-demo-argocd", "demo", "argocd"))
	assert.Equal(t, "kubeaid-demo-argocd-2", DeployKeyTitle("/home/you/.ssh/kubeaid-demo-argocd-2", "demo", "argocd"))
	assert.Equal(t, "kubeaid-demo-push", DeployKeyTitle("~/.ssh/id_ed25519", "demo", "push"))
	// Another cluster's key file doesn't lend its name.
	assert.Equal(t, "kubeaid-demo-push", DeployKeyTitle("~/.ssh/kubeaid-other-push", "demo", "push"))
}

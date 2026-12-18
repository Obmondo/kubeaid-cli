// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"path/filepath"
	"strings"
)

// ClusterKeyName is kubeaid-<cluster>-<use>, the name config generate gives a new key file.
func ClusterKeyName(clusterName, use string) string {
	return "kubeaid-" + strings.TrimPrefix(clusterName, "kubeaid-") + "-" + use
}

// DeployKeyTitle is a key's title on the repo. A file config generate made keeps its own name, like
// kubeaid-demo-argocd-2, so keys from different runs can be told apart. Any other file, like
// ~/.ssh/id_ed25519, gets ClusterKeyName.
func DeployKeyTitle(keyPath, clusterName, use string) string {
	title := ClusterKeyName(clusterName, use)
	if name := filepath.Base(keyPath); strings.HasPrefix(name, title) {
		return name
	}
	return title
}

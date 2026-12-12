// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Obmondo/kubeaid-cli/pkg/config"
	"github.com/Obmondo/kubeaid-cli/pkg/constants"
)

// TestValuesArgoCDOwnsKubeAidAppProjectWhenObmondoMonitoring covers the
// values-argocd gate: Obmondo monitoring must own the kubeaid AppProject
// (with kubeaid-agent role) via extraObjects and disable the chart default
// that has no roles. Also pins that ExtraKnownHosts still merges under the
// same argo-cd: key when both are set — easy to break with a second top-level
// argo-cd: block.
func TestValuesArgoCDOwnsKubeAidAppProjectWhenObmondoMonitoring(t *testing.T) {
	const tmplPath = "templates/argocd-apps/values-argocd.yaml.tmpl"

	t.Run("renders AppProject with kubeaid-agent role when ObmondoMonitoring", func(t *testing.T) {
		out := renderEmbeddedTemplate(t, tmplPath, TemplateValues{
			ObmondoMonitoring: true,
		})
		assert.Contains(t, out, "kubeaidAppProject:")
		assert.Contains(t, out, "enabled: false")
		assert.Contains(t, out, "kind: AppProject")
		assert.Contains(t, out, "name: kubeaid-agent")
		assert.Contains(t, out, "p, proj:kubeaid:kubeaid-agent, applications, get, kubeaid/*, allow")
		assert.Contains(t, out, "p, proj:kubeaid:kubeaid-agent, applications, sync, kubeaid/*, allow")
	})

	t.Run("still renders extraHosts when both monitoring and known hosts are set", func(t *testing.T) {
		out := renderEmbeddedTemplate(t, tmplPath, TemplateValues{
			ObmondoMonitoring: true,
			ExtraKnownHosts:   []string{"github.com ssh-ed25519 AAAA"},
		})
		assert.Contains(t, out, "extraHosts:")
		assert.Contains(t, out, "github.com ssh-ed25519 AAAA")
		assert.Contains(t, out, "kind: AppProject")
	})

	t.Run("renders only extraHosts when monitoring is off", func(t *testing.T) {
		out := renderEmbeddedTemplate(t, tmplPath, TemplateValues{
			ExtraKnownHosts: []string{"github.com ssh-ed25519 AAAA"},
		})
		assert.Contains(t, out, "extraHosts:")
		assert.NotContains(t, out, "kubeaidAppProject:")
		assert.NotContains(t, out, "kind: AppProject")
	})
}

// TestArgoCDProjectRoleSecretTemplate pins namespace + token key: the agent
// reads obmondo/argocd-project-role-kubeaid-agent key "token". Wrong
// namespace (e.g. argocd) is a silent auth failure after secrets sync.
func TestArgoCDProjectRoleSecretTemplate(t *testing.T) {
	const tmplPath = "templates/sealed-secrets/obmondo/argocd-project-role-kubeaid-agent.yaml.tmpl"

	out := renderEmbeddedTemplate(t, tmplPath, TemplateValues{
		ArgoCDProjectRoleToken: "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.test",
	})
	assert.Contains(t, out, "name: argocd-project-role-kubeaid-agent")
	assert.Contains(t, out, "namespace: obmondo")
	assert.Contains(t, out, `token: "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.test"`)
}

// TestArgoCDAppIgnoresAppProjectJWTTokens: create-token writes jwtTokens on
// the live AppProject; without ignoreDifferences a sync strips them and the
// sealed JWT stops validating.
func TestArgoCDAppIgnoresAppProjectJWTTokens(t *testing.T) {
	const tmplPath = "templates/argocd-apps/templates/argocd.yaml.tmpl"

	tv := TemplateValues{}
	tv.KubeaidFork = config.KubeAidForkConfig{URL: "https://example.com/kubeaid.git", Version: "v1.2.3"}
	tv.KubeaidConfigFork = config.KubeaidConfigForkConfig{
		URL: "https://example.com/kubeaid-config.git", Directory: "demo",
	}
	out := renderEmbeddedTemplate(t, tmplPath, tv)
	assert.Contains(t, out, "name: kubeaid")
	assert.Contains(t, out, `.spec.roles[]?.jwtTokens`)
}

func TestSealsProjectRoleToken(t *testing.T) {
	// The main cluster's token always goes into kubeaid-config.
	assert.True(t, sealsProjectRoleToken(constants.ClusterTypeMain, constants.CloudProviderHetzner))
	// On Local, the management cluster is the cluster.
	assert.True(t, sealsProjectRoleToken(constants.ClusterTypeManagement, constants.CloudProviderLocal))
	// A cloud bootstrap's management cluster is temporary: its ArgoCD's token
	// wouldn't work on the main cluster.
	assert.False(t, sealsProjectRoleToken(constants.ClusterTypeManagement, constants.CloudProviderAWS))
}

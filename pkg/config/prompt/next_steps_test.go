// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package prompt

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Obmondo/kubeaid-cli/pkg/utils/ui"
)

// The keys come first, in the list, and the steps before bootstrap only show when they apply.
func TestNextSteps(t *testing.T) {
	keys := &ui.Step{Text: "Add the deploy keys to acme/kubeaid-config. Skip any you've already added."}
	out := NextSteps(PromptResult{ConfigsDirectory: "/tmp/kubeaid-demo", DeployKeysStep: keys, DeployKeysToAdd: 2})
	lines := strings.Split(out, "\n")
	assert.Contains(t, out, "/tmp/kubeaid-demo/general.yaml")
	assert.Contains(t, out, "/tmp/kubeaid-demo/secrets.yaml")
	assert.Less(t, strings.Index(out, "Config written"), strings.Index(out, "Next steps"), "what happened, then what to do")
	assert.Contains(t, out, "1. Add the deploy keys to acme/kubeaid-config")
	assert.Contains(t, out, "2. Check they work")
	assert.Contains(t, lines, "       kubeaid-cli config check --configs-directory /tmp/kubeaid-demo")
	assert.Contains(t, out, "3. Bootstrap the cluster:")
	assert.Contains(t, lines, "       kubeaid-cli cluster bootstrap --configs-directory /tmp/kubeaid-demo")
	assert.Contains(t, out, "4. Once it's up")
	assert.Contains(t, lines, "       kubeaid-cli cluster status --configs-directory /tmp/kubeaid-demo")
	assert.NotContains(t, out, "above", "nothing to scroll back for")
	assert.NotContains(t, out, "NetBird")

	out = NextSteps(PromptResult{ConfigsDirectory: "/tmp/kubeaid-demo", DeployKeysStep: keys, DeployKeysToAdd: 1})
	assert.Contains(t, out, "2. Check it works")

	// No keys left to add: straight to bootstrap. NetBird needs a policy, and the agent pushes.
	netbird := netBirdPolicyStep(&PromptedConfig{
		ClusterType: "workload", ClusterName: "acme", NetBirdDNS: "netbird.acme.com", Lockdown: boolPointer(true),
	})
	out = NextSteps(PromptResult{ConfigsDirectory: "/tmp/kubeaid-demo", NetBirdStep: netbird, PushWithAgent: true})
	assert.NotContains(t, out, "deploy key")
	assert.NotContains(t, out, "config check")
	assert.Contains(t, out, "1. Let your laptop reach the cluster through NetBird:")
	assert.Contains(t, out, `usually the group "k8s-acme", on TCP 6443`)
	assert.Contains(t, out, "2. Bootstrap the cluster:")
	assert.Contains(t, out, "Then press ENTER here.")
}

func boolPointer(b bool) *bool { return &b }

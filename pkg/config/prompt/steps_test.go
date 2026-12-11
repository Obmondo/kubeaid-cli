// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package prompt

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Obmondo/kubeaid-cli/pkg/config/parser"
	"github.com/Obmondo/kubeaid-cli/pkg/constants"
	"github.com/Obmondo/kubeaid-cli/pkg/render"
)

func TestPromptSteps(t *testing.T) {
	local := &PromptedConfig{CloudProvider: constants.CloudProviderLocal, ClusterType: constants.ClusterTypeWorkload}
	assert.Equal(t, []string{stepBasics, stepK8sVersion, "Local cluster access", stepSecurity, stepGit}, promptSteps(local))

	aws := &PromptedConfig{CloudProvider: constants.CloudProviderAWS, ClusterType: constants.ClusterTypeWorkload}
	assert.Equal(t, []string{
		stepBasics, stepK8sVersion, stepNetBird, "AWS settings", stepSecurity, stepGit, stepObmondo,
	}, promptSteps(aws))

	vpn := &PromptedConfig{CloudProvider: constants.CloudProviderHetzner, ClusterType: constants.ClusterTypeVPN}
	assert.Equal(t, []string{
		stepBasics, stepK8sVersion, stepVPN, "Hetzner settings", stepSecurity, stepGit, stepObmondo,
	}, promptSteps(vpn))
}

func TestStepHeader(t *testing.T) {
	// The provider isn't picked yet, so there's no total.
	assert.Contains(t, stepHeader(&PromptedConfig{}, stepBasics), "Step 1 ·")

	local := &PromptedConfig{CloudProvider: constants.CloudProviderLocal}
	assert.Contains(t, stepHeader(local, stepGit), "Step 5 of 5")

	hetzner := &PromptedConfig{CloudProvider: constants.CloudProviderHetzner, ClusterType: constants.ClusterTypeWorkload}
	assert.Contains(t, stepHeader(hetzner, "Hetzner settings"), "Step 4 of 7")
}

// A step the plan doesn't have, like NetBird on Local, gets no number rather than a wrong one.
func TestStepHeaderOutsideThePlan(t *testing.T) {
	local := &PromptedConfig{CloudProvider: constants.CloudProviderLocal}
	header := stepHeader(local, stepNetBird)
	assert.Contains(t, header, stepNetBird)
	assert.NotContains(t, header, "Step")
}

// Local only skips the NetBird and Obmondo questions when there's nothing to keep: a mesh or support
// it already has gets its form, pre-filled, so a half-filled block is finished, not kept as it is.
func TestLocalNetBirdAndObmondoQuestions(t *testing.T) {
	restoreJoin, restoreObmondo := runNetBirdJoinForm, runObmondoSupportFormFn
	t.Cleanup(func() { runNetBirdJoinForm, runObmondoSupportFormFn = restoreJoin, restoreObmondo })
	joinAsked, obmondoAsked := false, false
	runNetBirdJoinForm = func(*PromptedConfig) (bool, error) { joinAsked = true; return true, nil }
	runObmondoSupportFormFn = func(*PromptedConfig) error { obmondoAsked = true; return nil }

	local := func() *PromptedConfig {
		return &PromptedConfig{CloudProvider: constants.CloudProviderLocal, ClusterType: constants.ClusterTypeWorkload}
	}

	// Nothing set: neither is asked.
	session := &promptSession{cfg: local(), state: &promptState{}}
	require.NoError(t, session.collectWorkloadNetBirdIfNeeded())
	require.NoError(t, session.collectObmondoSupportIfNeeded())
	assert.False(t, joinAsked)
	assert.False(t, obmondoAsked)

	// A half-filled mesh, from general.yaml or an earlier round on another provider: asked again.
	halfMesh := local()
	halfMesh.NetBirdDNS = "netbird.example.com"
	session = &promptSession{cfg: halfMesh, state: &promptState{}}
	require.NoError(t, session.collectWorkloadNetBirdIfNeeded())
	assert.True(t, joinAsked)
	assert.Equal(t, "netbird.example.com", halfMesh.NetBirdDNS, "the form starts from what's there")

	// Support on without its cert and key: asked, or bootstrap would fail on it.
	noCert := local()
	noCert.Obmondo = &render.ObmondoConfig{CustomerID: "acme", Monitoring: true}
	session = &promptSession{cfg: noCert, state: &promptState{}}
	require.NoError(t, session.collectObmondoSupportIfNeeded())
	assert.True(t, obmondoAsked)

	// Support that's complete stays as it is.
	obmondoAsked = false
	complete := local()
	complete.Obmondo = &render.ObmondoConfig{CustomerID: "acme", Monitoring: true, CertPath: "/c.pem", KeyPath: "/k.pem"}
	session = &promptSession{cfg: complete, state: &promptState{}}
	require.NoError(t, session.collectObmondoSupportIfNeeded())
	assert.False(t, obmondoAsked)
	assert.Equal(t, "acme", complete.Obmondo.CustomerID)
}

// The security questions start on the config's answers. Without them, Local starts with both off.
func TestSecurityDefaults(t *testing.T) {
	scan, tetragon := securityDefaults(&PromptedConfig{CloudProvider: constants.CloudProviderHetzner})
	assert.True(t, scan)
	assert.False(t, tetragon)

	scan, tetragon = securityDefaults(&PromptedConfig{CloudProvider: constants.CloudProviderLocal})
	assert.False(t, scan)
	assert.False(t, tetragon)

	on := true
	scan, tetragon = securityDefaults(&PromptedConfig{
		CloudProvider: constants.CloudProviderLocal, VulnerabilityScanning: &on, RuntimeDetection: &on,
	})
	assert.True(t, scan)
	assert.True(t, tetragon)
}

// Local lists its built-in versions newest first, with the newest minor but one recommended.
func TestLocalK8sVersionOptions(t *testing.T) {
	images := map[string]parser.K3sImage{
		"1.35": {K8sVersion: "v1.35.11"}, "1.36": {K8sVersion: "v1.36.7"}, "1.37": {K8sVersion: "v1.37.3"},
	}

	options, picked := localK8sVersionOptions(images, "v1.36.8")
	labels := make([]string, len(options))
	for i, option := range options {
		labels[i] = option.Key
	}
	assert.Equal(t, []string{"v1.37.3 (newest)", "v1.36.7 (recommended)", "v1.35.11"}, labels)
	assert.Equal(t, "v1.36.7", picked, "the detected minor, at the built-in patch")

	_, picked = localK8sVersionOptions(images, "v1.35.2")
	assert.Equal(t, "v1.35.11", picked, "a version picked earlier keeps its minor")

	_, picked = localK8sVersionOptions(images, "")
	assert.Equal(t, "v1.36.7", picked, "nothing detected: the recommended one")
}

func TestProfileForVersion(t *testing.T) {
	profiles := []K8sProfile{
		{Name: "first", Version: "v1.37.1"},
		{Name: "second", Version: "v1.36.4"},
		{Name: "third", Version: "v1.35.9", Disabled: true},
	}
	assert.Equal(t, "second", profileForVersion(profiles, "v1.36.0"), "matches on the minor")
	assert.Empty(t, profileForVersion(profiles, "v1.35.9"), "a disabled profile isn't picked")
	assert.Empty(t, profileForVersion(profiles, ""))
}

func TestKubePrometheusFor(t *testing.T) {
	for minor, compatible := range constants.KubernetesKubePrometheusVersionCompatibilityMatrix {
		k8s := minor + ".0"
		for _, version := range compatible {
			assert.Equal(t, version, kubePrometheusFor(k8s, version), "a compatible version is kept")
		}
		assert.Equal(t, compatible[len(compatible)-1], kubePrometheusFor(k8s, "v0.1.0"),
			"an incompatible one is replaced by the newest that works")
	}
	assert.Equal(t, "v0.18.0", kubePrometheusFor("not-a-version", "v0.18.0"))
}

// "(recommended)" follows the option the cursor starts on.
func TestKeyOptions(t *testing.T) {
	fresh := keyOptions(keyCreate, "")
	assert.Equal(t, "Create a new key (recommended)", fresh[0].Key)
	assert.Equal(t, "Use a key file I already have", fresh[1].Key)

	found := keyOptions(keyExisting, "~/.ssh/kubeaid-test-argocd")
	assert.Equal(t, "Create a new key", found[0].Key)
	assert.Equal(t, "Use the key at ~/.ssh/kubeaid-test-argocd (recommended)", found[1].Key)
	assert.Equal(t, keyExisting, found[1].Value)
}

func TestFreeKeyPath(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	require.NoError(t, createClusterKey("~/.ssh/kubeaid-demo-argocd", "kubeaid-demo-argocd"))
	assert.Equal(t, "~/.ssh/kubeaid-demo-argocd-2", freeKeyPath("~/.ssh/kubeaid-demo-argocd"))

	require.NoError(t, createClusterKey("~/.ssh/kubeaid-demo-argocd-2", "kubeaid-demo-argocd"))
	assert.Equal(t, "~/.ssh/kubeaid-demo-argocd-3", freeKeyPath("~/.ssh/kubeaid-demo-argocd"))
}

func TestNewestStableTag(t *testing.T) {
	assert.Equal(t, "40.0.0", newestStableTag([]string{"v1.0.2", "39.0.1", "40.0.0", "kd-32.9.1", "41.0.0-rc1"}))
	assert.Empty(t, newestStableTag([]string{"kd-32.9.1"}))
}

func TestKubeAidSummary(t *testing.T) {
	assert.Equal(t, "40.0.0", kubeAidSummary(&PromptedConfig{
		KubeaidForkURL: constants.KubeAidPublicHTTPSURL, KubeaidVersion: "40.0.0",
	}))
	assert.Equal(t, "40.0.0 from https://github.com/acme/KubeAid.git", kubeAidSummary(&PromptedConfig{
		KubeaidForkURL: "https://github.com/acme/KubeAid.git", KubeaidVersion: "40.0.0",
	}))
	assert.Contains(t, kubeAidSummary(&PromptedConfig{KubeaidForkURL: constants.KubeAidPublicHTTPSURL}),
		"set forkURLs.kubeaid.version")
}

// Local writes the version its built-in K3s image runs, so bootstrap has no other patch to explain.
func TestLocalK8sVersion(t *testing.T) {
	images, err := parser.BuiltInK3sImages()
	require.NoError(t, err)
	image, ok := images["1.36"]
	require.True(t, ok)

	assert.Equal(t, image.K8sVersion, localK8sVersion("v1.36.99"))
	assert.Equal(t, "v1.20.1", localK8sVersion("v1.20.1"), "no built-in image: left alone")
}

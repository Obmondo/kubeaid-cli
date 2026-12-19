// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package prompt

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Obmondo/clusteraid/pkg/config/parser"
	"github.com/Obmondo/clusteraid/pkg/constants"
	"github.com/Obmondo/clusteraid/pkg/render"
)

func TestPromptSteps(t *testing.T) {
	local := &PromptedConfig{CloudProvider: constants.CloudProviderLocal, ClusterType: constants.ClusterTypeWorkload}
	assert.Equal(t, []string{stepK8sVersion, stepBasics, "Local cluster access", stepGit}, promptSteps(local))

	// k0s is a cluster someone keeps: it's asked about NetBird, security and Obmondo support.
	k0s := &PromptedConfig{CloudProvider: constants.CloudProviderLocal, LocalDistribution: constants.LocalDistributionK0s}
	assert.Equal(t, []string{
		stepK8sVersion, stepBasics, stepNetBird, "Local cluster access", stepSecurity, stepGit, stepObmondo,
	}, promptSteps(k0s))
	scans, _ := securityDefaults(k0s)
	assert.True(t, scans, "risk scans start on, as on the cloud providers")

	aws := &PromptedConfig{CloudProvider: constants.CloudProviderAWS, ClusterType: constants.ClusterTypeWorkload}
	assert.Equal(t, []string{
		stepK8sVersion, stepBasics, stepNetBird, "AWS settings", stepSecurity, stepGit, stepObmondo,
	}, promptSteps(aws))

	vpn := &PromptedConfig{CloudProvider: constants.CloudProviderHetzner, ClusterType: constants.ClusterTypeVPN}
	assert.Equal(t, []string{
		stepK8sVersion, stepBasics, stepVPN, "Hetzner settings", stepSecurity, stepGit, stepObmondo,
	}, promptSteps(vpn))
}

func TestStepHeader(t *testing.T) {
	// The provider isn't picked yet, so there's no total, but the first two steps are first for all.
	assert.Contains(t, stepHeader(&PromptedConfig{}, stepK8sVersion), "● [1] Kubernetes version")
	assert.Contains(t, stepHeader(&PromptedConfig{}, stepBasics), "● [2] Cluster basics")

	local := &PromptedConfig{CloudProvider: constants.CloudProviderLocal}
	assert.Contains(t, stepHeader(local, stepGit), "● [4/4] Git repo and keys")

	hetzner := &PromptedConfig{CloudProvider: constants.CloudProviderHetzner, ClusterType: constants.ClusterTypeWorkload}
	assert.Contains(t, stepHeader(hetzner, "Hetzner settings"), "● [4/7] Hetzner settings")
}

// A step the plan doesn't have, like NetBird on Local, gets no number rather than a wrong one.
func TestStepHeaderOutsideThePlan(t *testing.T) {
	local := &PromptedConfig{CloudProvider: constants.CloudProviderLocal}
	header := stepHeader(local, stepNetBird)
	assert.Contains(t, header, stepNetBird)
	assert.NotContains(t, header, "[")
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

// A new key is always recommended. An earlier run's key is offered second, by its path.
func TestKeyOptions(t *testing.T) {
	fresh := keyOptions("")
	assert.Equal(t, "Create a new key (recommended)", fresh[0].Key)
	assert.Equal(t, keyCreate, fresh[0].Value)
	assert.Equal(t, "Use a key file I already have", fresh[1].Key)

	found := keyOptions("~/.ssh/kubeaid-test-argocd")
	assert.Equal(t, "Create a new key (recommended)", found[0].Key)
	assert.Equal(t, "Use the key from an earlier run: ~/.ssh/kubeaid-test-argocd", found[1].Key)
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

func overrideBuiltInK3sImages(t *testing.T, images map[string]parser.K3sImage) {
	t.Helper()
	original := builtInK3sImagesFn
	builtInK3sImagesFn = func() (map[string]parser.K3sImage, error) { return images, nil }
	t.Cleanup(func() { builtInK3sImagesFn = original })
}

// v1.34.0 was skipped and v1.35.0 re-released, like K3s did; v1.36.1–6 are left out and v1.36.8
// isn't out yet.
var testK3sImages = map[string]parser.K3sImage{
	"1.34": {K8sVersion: "v1.34.2", Tag: "v1.34.2-k3s1", Tags: map[string]string{
		"v1.34.1": "v1.34.1-k3s1", "v1.34.2": "v1.34.2-k3s1",
	}},
	"1.35": {K8sVersion: "v1.35.1", Tag: "v1.35.1-k3s1", Tags: map[string]string{
		"v1.35.0": "v1.35.0-k3s3", "v1.35.1": "v1.35.1-k3s1",
	}},
	"1.36": {K8sVersion: "v1.36.7", Tag: "v1.36.7-k3s1", Tags: map[string]string{
		"v1.36.0": "v1.36.0-k3s1", "v1.36.7": "v1.36.7-k3s1",
	}},
}

// Local runs the newest version K3s has released up to the one picked.
func TestLocalK8sVersion(t *testing.T) {
	overrideBuiltInK3sImages(t, testK3sImages)

	assert.Equal(t, "v1.36.7", localK8sVersion("v1.36.8"), "not released yet: the one before")
	assert.Equal(t, "v1.36.0", localK8sVersion("v1.36.0"), "released: kept")
	assert.Equal(t, "v1.35.0", localK8sVersion("v1.35.0"), "re-released: kept")
	assert.Equal(t, "v1.36.0", localK8sVersion("v1.36.3"), "skipped: the one before")
	assert.Equal(t, "v1.36.7", localK8sVersion("v1.38.1"), "a minor K3s hasn't released: its newest")
	assert.Equal(t, "v1.20.1", localK8sVersion("v1.20.1"), "nothing before it: left alone")
}

// Only Local moves to a version K3s has; other providers keep the newest upstream patch.
func TestAdjustLocalK8sVersion(t *testing.T) {
	overrideBuiltInK3sImages(t, testK3sImages)

	local := &promptSession{cfg: &PromptedConfig{CloudProvider: constants.CloudProviderLocal, K8sVersion: "v1.36.8"}}
	local.adjustLocalK8sVersion()
	assert.Equal(t, "v1.36.7", local.cfg.K8sVersion)

	aws := &promptSession{cfg: &PromptedConfig{CloudProvider: constants.CloudProviderAWS, K8sVersion: "v1.36.8"}}
	aws.adjustLocalK8sVersion()
	assert.Equal(t, "v1.36.8", aws.cfg.K8sVersion)

	// k0s doesn't use the K3s images, releases each minor version from .1, and each patch a few
	// days after upstream.
	orig := k0sNewestReleasedPatchFn
	t.Cleanup(func() { k0sNewestReleasedPatchFn = orig })
	k0sNewestReleasedPatchFn = func(_ context.Context, version string) string {
		if version == "v1.36.9" {
			return "v1.36.8"
		}
		return version
	}
	k0s := func(version string) string {
		s := &promptSession{cfg: &PromptedConfig{
			CloudProvider: constants.CloudProviderLocal, LocalDistribution: constants.LocalDistributionK0s, K8sVersion: version,
		}}
		s.adjustLocalK8sVersion()
		return s.cfg.K8sVersion
	}
	assert.Equal(t, "v1.37.1", k0s("v1.37.0"), "Bleeding Edge's .0 moves to .1")
	assert.Equal(t, "v1.36.8", k0s("v1.36.8"), "a later patch is kept, K3s image or not")
	assert.Equal(t, "v1.36.8", k0s("v1.36.9"), "not released by k0s yet: the newest it has")
}

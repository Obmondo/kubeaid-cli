// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package prompt_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	configpkg "github.com/Obmondo/clusteraid/pkg/config"
)

// TestBareMetal_PromptFlow tests the bare-metal provider prompt flow.
func TestBareMetal_PromptFlow(t *testing.T) {
	binary := buildTestBinary(t)
	sshKeyPath := setupDummySSHKey(t)
	pushKeyPath := setupPushKey(t)
	outputDir := t.TempDir()
	c, cmd := newConsole(t, binary, outputDir)

	// First the Kubernetes version, the same profiles for every provider.
	c.expectString("K8s version profile:")
	c.acceptDefault()

	// Cluster basics group: provider + name (same group).
	// Bare-metal is the last option in the provider select.
	c.expectString("Cloud provider:")
	c.selectOption(bareMetalOption())

	// Still in the same group — next field is Cluster name.
	c.expectString("Cluster name:")
	c.sendLine("e2e-baremetal")

	// NetBird mesh: workload clusters choose whether to join. Yes →
	// collect the Management URL, mesh domain and operator service-user token.

	c.expectString("joining a NetBird mesh")
	c.send("y\r")
	c.expectString("NetBird Management URL")
	c.sendLine("netbird.vpn.example.com")
	c.expectString("Internal domain for apps")
	c.sendLine("mesh.example.com")
	c.expectString("service-user token")
	c.sendLine("nbp_e2etoken")

	// Bare-metal control-plane/worker topology: one control-plane
	// host is required (add-loop asks for the first host unconditionally,
	// then offers "add another"); decline to keep an odd (1) CP count,
	// decline workers, then accept the endpoint default (the CP host).
	c.expectString("Control-plane host #1")
	c.sendLine("e2e-baremetal")

	c.expectString("Add another control-plane host?")
	c.acceptDefault()

	c.expectString("Control plane configured")
	c.acceptDefault()

	c.expectString("Add a worker host?")
	c.acceptDefault()

	c.expectString("Workers configured")
	c.acceptDefault()

	c.expectString("Control-plane endpoint")
	c.acceptDefault()

	// Security apps form: risk exposure monitoring (default Yes), then
	// runtime detection (default No) in a second group.
	c.expectString("Enable risk exposure monitoring?")
	c.acceptDefault()

	c.expectString("Enable runtime detection (Tetragon)?")
	c.acceptDefault()

	// Git/SSH form: deploy key + config URL in one group,
	// then Git SSH key in a second group (no SSH agent).
	c.expectString("[6/7]")
	c.expectString("Your kubeaid-config repo")
	c.sendLine("git@github.com:e2e/kubeaid-config.git")

	c.expectString("ArgoCD deploy key:")
	c.selectOption(1)
	c.expectString("Push key:")
	c.selectOption(1)
	c.expectString("ArgoCD deploy key's private key file:")
	c.sendLine(sshKeyPath)
	c.expectString("Push key's private key file:")
	c.sendLine(pushKeyPath)

	// Summary confirm.
	c.expectString("Looks good?")
	c.acceptDefault()

	c.expectString("[7/7]")
	c.expectString("Do you want Obmondo support?")
	c.acceptDefault()

	require.NoError(t, cmd.Wait(), "binary must exit cleanly")

	general := readGeneratedFile(t, outputDir, "general.yaml")

	// Cluster basics.
	assert.Contains(t, general, "name: e2e-baremetal")
	assert.Contains(t, general, "type: workload")
	assert.Contains(t, general, "enableAuditLogging: false")
	assert.Contains(t, general, "dnsZone: mesh.example.com")
	assert.Contains(t, general, "dns: netbird.vpn.example.com")

	// Git / forks.
	assert.Contains(t, general, "sshUsername: git")
	assert.Contains(t, general, "useSSHAgent: false")
	assert.Contains(t, general, "directory:")

	// Bare-metal specifics.
	assert.Contains(t, general, "bare-metal:")
	assert.Contains(t, general, "port: 22")
	assert.Contains(t, general, "host: e2e-baremetal")
	assert.Contains(t, general, "publicAddress: e2e-baremetal")
	assert.Contains(t, general, "port: 6443")
	assert.Contains(t, general, "privateKeyFilePath: "+sshKeyPath)
	assert.Contains(t, general, "privateKeyFilePath: "+pushKeyPath)

	// K8s version should be auto-detected.
	var generalMap map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(general), &generalMap))
	cluster, ok := generalMap["cluster"].(map[string]any)
	require.True(t, ok)
	assert.NotEmpty(t, cluster["k8sVersion"], "k8sVersion should be auto-detected")
}

// TestLocal_PromptFlow tests the local provider prompt flow: four steps, with the same
// Kubernetes version profiles as the others. Local skips NetBird, the security apps, which stay
// off, and Obmondo support.
func TestLocal_PromptFlow(t *testing.T) {
	binary := buildTestBinary(t)
	outputDir := t.TempDir()
	c, cmd := newConsole(t, binary, outputDir)

	// First the Kubernetes version, the same profiles for every provider.
	c.expectString("● [1] Kubernetes version")
	c.expectString("K8s version profile:")
	c.acceptDefault()

	// Local is index 4 in the provider select.
	c.expectString("Cloud provider:")
	c.selectOption(4)

	c.expectString("Cluster name:")
	c.sendLine("e2e-local")

	c.expectString("[3/4]")
	c.expectString("Who should reach the cluster's API?")
	c.acceptDefault()

	// The address copied from the browser: general.yaml gets the SSH URL.
	c.expectString("[4/4]")
	c.expectString("Your kubeaid-config repo")
	c.sendLine("https://github.com/e2e/kubeaid-config")

	// Create both keys, under the scratch HOME.
	c.expectString("ArgoCD deploy key:")
	c.acceptDefault()
	c.expectString("Push key:")
	c.acceptDefault()
	c.expectString("Save the new ArgoCD deploy key as:")
	c.acceptDefault()
	c.expectString("Save the new push key as:")
	c.acceptDefault()

	// The summary shows the defaults local didn't ask about.
	c.expectString("NetBird mesh:  no")
	c.expectString("Risk scans:    no")
	c.expectString("Tetragon:      no")
	c.expectString("Looks good?")
	c.acceptDefault()

	// The keys come last, after the config is written.
	c.expectString("Add the deploy keys to e2e/kubeaid-config")
	c.expectString("https://github.com/e2e/kubeaid-config/settings/keys/new")
	c.expectString("kubeaid-e2e-local-argocd")
	c.expectString("kubeaid-e2e-local-push")

	require.NoError(t, cmd.Wait(), "binary must exit cleanly")

	general := readGeneratedFile(t, outputDir, "general.yaml")
	secrets := readGeneratedFile(t, outputDir, "secrets.yaml")

	assert.Contains(t, general, "name: e2e-local")
	assert.Contains(t, general, "type: workload")
	assert.Contains(t, general, "local: {}")
	assert.Contains(t, general, "url: git@github.com:e2e/kubeaid-config.git")
	assert.Contains(t, general, "useSSHAgent: false")
	assert.Contains(t, general, "/.ssh/kubeaid-e2e-local-push\n")
	assert.Contains(t, general, "/.ssh/kubeaid-e2e-local-argocd\n")

	// The defaults: no mesh, no Obmondo support, no security apps.
	assert.NotContains(t, general, "netbird:")
	assert.NotContains(t, general, "obmondo:")
	assert.Contains(t, general, "vulnerabilityScanning: false")
	assert.Contains(t, general, "runtimeDetection: false")
	assert.Nil(t, parseSecretsConfig(t, secrets).NetBird)

	var generalMap map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(general), &generalMap))
	cluster, ok := generalMap["cluster"].(map[string]any)
	require.True(t, ok)
	assert.NotEmpty(t, cluster["k8sVersion"], "k8sVersion should be auto-detected")
}

// TestLocalK0s_PromptFlow picks Bleeding Edge, then local-k0s: k0s releases each minor version from
// .1, so the .0 moves to the .1, and general.yaml gets distribution k0s.
func TestLocalK0s_PromptFlow(t *testing.T) {
	if !localK0sOffered() {
		t.Skip("local-k0s is offered on Linux only")
	}
	binary := buildTestBinary(t)
	outputDir := t.TempDir()
	c, cmd := newConsole(t, binary, outputDir)

	// The same version profiles as the other providers. Bleeding Edge is the last one.
	c.expectString("K8s version profile:")
	c.selectOption(3)

	// local-k0s comes right after local.
	c.expectString("Cloud provider:")
	c.selectOption(5)
	c.expectString("Cluster name:")
	c.sendLine("e2e-k0s")

	c.expectString("k0s releases each Kubernetes version from .1")

	// A cluster someone keeps, so it's asked what the cloud providers are: NetBird, security and
	// Obmondo support. Default answers: no mesh, risk scans on, no Tetragon, no support.
	c.expectString("[3/7]")
	c.expectString("joining a NetBird mesh")
	c.acceptDefault()

	c.expectString("[4/7]")
	c.expectString("Who gets a kubeconfig for the cluster?")
	c.acceptDefault()

	c.expectString("[5/7]")
	c.expectString("Enable risk exposure monitoring?")
	c.acceptDefault()
	c.expectString("Enable runtime detection (Tetragon)?")
	c.acceptDefault()

	c.expectString("[6/7]")
	c.expectString("Your kubeaid-config repo")
	c.sendLine("git@github.com:e2e/kubeaid-config.git")
	c.expectString("ArgoCD deploy key:")
	c.acceptDefault()
	c.expectString("Push key:")
	c.acceptDefault()
	c.expectString("Save the new ArgoCD deploy key as:")
	c.acceptDefault()
	c.expectString("Save the new push key as:")
	c.acceptDefault()

	c.expectString("local-k0s (k0s on this Linux machine)")
	c.expectString("Looks good?")
	c.acceptDefault()

	c.expectString("[7/7]")
	c.expectString("Do you want Obmondo support?")
	c.acceptDefault()

	require.NoError(t, cmd.Wait(), "binary must exit cleanly")

	general := readGeneratedFile(t, outputDir, "general.yaml")
	assert.Contains(t, general, "local:\n    distribution: k0s\n")
	assert.Contains(t, general, "vulnerabilityScanning: true")
	assert.Regexp(t, `k8sVersion: v1\.\d+\.1\n`, general, "the .0 moved to .1")
}

// TestLocal_PromptFlow_ExistingKeys uses key files the operator already has.
func TestLocal_PromptFlow_ExistingKeys(t *testing.T) {
	binary := buildTestBinary(t)
	sshKeyPath := setupDummySSHKey(t)
	pushKeyPath := setupPushKey(t)
	outputDir := t.TempDir()
	c, cmd := newConsole(t, binary, outputDir)

	// First the Kubernetes version, the same profiles for every provider.
	c.expectString("K8s version profile:")
	c.acceptDefault()

	c.expectString("Cloud provider:")
	c.selectOption(4)
	c.expectString("Cluster name:")
	c.sendLine("e2e-local-keys")

	// On the LAN. Ctrl+U clears the detected address, and the spaces a paste brings along are dropped.
	c.expectString("Who should reach the cluster's API?")
	c.selectOption(1)
	c.expectString("LAN address of this machine:")
	c.send("\x15")
	c.sendLine(" kubeaid.lan  ")

	c.expectString("Your kubeaid-config repo")
	c.sendLine("git@github.com:e2e/kubeaid-config.git")

	c.expectString("ArgoCD deploy key:")
	c.selectOption(1)
	c.expectString("Push key:")
	c.selectOption(1)
	c.expectString("ArgoCD deploy key's private key file:")
	c.sendLine(sshKeyPath)
	c.expectString("Push key's private key file:")
	c.sendLine(pushKeyPath)

	c.expectString("Looks good?")
	c.acceptDefault()

	require.NoError(t, cmd.Wait(), "binary must exit cleanly")

	general := readGeneratedFile(t, outputDir, "general.yaml")
	assert.Contains(t, general, "name: e2e-local-keys")
	assert.Contains(t, general, "local:\n    lanAddress: \"kubeaid.lan\"")
	assert.Contains(t, general, "privateKeyFilePath: "+sshKeyPath)
	assert.Contains(t, general, "privateKeyFilePath: "+pushKeyPath)
}

// A second run for the same cluster finds the first run's keys. It still recommends new ones, which go
// to -2 paths, and offers the earlier keys second.
func TestLocal_PromptFlow_EarlierRunKeys(t *testing.T) {
	binary := buildTestBinary(t)
	home := t.TempDir()
	sshDir := filepath.Join(home, ".ssh")
	require.NoError(t, os.MkdirAll(sshDir, 0o700))
	for _, name := range []string{"kubeaid-e2e-again-argocd", "kubeaid-e2e-again-push"} {
		earlier, err := os.ReadFile(setupPushKey(t))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(sshDir, name), earlier, 0o600)) //nolint:gosec // sshDir is under t.TempDir().
	}
	outputDir := t.TempDir()
	c, cmd := newConsole(t, binary, outputDir, "HOME="+home)

	c.expectString("K8s version profile:")
	c.acceptDefault()
	c.expectString("Cloud provider:")
	c.selectOption(4)
	c.expectString("Cluster name:")
	c.sendLine("e2e-again")
	c.expectString("Who should reach the cluster's API?")
	c.acceptDefault()

	c.expectString("Your kubeaid-config repo")
	c.sendLine("git@github.com:e2e/kubeaid-config.git")
	c.expectString("ArgoCD deploy key:")
	c.expectString("Use the key from an earlier run: ~/.ssh/kubeaid-e2e-again-argocd")
	c.acceptDefault()
	c.expectString("Push key:")
	c.acceptDefault()
	c.expectString("Save the new ArgoCD deploy key as:")
	c.acceptDefault()
	c.expectString("Save the new push key as:")
	c.acceptDefault()
	c.expectString("Looks good?")
	c.acceptDefault()
	c.expectString("kubeaid-e2e-again-argocd-2")

	require.NoError(t, cmd.Wait(), "binary must exit cleanly")

	output := c.output()
	assert.Contains(t, output, "Create a new key (recommended)")
	assert.NotContains(t, output, "earlier run: ~/.ssh/kubeaid-e2e-again-argocd (recommended)")

	general := readGeneratedFile(t, outputDir, "general.yaml")
	assert.Contains(t, general, "/.ssh/kubeaid-e2e-again-argocd-2\n")
	assert.Contains(t, general, "/.ssh/kubeaid-e2e-again-push-2\n")
	assert.FileExists(t, filepath.Join(sshDir, "kubeaid-e2e-again-argocd-2.pub"))
}

// The detected address only prefills the question: Ctrl+C before it's answered saves no lanAddress.
func TestLocal_AbortAtAccessQuestionSavesNoLANAddress(t *testing.T) {
	binary := buildTestBinary(t)
	outputDir := t.TempDir()
	c, cmd := newConsole(t, binary, outputDir)

	// First the Kubernetes version, the same profiles for every provider.
	c.expectString("K8s version profile:")
	c.acceptDefault()

	c.expectString("Cloud provider:")
	c.selectOption(4)

	c.expectString("Cluster name:")
	c.sendLine("e2e-local-abort")

	c.expectString("Who should reach the cluster's API?")
	c.abort()

	c.expectString("Save the answers entered so far")
	c.send("y\r")
	_ = cmd.Wait() // exits 130 after saving

	general := readGeneratedFile(t, outputDir, "general.yaml")
	assert.Contains(t, general, "name: e2e-local-abort")
	assert.NotContains(t, general, "lanAddress")
}

// TestAWS_PromptFlow tests the AWS provider prompt flow.
func TestAWS_PromptFlow(t *testing.T) {
	binary := buildTestBinary(t)
	sshKeyPath := setupDummySSHKey(t)
	pushKeyPath := setupPushKey(t)
	outputDir := t.TempDir()
	c, cmd := newConsole(t, binary, outputDir)

	// First the Kubernetes version, the same profiles for every provider.
	c.expectString("K8s version profile:")
	c.acceptDefault()

	// Cluster basics: AWS is index 0.
	c.expectString("Cloud provider:")
	c.selectOption(0)

	c.expectString("Cluster name:")
	c.sendLine("e2e-aws")

	// NetBird mesh: workload clusters choose whether to join. Yes →
	// collect the Management URL, mesh domain and operator service-user token.

	c.expectString("joining a NetBird mesh")
	c.send("y\r")
	c.expectString("NetBird Management URL")
	c.sendLine("netbird.vpn.example.com")
	c.expectString("Internal domain for apps")
	c.sendLine("mesh.example.com")
	c.expectString("service-user token")
	c.sendLine("nbp_e2etoken")

	// Control-plane flavour select (before credentials). Default is
	// the first option: self-managed.
	c.expectString("Control plane:")
	c.acceptDefault()

	// AWS credentials form.
	// HOME is set to a scratch dir in newConsole so ~/.aws is empty.
	c.expectString("Access Key ID:")
	c.sendLine("aws-access-key")

	c.expectString("Secret Access Key:")
	c.sendLine("aws-secret-key")

	c.expectString("Session Token")
	c.acceptDefault()

	// HA confirm is in the same credentials form, after the cred group.
	c.expectString("Enable high availability")
	c.acceptDefault()
	c.expectString("EC2 key pair name:")
	c.sendLine("e2e-nodes")

	// Still inside the credentials step: AMI lookup runs here. If it fails
	// (no network in CI), manual AMI inputs are shown — one for the control
	// plane (arm64) and one for the worker node-group (amd64).
	nextPrompt := c.expectAnyString(
		"AMI ID for the control plane",
		"Enable risk exposure monitoring?",
	)
	if nextPrompt == "AMI ID for the control plane" {
		c.sendLine("ami-0e2etestmanualcp1")
		c.expectString("AMI ID for the worker node-group")
		c.sendLine("ami-0e2etestmanualnd1")

		c.expectString("Enable risk exposure monitoring?")
	}

	// Security apps form: accept both defaults.
	c.acceptDefault()

	c.expectString("Enable runtime detection (Tetragon)?")
	c.acceptDefault()

	// Git/SSH.
	c.expectString("[6/7]")
	c.expectString("Your kubeaid-config repo")
	c.sendLine("git@github.com:e2e/kubeaid-config.git")

	c.expectString("ArgoCD deploy key:")
	c.selectOption(1)
	c.expectString("Push key:")
	c.selectOption(1)
	c.expectString("ArgoCD deploy key's private key file:")
	c.sendLine(sshKeyPath)
	c.expectString("Push key's private key file:")
	c.sendLine(pushKeyPath)

	c.expectString("Looks good?")
	c.acceptDefault()

	c.expectString("[7/7]")
	c.expectString("Do you want Obmondo support?")
	c.acceptDefault()

	require.NoError(t, cmd.Wait(), "binary must exit cleanly")

	general := readGeneratedFile(t, outputDir, "general.yaml")
	secrets := readGeneratedFile(t, outputDir, "secrets.yaml")

	// Cluster basics.
	assert.Contains(t, general, "name: e2e-aws")
	assert.Contains(t, general, "type: workload")
	assert.Contains(t, general, "enableAuditLogging: false")
	assert.Contains(t, general, "dnsZone: mesh.example.com")
	assert.Contains(t, general, "dns: netbird.vpn.example.com")

	// Git / forks.
	assert.Contains(t, general, "sshUsername: git")
	assert.Contains(t, general, "directory:")

	// AWS specifics.
	assert.Contains(t, general, "region: eu-west-1")
	assert.Contains(t, general, "instanceType: t4g.medium")
	assert.Contains(t, general, "instanceType: c6i.xlarge")
	assert.Contains(t, general, "replicas: 3")
	assert.Contains(t, general, "bastionEnabled: true")
	assert.Contains(t, general, "loadBalancerScheme: internet-facing")

	assert.Contains(t, general, "sshKeyName: e2e-nodes")

	// AMI ID should always be set: auto-detected from Canonical or entered manually.
	assert.Contains(t, general, "ami:")
	assert.Contains(t, general, "id: ami-")

	// K8s version should be auto-detected.
	var generalMap map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(general), &generalMap))
	cluster, ok := generalMap["cluster"].(map[string]any)
	require.True(t, ok)
	assert.NotEmpty(t, cluster["k8sVersion"], "k8sVersion should be auto-detected")

	// Secrets.
	secretsConfig := parseSecretsConfig(t, secrets)
	require.NotNil(t, secretsConfig.AWS)
	assert.Equal(t, "aws-access-key", secretsConfig.AWS.AWSAccessKeyID)
	assert.Equal(t, "aws-secret-key", secretsConfig.AWS.AWSSecretAccessKey)
	assert.Empty(t, secretsConfig.AWS.AWSSessionToken)

	// NetBird operator token collected by the mesh-join form.
	require.NotNil(t, secretsConfig.NetBird)
	assert.Equal(t, "nbp_e2etoken", secretsConfig.NetBird.APIKey)
}

// TestAzure_PromptFlow tests the Azure provider prompt flow.
func TestAzure_PromptFlow(t *testing.T) {
	binary := buildTestBinary(t)
	sshKeyPath := setupDummySSHKey(t)
	pushKeyPath := setupPushKey(t)
	vmSSHPubPath, oidcKeyPath := setupAzureSelfManagedKeys(t)
	outputDir := t.TempDir()
	c, cmd := newConsole(t, binary, outputDir)

	// First the Kubernetes version, the same profiles for every provider.
	c.expectString("K8s version profile:")
	c.acceptDefault()

	// Cluster basics: Azure is index 1.
	c.expectString("Cloud provider:")
	c.selectOption(1)

	c.expectString("Cluster name:")
	c.sendLine("e2eazure")

	// NetBird mesh: workload clusters choose whether to join. Yes →
	// collect the Management URL, mesh domain and operator service-user token.

	c.expectString("joining a NetBird mesh")
	c.send("y\r")
	c.expectString("NetBird Management URL")
	c.sendLine("netbird.vpn.example.com")
	c.expectString("Internal domain for apps")
	c.sendLine("mesh.example.com")
	c.expectString("service-user token")
	c.sendLine("nbp_e2etoken")

	// Control-plane flavour select (before credentials). Default is
	// the first option: self-managed.
	c.expectString("Control plane:")
	c.acceptDefault()

	// Azure credentials form (all in one group + HA confirm).
	c.expectString("Tenant ID:")
	c.sendLine("tenant-123")

	c.expectString("Subscription ID:")
	c.sendLine("sub-456")

	c.expectString("Client ID:")
	c.sendLine("client-id-123")

	c.expectString("Client Secret:")
	c.sendLine("client-secret-456")

	c.expectString("Enable high availability")
	c.acceptDefault()

	// Self-managed extras : the workload-identity OIDC signing key pair.
	c.expectString("OIDC signing key")
	c.sendLine(oidcKeyPath)

	// The Microsoft Graph autofill fails against the fake credentials, so
	// the manual service-principal object-id prompt appears.
	c.expectString("service principal object ID")
	c.sendLine("aad-principal-789")

	// Security apps form: accept both defaults.
	c.expectString("Enable risk exposure monitoring?")
	c.acceptDefault()

	c.expectString("Enable runtime detection (Tetragon)?")
	c.acceptDefault()

	// Git/SSH.
	c.expectString("[6/7]")
	c.expectString("Your kubeaid-config repo")
	c.sendLine("git@github.com:e2e/kubeaid-config.git")

	c.expectString("ArgoCD deploy key:")
	c.selectOption(1)
	c.expectString("Push key:")
	c.selectOption(1)
	c.expectString("ArgoCD deploy key's private key file:")
	c.sendLine(sshKeyPath)
	c.expectString("Push key's private key file:")
	c.sendLine(pushKeyPath)

	// The dummy deploy key is ed25519, which Azure VMs can't use — so the
	// RSA VM login key fallback prompt appears after the Git/SSH step.
	c.expectString("VM SSH public key file")
	c.sendLine(vmSSHPubPath)

	c.expectString("Looks good?")
	c.acceptDefault()

	c.expectString("[7/7]")
	c.expectString("Do you want Obmondo support?")
	c.acceptDefault()

	require.NoError(t, cmd.Wait(), "binary must exit cleanly")

	general := readGeneratedFile(t, outputDir, "general.yaml")
	secrets := readGeneratedFile(t, outputDir, "secrets.yaml")

	// Cluster basics.
	assert.Contains(t, general, "name: e2eazure")
	assert.Contains(t, general, "type: workload")
	assert.Contains(t, general, "enableAuditLogging: false")
	assert.Contains(t, general, "dnsZone: mesh.example.com")
	assert.Contains(t, general, "dns: netbird.vpn.example.com")

	// Git / forks.
	assert.Contains(t, general, "sshUsername: git")
	assert.Contains(t, general, "directory:")

	// Azure specifics.
	assert.Contains(t, general, "tenantID: tenant-123")
	assert.Contains(t, general, "subscriptionID: sub-456")
	assert.Contains(t, general, "location: westeurope")
	assert.Contains(t, general, "vmSize: Standard_B2s")
	assert.Contains(t, general, "diskSizeGB: 128")
	assert.Contains(t, general, "replicas: 3")
	assert.Contains(t, general, "storageAccount: e2eazuresa")
	assert.Contains(t, general, "loadBalancerType: Public")
	assert.Contains(t, general, "principalID: aad-principal-789")
	assert.Contains(t, general, "sshPublicKey: \"ssh-rsa ")
	assert.Contains(t, general, "privateKeyFilePath: "+oidcKeyPath)
	assert.Contains(t, general, "publicKeyFilePath: "+oidcKeyPath+".pub")
	assert.Contains(t, general, "offer: ubuntu-26_04-lts")
	assert.Contains(t, general, "vmSize: Standard_F4s_v2")

	// K8s version should be auto-detected.
	var generalMap map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(general), &generalMap))
	cluster, ok := generalMap["cluster"].(map[string]any)
	require.True(t, ok)
	assert.NotEmpty(t, cluster["k8sVersion"], "k8sVersion should be auto-detected")

	// Secrets.
	secretsConfig := parseSecretsConfig(t, secrets)
	require.NotNil(t, secretsConfig.Azure)
	assert.Equal(t, "client-id-123", secretsConfig.Azure.ClientID)
	assert.Equal(t, "client-secret-456", secretsConfig.Azure.ClientSecret)

	// NetBird operator token collected by the mesh-join form.
	require.NotNil(t, secretsConfig.NetBird)
	assert.Equal(t, "nbp_e2etoken", secretsConfig.NetBird.APIKey)
}

// TestHetznerHCloud_PromptFlow tests the Hetzner hcloud provider prompt flow.
func TestHetznerHCloud_PromptFlow(t *testing.T) {
	binary := buildTestBinary(t)
	sshKeyPath := setupDummySSHKey(t)
	pushKeyPath := setupPushKey(t)
	certPath := setupDummyCert(t)
	keyPath := setupDummyTLSKey(t)
	outputDir := t.TempDir()
	c, cmd := newConsole(t, binary, outputDir)

	// First the Kubernetes version, the same profiles for every provider.
	c.expectString("K8s version profile:")
	c.acceptDefault()

	// Cluster basics: Hetzner is index 2.
	c.expectString("Cloud provider:")
	c.selectOption(2)

	c.expectString("Cluster name:")
	c.sendLine("e2e-hetzner")

	// Cluster-kind group appears for Hetzner; workload is the default.
	c.expectString("What are you setting up?")
	c.acceptDefault()

	// NetBird mesh: workload clusters choose whether to join. Yes →
	// collect the Management URL, mesh domain and operator service-user token.

	c.expectString("[3/7]")
	c.expectString("joining a NetBird mesh")
	c.send("y\r")
	c.expectString("NetBird Management URL")
	c.sendLine("netbird.vpn.example.com")
	c.expectString("Internal domain for apps")
	c.sendLine("mesh.example.com")
	c.expectString("service-user token")
	c.sendLine("nbp_e2etoken")

	// Hetzner credentials form: mode + token + SSH key + HA.
	c.expectString("Mode:")
	c.acceptDefault()

	c.expectString("Cloud API token:")
	c.sendLine("hetzner-token-abc")

	c.expectString("SSH private key file path:")
	c.sendLine(sshKeyPath)

	c.expectString("Enable high availability")
	c.acceptDefault()

	// Security apps form: accept both defaults.
	c.expectString("Enable risk exposure monitoring?")
	c.acceptDefault()

	c.expectString("Enable runtime detection (Tetragon)?")
	c.acceptDefault()

	// Git/SSH.
	c.expectString("[6/7]")
	c.expectString("Your kubeaid-config repo")
	c.sendLine("git@github.com:e2e/kubeaid-config.git")

	c.expectString("ArgoCD deploy key:")
	c.selectOption(1)
	c.expectString("Push key:")
	c.selectOption(1)
	c.expectString("ArgoCD deploy key's private key file:")
	c.sendLine(sshKeyPath)
	c.expectString("Push key's private key file:")
	c.sendLine(pushKeyPath)

	c.expectString("Looks good?")
	c.acceptDefault()

	c.expectString("[7/7]")
	c.expectString("Do you want Obmondo support?")
	c.send("y\r")
	c.expectString("Obmondo mTLS cert path:")
	c.sendLine(certPath)
	c.expectString("Obmondo mTLS key path:")
	c.sendLine(keyPath)

	require.NoError(t, cmd.Wait(), "binary must exit cleanly")

	general := readGeneratedFile(t, outputDir, "general.yaml")
	secrets := readGeneratedFile(t, outputDir, "secrets.yaml")

	// Cluster basics.
	assert.Contains(t, general, "name: e2e-hetzner")
	assert.Contains(t, general, "type: workload")
	assert.Contains(t, general, "enableAuditLogging: false")
	assert.Contains(t, general, "dnsZone: mesh.example.com")
	assert.Contains(t, general, "dns: netbird.vpn.example.com")
	assert.Contains(t, general, "monitoring: true")
	assert.Contains(t, general, "certPath: "+certPath)
	assert.Contains(t, general, "keyPath: "+keyPath)

	// Git / forks.
	assert.Contains(t, general, "sshUsername: git")
	assert.Contains(t, general, "directory:")

	// Hetzner specifics.
	assert.Contains(t, general, "mode: hcloud")
	assert.Contains(t, general, "zone: eu-central")
	assert.Contains(t, general, "machineType: cax21")
	assert.Contains(t, general, "replicas: 3")
	assert.Contains(t, general, "region: hel1")
	assert.Contains(t, general, "imageName: ubuntu-26.04")
	assert.Contains(t, general, "cidr: \"10.0.0.0/16\"")
	assert.Contains(t, general, "hcloudServersSubnetCIDR: \"10.0.0.0/24\"")

	// The default worker node-group — without it the cluster comes up
	// with zero workers.
	assert.NotContains(t, general, "hcloud: []")
	assert.Contains(t, general, "- name: default")
	assert.Contains(t, general, "machineType: cpx31")
	assert.Contains(t, general, "minSize: 3")
	assert.Contains(t, general, "maxSize: 6")

	keyName := strings.TrimSuffix(filepath.Base(sshKeyPath), filepath.Ext(sshKeyPath))
	assert.Contains(t, general, "name: "+keyName)

	// K8s version should be auto-detected.
	var generalMap map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(general), &generalMap))
	cluster, ok := generalMap["cluster"].(map[string]any)
	require.True(t, ok)
	assert.NotEmpty(t, cluster["k8sVersion"], "k8sVersion should be auto-detected")

	// Secrets.
	secretsConfig := parseSecretsConfig(t, secrets)
	require.NotNil(t, secretsConfig.Hetzner)
	assert.Equal(t, "hetzner-token-abc", secretsConfig.Hetzner.APIToken)

	// NetBird operator token collected by the mesh-join form.
	require.NotNil(t, secretsConfig.NetBird)
	assert.Equal(t, "nbp_e2etoken", secretsConfig.NetBird.APIKey)
}

func parseSecretsConfig(t *testing.T, secrets string) configpkg.SecretsConfig {
	t.Helper()

	var cfg configpkg.SecretsConfig
	require.NoError(t, yaml.Unmarshal([]byte(secrets), &cfg))
	return cfg
}

// TestBYOH_PromptFlow tests the BYOH provider prompt flow : the BYOH form, then hosts collected
// with the generic bare-metal flow, then the kube-vip virtual IP.
func TestBYOH_PromptFlow(t *testing.T) {
	binary := buildTestBinary(t)
	sshKeyPath := setupDummySSHKey(t)
	pushKeyPath := setupPushKey(t)
	outputDir := t.TempDir()
	c, cmd := newConsole(t, binary, outputDir)

	// First the Kubernetes version, the same profiles for every provider.
	c.expectString("K8s version profile:")
	c.acceptDefault()

	// Cluster basics. BYOH is index 3 in the provider select.
	c.expectString("Cloud provider:")
	c.selectOption(3)

	c.expectString("Cluster name:")
	c.sendLine("e2e-byoh")

	c.expectString("joining a NetBird mesh")
	c.send("n\r")

	// BYOH form : Ubuntu release (default 24.04), then this machine's address.
	c.expectString("Ubuntu release on the hosts:")
	c.acceptDefault()

	c.expectString("This machine's address")
	c.sendLine("192.0.2.1")

	// With the registry reachable, the Kubernetes version is narrowed to the versions Platform9
	// publishes a bundle for; offline, that question is skipped.
	if c.expectAnyString("Kubernetes version:", "Control-plane host #1") == "Kubernetes version:" {
		c.acceptDefault()
		c.expectString("Control-plane host #1")
	}

	// Hosts : one control-plane host, one worker in the default "workers" group.
	c.sendLine("192.0.2.10")

	c.expectString("Add another control-plane host?")
	c.acceptDefault()

	c.expectString("Control plane configured")
	c.acceptDefault()

	c.expectString("Add a worker host?")
	c.send("y\r")

	c.expectString("Worker host #1")
	c.sendLine("192.0.2.20")

	c.expectString("Add another worker host?")
	c.acceptDefault()

	c.expectString("Worker node-group name:")
	c.acceptDefault()

	c.expectString("Workers configured")
	c.acceptDefault()

	// The virtual IP has no default : it must be a free address, not a host.
	c.expectString("Control-plane virtual IP:")
	c.sendLine("192.0.2.100")

	c.expectString("Enable risk exposure monitoring?")
	c.acceptDefault()

	c.expectString("Enable runtime detection (Tetragon)?")
	c.acceptDefault()

	c.expectString("[6/7]")
	c.expectString("Your kubeaid-config repo")
	c.sendLine("git@github.com:e2e/kubeaid-config.git")

	c.expectString("ArgoCD deploy key:")
	c.selectOption(1)
	c.expectString("Push key:")
	c.selectOption(1)
	c.expectString("ArgoCD deploy key's private key file:")
	c.sendLine(sshKeyPath)
	c.expectString("Push key's private key file:")
	c.sendLine(pushKeyPath)

	c.expectString("Looks good?")
	c.acceptDefault()

	c.expectString("[7/7]")
	c.expectString("Do you want Obmondo support?")
	c.acceptDefault()

	require.NoError(t, cmd.Wait(), "binary must exit cleanly")

	general := readGeneratedFile(t, outputDir, "general.yaml")

	var generalConfig configpkg.GeneralConfig
	//nolint:musttag // same as ParseConfigFiles.
	require.NoError(t, yaml.Unmarshal([]byte(general), &generalConfig), general)

	byohConfig := generalConfig.Cloud.BYOH
	require.NotNil(t, byohConfig, general)
	assert.Equal(t, "192.0.2.1", byohConfig.ManagementCluster.APIServerHost)
	assert.Equal(t, "24.04", byohConfig.OS.Version)
	assert.Equal(t, "192.0.2.100", byohConfig.ControlPlane.Endpoint.Host)
	require.Len(t, byohConfig.ControlPlane.Hosts, 1)
	assert.Equal(t, "192.0.2.10", byohConfig.ControlPlane.Hosts[0].Address)
	require.Len(t, byohConfig.NodeGroups, 1)
	assert.Equal(t, "workers", byohConfig.NodeGroups[0].Name)
	require.Len(t, byohConfig.NodeGroups[0].Hosts, 1)
	assert.Equal(t, "192.0.2.20", byohConfig.NodeGroups[0].Hosts[0].Address)
	assert.Contains(t, general, "privateKeyFilePath: "+pushKeyPath)
}

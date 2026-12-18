// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package prompt

import (
	"crypto/tls"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os"
	"path"
	"regexp"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/Obmondo/clusteraid/pkg/cert"
	"github.com/Obmondo/clusteraid/pkg/constants"
	"github.com/Obmondo/clusteraid/pkg/utils/ui"
)

// printSummary renders the configuration summary box, in sections, before "Looks good?".
func printSummary(cfg *PromptedConfig, state *promptState) {
	provider := cfg.CloudProvider
	switch {
	case isLocalK0s(cfg):
		provider = constants.CloudProviderLocalK0sLabel + " (" + constants.CloudProviderLocalK0sDescription + ")"
	case isLocal(cfg):
		provider = constants.CloudProviderLocalLabel + " (" + constants.CloudProviderLocalDescription + ")"
	}
	name := cfg.ClusterName
	if cfg.ClusterType == constants.ClusterTypeVPN {
		name += " (VPN cluster)"
	}

	lines := []string{
		summarySection("Cluster"),
		summaryRow("Name", name),
		summaryRow("Provider", provider),
	}
	lines = append(lines, indentLines(prompterForProvider(cfg.CloudProvider).SummaryLines(cfg))...)
	lines = append(lines,
		summaryRow("Kubernetes", cfg.K8sVersion),
		summaryRow("KubeAid", kubeAidSummary(cfg)),
	)
	if state != nil && state.ObmondoSupport {
		lines = append(lines, summaryRow("Obmondo", yesNo(obmondoSupportEnabled(cfg))))
	}

	var network []string
	switch cfg.ClusterType {
	case constants.ClusterTypeVPN:
		network = []string{
			fmt.Sprintf("  Keycloak DNS:  %s", cfg.KeycloakDNS),
			fmt.Sprintf("  NetBird DNS:   %s", cfg.NetBirdDNS),
			fmt.Sprintf("  CP endpoint:   %s", cfg.ControlPlaneEndpoint),
			fmt.Sprintf("  ACME email:    %s", cfg.ACMEEmail),
		}
	case constants.ClusterTypeWorkload:
		network = workloadNetBirdSummaryLines(cfg)
	}
	if len(network) > 0 {
		lines = append(lines, "", summarySection("Network"))
		lines = append(lines, indentLines(network)...)
	}

	if cfg.VulnerabilityScanning != nil && cfg.RuntimeDetection != nil {
		lines = append(lines, "", summarySection("Security"),
			summaryRow("Risk scans", yesNo(*cfg.VulnerabilityScanning)),
			summaryRow("Tetragon", yesNo(*cfg.RuntimeDetection)),
		)
	}

	pushKey := cfg.SSHKeyPath
	switch {
	case cfg.UseSSHAgent && cfg.AgentPushKey != "":
		pushKey = "SSH agent: " + keyLabel(cfg.AgentPushKey)
	case cfg.UseSSHAgent:
		pushKey = "SSH agent"
	}
	lines = append(lines, "", summarySection("Git"),
		summaryRow("Config repo", cfg.KubeaidConfigForkURL),
		summaryRow("ArgoCD key", cfg.KubeaidConfigDeployKeyPath),
		summaryRow("Push key", pushKey),
	)

	// A mesh set in general.yaml shows under Network, so the hint is only for a cluster without one.
	if isLocalK3d(cfg) && !cfg.NetBirdBlockEnabled() {
		lines = append(lines, "", "  Local doesn't ask about NetBird: set cluster.netbird in general.yaml to join a mesh.")
	}

	width := ui.BoxContentWidth()
	for i, line := range lines {
		lines[i] = fitSummaryLine(line, width)
	}
	fmt.Println()
	fmt.Println(ui.RenderBox(lipgloss.NewStyle().Bold(true).Render("Review your config"), ui.Accent, lines...))
}

// summaryRow lines its value up with the providers' SummaryLines, once those are indented.
func summaryRow(label, value string) string {
	return fmt.Sprintf("    %-15s%s", label+":", value)
}

func summarySection(title string) string {
	return "  " + ui.Heading(title)
}

// summaryLabel matches a summary row's label: up to 16 characters before the colon, then the padding.
var summaryLabel = regexp.MustCompile(`^(\s+)([A-Za-z][A-Za-z ()-]{0,15}:\s+)(\S.*)$`)

// fitSummaryLine dims a row's label, so its value stands out, and wraps a line too wide for the
// box under where its text starts: a long value stays in the value column.
func fitSummaryLine(line string, width int) string {
	if parts := summaryLabel.FindStringSubmatch(line); parts != nil {
		return ui.Hang(parts[1]+ui.Label(parts[2]), parts[3], width)
	}
	text := strings.TrimLeft(line, " ")
	return ui.Hang(line[:len(line)-len(text)], text, width)
}

// indentLines nests lines under a section heading.
func indentLines(lines []string) []string {
	nested := make([]string, len(lines))
	for i, line := range lines {
		nested[i] = "  " + line
	}
	return nested
}

// kubeAidSummary is the KubeAid version, plus the fork when it isn't the public repo.
func kubeAidSummary(cfg *PromptedConfig) string {
	version := cfg.KubeaidVersion
	if version == "" {
		version = "not detected: set forkURLs.kubeaid.version in general.yaml"
	}
	if cfg.KubeaidForkURL != "" && cfg.KubeaidForkURL != constants.KubeAidPublicHTTPSURL {
		version += " from " + cfg.KubeaidForkURL
	}
	return version
}

// workloadNetBirdSummaryLines summarises a workload cluster's NetBird join and,
// when it was asked (bare-metal on the mesh), the lockdown decision. A cluster
// that declined the mesh gets a single "no" line and no lockdown line — the
// Host Firewall is moot without a mesh to fall back to.
func workloadNetBirdSummaryLines(cfg *PromptedConfig) []string {
	if !cfg.NetBirdBlockEnabled() {
		return []string{"  NetBird mesh:  no"}
	}

	netbirdKey := "not set — bootstrap will ask"
	if cfg.NetBirdAPIKey != "" {
		netbirdKey = "provided"
	}
	lines := []string{
		"  NetBird mesh:  yes",
		fmt.Sprintf("  NetBird DNS:   %s", cfg.NetBirdDNS),
		fmt.Sprintf("  Mesh domain:   %s", cfg.NetBirdDNSZone),
		fmt.Sprintf("  NetBird key:   %s", netbirdKey),
	}
	if cfg.LockdownSet() {
		lockdown := "no"
		if cfg.LockdownValue() {
			lockdown = "yes — Host Firewall (CCNP) after bootstrap"
		}
		lines = append(lines, fmt.Sprintf("  Lockdown:      %s", lockdown))
	}

	return lines
}

// configuredSSHKeyPath reports whether general.yaml already answers a key path
// question, and refuses the run when it answers it wrongly.
//
// Set and resolving is an answer — the operator supplied that key once, and
// asking for it again on every re-run is noise. Set but not resolving is a
// broken config rather than an open question: re-asking would paper over a
// general.yaml pointing at a key that has moved or was never delivered, so the
// run stops and names the field instead. Unset is simply not answered yet.
func configuredSSHKeyPath(field, keyPath string) (bool, error) {
	if strings.TrimSpace(keyPath) == "" {
		return false, nil
	}

	if err := validateSSHKeyPath(keyPath); err != nil {
		return false, fmt.Errorf("%s is set to %q in general.yaml: %w", field, keyPath, err)
	}
	return true, nil
}

func validateSSHKeyPath(p string) error {
	if strings.TrimSpace(p) == "" {
		return errRequired
	}
	if repoURLPattern.MatchString(p) {
		return errRepoURLNotKeyPath
	}

	keyPath := expandTilde(p)

	info, err := os.Stat(keyPath)
	if err != nil {
		return fmt.Errorf("no file at %s", keyPath)
	}
	if info.IsDir() {
		return fmt.Errorf("%s is a directory: enter the private key file in it", keyPath)
	}

	data, err := os.ReadFile(keyPath)
	if err != nil {
		return fmt.Errorf("reading %s: %w", keyPath, err)
	}
	if publicKeyPattern.Match(data) {
		return errors.New("this is a public key: enter the private key file, without .pub")
	}

	err = validateSSHPrivateKey(data)
	if errors.Is(err, errOldKeyFormat) {
		return fmt.Errorf("%w: convert it with ssh-keygen -p -f %s", err, keyPath)
	}
	return err
}

func validateObmondoCertPath(p string) error {
	if strings.TrimSpace(p) == "" {
		return errRequired
	}

	certPath := expandTilde(p)
	if _, err := os.Stat(certPath); err != nil {
		return fmt.Errorf("file not found: %s", certPath)
	}

	if _, err := cert.ReadCN(certPath); err != nil {
		return fmt.Errorf("not a valid certificate: %w", err)
	}

	return nil
}

func validateObmondoKeyPath(certPath, keyPath string) error {
	if strings.TrimSpace(keyPath) == "" {
		return errRequired
	}

	expandedKeyPath := expandTilde(keyPath)
	if _, err := os.Stat(expandedKeyPath); err != nil {
		return fmt.Errorf("file not found: %s", expandedKeyPath)
	}

	if _, err := tls.LoadX509KeyPair(expandTilde(certPath), expandedKeyPath); err != nil {
		return fmt.Errorf("not a valid cert/key pair: %w", err)
	}

	return nil
}

// Matches the start of a public key line: ssh-ed25519, ecdsa-sha2-*, sk-ssh-ed25519@openssh.com...
var publicKeyPattern = regexp.MustCompile(`^(sk-)?(ssh|ecdsa)-`)

func validateSSHPrivateKey(data []byte) error {
	_, err := ssh.ParseRawPrivateKey(data)
	var passphraseMissing *ssh.PassphraseMissingError
	if errors.As(err, &passphraseMissing) {
		return errKeyHasPassphrase
	}
	if err != nil {
		return fmt.Errorf("not a valid SSH private key: %w", err)
	}
	// The config parser reads OpenSSH keys only.
	if block, _ := pem.Decode(data); block == nil || block.Type != constants.PEMBlockTypeOpenSSHPrivateKey {
		return errOldKeyFormat
	}
	return nil
}

// detectSSHKeyPath returns the path to the first SSH private key
// the operator has on this machine. Lookup order:
//
//  1. ~/.ssh/id_ed25519 then ~/.ssh/id_rsa (the standard names).
//  2. Whatever the SSH agent (yubikey or ssh-add'd key) reports
//     via `ssh-add -L`. Each line's 3rd field is typically the
//     original key file path the agent was given — match on a
//     real file under ~/.ssh and return that.
//
// Returns "" when nothing matches; caller's huh form falls back
// to an empty input the operator can fill in by hand.
func detectSSHKeyPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}

	for _, p := range []string{
		path.Join(home, ".ssh", "id_ed25519"),
		path.Join(home, ".ssh", "id_rsa"),
	} {
		if isPrivateKeyFile(p) {
			return "~/.ssh/" + path.Base(p)
		}
	}

	// Standard names didn't hit. If the agent has identities
	// loaded (yubikey, or any ssh-add'd key), one of them is
	// almost certainly the key the operator wants for this
	// cluster — peek at the agent's public-key listing for path
	// hints.
	if p := detectAgentSSHKeyPath(home); p != "" {
		return p
	}

	return ""
}

// detectAgentSSHKeyPath dials SSH_AUTH_SOCK and asks the agent
// for its loaded identities. For each identity whose comment is
// an absolute file path under home, return the first one whose
// corresponding private-key file exists. Returns "" if no agent
// / no agent keys / no comment matches a real file (yubikey-only
// setups where the comment is the card serial fall here).
func detectAgentSSHKeyPath(home string) string {
	socketPath := os.Getenv(constants.EnvNameSSHAuthSock)
	if socketPath == "" {
		return ""
	}
	conn, err := net.Dial("unix", socketPath) //nolint:gosec // G704: dialing the operator's own SSH agent socket from $SSH_AUTH_SOCK.
	if err != nil {
		return ""
	}
	defer func() { _ = conn.Close() }()

	identities, err := agent.NewClient(conn).List()
	if err != nil {
		return ""
	}
	for _, key := range identities {
		if !strings.HasPrefix(key.Comment, home+"/") {
			continue
		}
		if isPrivateKeyFile(key.Comment) {
			// Prefer the home-relative form since the rest of
			// the prompt collects ~/-style paths.
			return "~" + strings.TrimPrefix(key.Comment, home)
		}
	}
	return ""
}

// isPrivateKeyFile reports whether path exists and contains the
// "PRIVATE KEY" marker that's common to PEM and OpenSSH-format
// private keys.
func isPrivateKeyFile(p string) bool {
	data, err := os.ReadFile(p)
	if err != nil {
		return false
	}
	return strings.Contains(string(data), "PRIVATE KEY")
}

// expandTilde resolves a leading ~ to the user's home directory.
func expandTilde(p string) string {
	if !strings.HasPrefix(p, "~/") {
		return p
	}
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return p
	}
	return homeDir + p[1:]
}

// expandPaths resolves tilde (~) to the user's home directory in all file path fields.
func expandPaths(cfg *PromptedConfig) {
	cfg.SSHKeyPath = expandTilde(cfg.SSHKeyPath)
	cfg.KubeaidConfigDeployKeyPath = expandTilde(cfg.KubeaidConfigDeployKeyPath)
	cfg.HetznerSSHKeyPath = expandTilde(cfg.HetznerSSHKeyPath)
	cfg.AzureOIDCIssuerKeyPath = expandTilde(cfg.AzureOIDCIssuerKeyPath)
	if cfg.Obmondo != nil {
		cfg.Obmondo.CertPath = expandTilde(cfg.Obmondo.CertPath)
		cfg.Obmondo.KeyPath = expandTilde(cfg.Obmondo.KeyPath)
	}
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

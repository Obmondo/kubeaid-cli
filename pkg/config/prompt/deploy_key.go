// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package prompt

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/charmbracelet/huh"
	"github.com/charmbracelet/lipgloss"
	"golang.org/x/crypto/ssh"

	repourl "github.com/Obmondo/kubeaid-cli/pkg/repository/url"
)

const (
	keyCreate   = "create"
	keyExisting = "existing"
	keyAgent    = "agent"
)

var (
	errKeyHasPassphrase  = errors.New("this key has a passphrase, which kubeaid-cli can't ask for")
	errOldKeyFormat      = errors.New("this key is in the old PEM format, which kubeaid-cli doesn't read")
	errRepoURLNotKeyPath = errors.New("this is a repository URL: enter the path to a private key file, like ~/.ssh/kubeaid-argocd")
	errSameKey           = errors.New("this is the ArgoCD key: ArgoCD's key goes into the cluster and must be read-only, so push with another key")
	// errKeyNotWritten means the answers are fine but the key file couldn't be written, so the step can ask again.
	errKeyNotWritten = errors.New("couldn't create the key")
)

// Matches git@host:owner/repo and scheme://... URLs.
var repoURLPattern = regexp.MustCompile(`^([\w.-]+@[\w.-]+:|\w+://)`)

func validateKubeaidConfigRepoURL(repoURL string) error {
	if err := sshGitURL(repoURL); err != nil {
		return err
	}
	if _, err := repourl.Parse(repoURL); err != nil {
		return fmt.Errorf("not a repository URL: %w", err)
	}
	return nil
}

func clusterKeyName(clusterName, use string) string {
	return "kubeaid-" + strings.TrimPrefix(clusterName, "kubeaid-") + "-" + use
}

func validateDeployKeyPath(keyPath string) error {
	err := validateSSHKeyPath(keyPath)
	if errors.Is(err, errKeyHasPassphrase) {
		return errors.New("this key has a passphrase, and ArgoCD reads it inside the cluster where no one can type it: create a new key instead")
	}
	return err
}

func validatePushKeyPath(keyPath string) error {
	err := validateSSHKeyPath(keyPath)
	if errors.Is(err, errKeyHasPassphrase) {
		return fmt.Errorf("%w: load it with ssh-add %s, then run config generate again", errKeyHasPassphrase, keyPath)
	}
	return err
}

func validateNewKeyPath(keyPath string) error {
	if strings.TrimSpace(keyPath) == "" {
		return errRequired
	}
	if repoURLPattern.MatchString(keyPath) {
		return errRepoURLNotKeyPath
	}

	privateKeyPath := expandTilde(keyPath)
	for _, p := range []string{privateKeyPath, privateKeyPath + ".pub"} {
		if _, err := os.Stat(p); err == nil {
			return fmt.Errorf("%s already exists: use it as an existing key, or pick another name", p)
		}
	}
	return nil
}

// createDeployKey returns the public key as an authorized_keys line.
func createDeployKey(keyPath, comment string) (string, error) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", fmt.Errorf("generating key: %w", err)
	}

	privateKeyPEM, err := ssh.MarshalPrivateKey(privateKey, comment)
	if err != nil {
		return "", fmt.Errorf("encoding private key: %w", err)
	}
	sshPublicKey, err := ssh.NewPublicKey(publicKey)
	if err != nil {
		return "", fmt.Errorf("encoding public key: %w", err)
	}
	authorizedKey := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPublicKey))) + " " + comment

	privateKeyPath := expandTilde(keyPath)
	if err := os.MkdirAll(filepath.Dir(privateKeyPath), 0o700); err != nil {
		return "", fmt.Errorf("creating %s: %w", filepath.Dir(privateKeyPath), err)
	}
	if err := writeNewFile(privateKeyPath, pem.EncodeToMemory(privateKeyPEM), 0o600); err != nil {
		return "", err
	}
	if err := writeNewFile(privateKeyPath+".pub", []byte(authorizedKey+"\n"), 0o644); err != nil {
		return "", err
	}
	return authorizedKey, nil
}

func createClusterKey(keyPath, name string) error {
	if _, err := createDeployKey(keyPath, name); err != nil {
		return fmt.Errorf("%w %s: %w", errKeyNotWritten, name, err)
	}
	return nil
}

func writeNewFile(filePath string, content []byte, perm os.FileMode) error {
	file, err := os.OpenFile(filePath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return fmt.Errorf("creating %s: %w", filePath, err)
	}
	if _, err := file.Write(content); err != nil {
		_ = file.Close()
		return fmt.Errorf("writing %s: %w", filePath, err)
	}
	return file.Close()
}

func deployKeySettingsURL(repoURL string) string {
	parsed, err := repourl.Parse(repoURL)
	if err != nil || parsed.Host != "github.com" {
		return ""
	}
	return fmt.Sprintf("https://github.com/%s/%s/settings/keys/new", parsed.Owner, parsed.Repository)
}

type newDeployKey struct {
	name          string
	authorizedKey string
	// pubFile is "" when there's no .pub file for gh to read.
	pubFile string
	write   bool
	agent   bool
}

// keysToAdd reads the keys from the config, so a resumed or re-run prompt lists them too.
// agentKey is the agent key picked in this run; without one, every agent key is listed.
func keysToAdd(cfg *PromptedConfig, agentKey string) []newDeployKey {
	var keys []newDeployKey
	if key, ok := keyFromFile(cfg.KubeaidConfigDeployKeyPath, clusterKeyName(cfg.ClusterName, "argocd"), false); ok {
		keys = append(keys, key)
	}
	if !cfg.UseSSHAgent {
		if key, ok := keyFromFile(cfg.SSHKeyPath, clusterKeyName(cfg.ClusterName, "push"), true); ok {
			keys = append(keys, key)
		}
		return keys
	}

	agentKeys := agentPublicKeys()
	if agentKey != "" {
		agentKeys = []string{agentKey}
	}
	for _, authorizedKey := range agentKeys {
		keys = append(keys, newDeployKey{
			name: clusterKeyName(cfg.ClusterName, "push"), authorizedKey: authorizedKey, write: true, agent: true,
		})
	}
	return keys
}

// keyFromFile derives the public key from the private key, so it's right even without a .pub file.
func keyFromFile(keyPath, name string, write bool) (newDeployKey, bool) {
	if keyPath == "" {
		return newDeployKey{}, false
	}
	privateKey, err := os.ReadFile(expandTilde(keyPath))
	if err != nil {
		return newDeployKey{}, false
	}
	signer, err := ssh.ParsePrivateKey(privateKey)
	if err != nil {
		return newDeployKey{}, false
	}

	key := newDeployKey{
		name:          name,
		authorizedKey: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))) + " " + name,
		write:         write,
	}
	if _, err := os.Stat(expandTilde(keyPath) + ".pub"); err == nil {
		key.pubFile = keyPath + ".pub"
	}
	return key, true
}

// shellPath quotes a path for the shell, leaving a leading ~/ outside the quotes so it still expands.
func shellPath(p string) string {
	if !strings.ContainsAny(p, " \t'\"$`\\!*?[]{}()&;|<>#") {
		return p
	}
	prefix := ""
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		prefix, p = "~/", rest
	}
	return prefix + "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
}

var (
	keysHeadingStyle = lipgloss.NewStyle().Bold(true)
	keysLinkStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("39")).Underline(true)
	keysNameStyle    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#02BF87"))
	keysWriteOnStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("214"))
	keysHintStyle    = lipgloss.NewStyle().Faint(true)
)

// deployKeysToAdd leaves keys and commands unstyled at column 0, so a triple-click copies exactly one.
func deployKeysToAdd(repoURL string, keys []newDeployKey) string {
	if len(keys) == 0 {
		return ""
	}
	var w strings.Builder

	repoName := repoURL
	parsed, err := repourl.Parse(repoURL)
	onGitHub := err == nil && parsed.Host == "github.com"
	if err == nil {
		repoName = parsed.Owner + "/" + parsed.Repository
	}

	fmt.Fprintln(&w)
	heading := "  Add the deploy keys to "
	if len(keys) == 1 {
		heading = "  Add the deploy key to "
	}
	fmt.Fprintln(&w, keysHeadingStyle.Render(heading+repoName))
	if onGitHub {
		fmt.Fprintln(&w, "  "+keysLinkStyle.Render(deployKeySettingsURL(repoURL)))
	} else {
		fmt.Fprintln(&w, keysHintStyle.Render("  In the repo's deploy key settings."))
	}
	fmt.Fprintln(&w, keysHintStyle.Render("  Skip any you've already added."))

	for i, key := range keys {
		writeAccess := keysHintStyle.Render("write access: off")
		if key.write {
			writeAccess = keysWriteOnStyle.Render("write access: ON")
		}
		fmt.Fprintln(&w)
		fmt.Fprintf(&w, "  %d. %s   %s\n", i+1, keysNameStyle.Render(key.name), writeAccess)
		fmt.Fprintln(&w, key.authorizedKey)
	}

	if onGitHub && slices.ContainsFunc(keys, func(key newDeployKey) bool { return key.pubFile != "" }) {
		fmt.Fprintln(&w)
		fmt.Fprintln(&w, keysHintStyle.Render("  Or add them with the GitHub CLI:"))
		for _, key := range keys {
			if key.pubFile == "" {
				continue
			}
			command := fmt.Sprintf("gh repo deploy-key add %s -R %s -t %s", shellPath(key.pubFile), repoName, key.name)
			if key.write {
				command += " --allow-write"
			}
			fmt.Fprintln(&w, command)
		}
	}

	if slices.ContainsFunc(keys, func(key newDeployKey) bool { return key.agent }) {
		fmt.Fprintln(&w)
		fmt.Fprintln(&w, "  The push key is in your SSH agent. If it's already on your account, skip it:"+
			" it can push already, and the server won't take the same key twice.")
	}

	fmt.Fprintln(&w)
	fmt.Fprintln(&w, keysHintStyle.Render("  Bootstrap checks the keys before it creates anything."))
	fmt.Fprintln(&w)
	return w.String()
}

func agentPublicKeys() []string {
	out, err := exec.Command("ssh-add", "-L").Output()
	if err != nil {
		return nil
	}
	return strings.Split(strings.TrimSpace(string(out)), "\n")
}

// agentKeyOptions labels each agent key with its comment and fingerprint.
func agentKeyOptions(authorizedKeys []string) []huh.Option[string] {
	options := make([]huh.Option[string], 0, len(authorizedKeys))
	for _, authorizedKey := range authorizedKeys {
		label := authorizedKey
		if publicKey, comment, _, _, err := ssh.ParseAuthorizedKey([]byte(authorizedKey)); err == nil {
			label = strings.TrimSpace(comment + "  " + ssh.FingerprintSHA256(publicKey))
		}
		options = append(options, huh.NewOption(label, authorizedKey))
	}
	return options
}

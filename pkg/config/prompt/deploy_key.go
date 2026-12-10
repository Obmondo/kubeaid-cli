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
	"strings"

	"github.com/charmbracelet/lipgloss"
	"golang.org/x/crypto/ssh"

	repourl "github.com/Obmondo/kubeaid-cli/pkg/repository/url"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/ui"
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
func keysToAdd(cfg *PromptedConfig) []newDeployKey {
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

	for _, authorizedKey := range agentPublicKeys() {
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
	keysLinkStyle    = lipgloss.NewStyle().Foreground(ui.LinkColour).Underline(true)
	keysNameStyle    = lipgloss.NewStyle().Bold(true).Foreground(ui.Success)
	keysWriteOnStyle = lipgloss.NewStyle().Bold(true).Foreground(ui.WarningColour)
	keysHintStyle    = lipgloss.NewStyle().Faint(true)
)

// repoDisplayName is owner/repo, or the URL as given when it doesn't parse.
func repoDisplayName(repoURL string) string {
	if parsed, err := repourl.Parse(repoURL); err == nil {
		return parsed.Owner + "/" + parsed.Repository
	}
	return repoURL
}

// deployKeysStep is the next step that adds the keys to the repo: the deploy key page, each key, and
// the gh commands for the ones with a .pub file. nil when there's no key to add. The keys sit
// unstyled at column 0, so a triple-click copies exactly one.
func deployKeysStep(repoURL string, keys []newDeployKey) *ui.Step {
	if len(keys) == 0 {
		return nil
	}
	repoName := repoDisplayName(repoURL)
	parsed, err := repourl.Parse(repoURL)
	onGitHub := err == nil && parsed.Host == "github.com"

	step := &ui.Step{Text: "Add the deploy keys to " + repoName + ". Skip any you've already added."}
	if len(keys) == 1 {
		step.Text = "Add the deploy key to " + repoName + ", unless you've already added it."
	}
	if onGitHub {
		step.Body = append(step.Body, "     "+keysLinkStyle.Render(deployKeySettingsURL(repoURL)))
	} else {
		step.Body = append(step.Body, keysHintStyle.Render("     In the repo's deploy key settings."))
	}

	for _, key := range keys {
		writeAccess := keysHintStyle.Render("write access: off")
		if key.write {
			writeAccess = keysWriteOnStyle.Render("write access: ON")
		}
		step.Body = append(step.Body, "", "     "+keysNameStyle.Render(key.name)+"   "+writeAccess, key.authorizedKey)
	}

	if onGitHub {
		for _, key := range keys {
			if key.pubFile == "" {
				continue
			}
			command := fmt.Sprintf("gh repo deploy-key add %s -R %s -t %s", shellPath(key.pubFile), repoName, key.name)
			if key.write {
				command += " --allow-write"
			}
			step.Commands = append(step.Commands, command)
		}
		switch len(step.Commands) {
		case 0:
		case 1:
			step.Body = append(step.Body, "", keysHintStyle.Render("     Or add it with the GitHub CLI:"))
		default:
			step.Body = append(step.Body, "", keysHintStyle.Render("     Or add them with the GitHub CLI:"))
		}
	}

	agentKeys := 0
	for _, key := range keys {
		if key.agent {
			agentKeys++
		}
	}
	if agentKeys > 0 {
		note := "The push key is in your SSH agent."
		if agentKeys > 1 {
			note = "The push keys are the ones in your SSH agent: add only the one you push with."
		}
		step.Notes = append(step.Notes, note+" If it's already on your account, skip it:",
			"it can push already, and the server won't take the same key twice.")
	}
	return step
}

func agentPublicKeys() []string {
	out, err := exec.Command("ssh-add", "-L").Output()
	if err != nil {
		return nil
	}
	return strings.Split(strings.TrimSpace(string(out)), "\n")
}

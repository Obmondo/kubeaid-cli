// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package prompt

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"golang.org/x/crypto/ssh"

	configpkg "github.com/Obmondo/clusteraid/pkg/config"
	repourl "github.com/Obmondo/clusteraid/pkg/repository/url"
	"github.com/Obmondo/clusteraid/pkg/utils/ui"
)

const (
	keyCreate   = "create"
	keyExisting = "existing"
	keyAgent    = "agent"
)

var (
	errKeyHasPassphrase  = errors.New("this key has a passphrase, which clusteraid can't ask for")
	errOldKeyFormat      = errors.New("this key is in the old PEM format, which clusteraid doesn't read")
	errRepoURLNotKeyPath = errors.New("this is a repository URL: enter the path to a private key file, like ~/.ssh/kubeaid-argocd")
	errSameKey           = errors.New("this is the ArgoCD key: ArgoCD's key goes into the cluster and must be read-only, so push with another key")
	// errKeyNotWritten means the answers are fine but the key file couldn't be written, so the step can ask again.
	errKeyNotWritten = errors.New("couldn't create the key")
)

// Matches git@host:owner/repo and scheme://... URLs.
var repoURLPattern = regexp.MustCompile(`^([\w.-]+@[\w.-]+:|\w+://)`)

// sshRepoURL turns a github.com address copied from the browser, like https://github.com/you/repo,
// into the SSH URL clusteraid and ArgoCD reach the repo with. Anything else comes back as typed: a
// self-hosted server's SSH port can't be told from its web address, and GitLab's subgroups don't
// fit owner/repo.
func sshRepoURL(repoURL string) string {
	repoURL = strings.TrimSpace(repoURL)
	if !repourl.UsingHTTPBasedProtocol(repoURL) {
		return repoURL
	}
	if parsed, ok := gitHubRepo(repoURL); ok {
		return "git@github.com:" + parsed.Owner + "/" + parsed.Repository + ".git"
	}
	return repoURL
}

func validateKubeaidConfigRepoURL(repoURL string) error {
	repoURL = sshRepoURL(repoURL)
	if err := sshGitURL(repoURL); err != nil {
		return err
	}
	if _, err := repourl.Parse(repoURL); err != nil {
		return fmt.Errorf("not a repository URL: %w", err)
	}
	return nil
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

// gitHubRepo parses repoURL, and is false when the repo isn't on github.com.
func gitHubRepo(repoURL string) (*repourl.Parsed, bool) {
	parsed, err := repourl.Parse(repoURL)
	return parsed, err == nil && parsed.Host == "github.com"
}

func deployKeySettingsURL(repoURL string) string {
	parsed, ok := gitHubRepo(repoURL)
	if !ok {
		return ""
	}
	return fmt.Sprintf("https://github.com/%s/%s/settings/keys/new", parsed.Owner, parsed.Repository)
}

// newRepoURL is GitHub's new repository page with the owner and name filled in, "" off GitHub.
func newRepoURL(repoURL string) string {
	parsed, ok := gitHubRepo(repoURL)
	if !ok {
		return ""
	}
	query := url.Values{"owner": {parsed.Owner}, "name": {parsed.Repository}, "visibility": {"private"}}
	return "https://github.com/new?" + query.Encode()
}

type newDeployKey struct {
	name          string
	authorizedKey string
	write         bool
	agent         bool
}

// keysToAdd lists the keys that go on the repo. It reads them from the config, so a resumed or re-run
// prompt lists them too. With the SSH agent, it's every key the agent holds.
func keysToAdd(cfg *PromptedConfig) []newDeployKey {
	var keys []newDeployKey
	argoCDTitle := configpkg.DeployKeyTitle(cfg.KubeaidConfigDeployKeyPath, cfg.ClusterName, "argocd")
	if key, ok := keyFromFile(cfg.KubeaidConfigDeployKeyPath, argoCDTitle, false); ok {
		keys = append(keys, key)
	}
	pushTitle := configpkg.DeployKeyTitle(cfg.SSHKeyPath, cfg.ClusterName, "push")
	if key, ok := keyFromFile(cfg.SSHKeyPath, pushTitle, true); ok && !cfg.UseSSHAgent {
		keys = append(keys, key)
	}
	if !cfg.UseSSHAgent {
		return keys
	}

	for _, authorizedKey := range agentPublicKeys() {
		keys = append(keys, newDeployKey{
			name: configpkg.ClusterKeyName(cfg.ClusterName, "push"), authorizedKey: authorizedKey, write: true, agent: true,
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

	return newDeployKey{
		name:          name,
		authorizedKey: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))) + " " + name,
		write:         write,
	}, true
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

// deployKeyHowTo is where a host keeps a repo's deploy keys, and what it calls the write access box.
type deployKeyHowTo struct {
	steps      []string
	writeLabel string
}

func deployKeyHowToFor(repoURL string) deployKeyHowTo {
	parsed, err := repourl.Parse(repoURL)
	host := ""
	if err == nil {
		host = parsed.Host
	}
	switch host {
	case "github.com":
		return deployKeyHowTo{
			steps: []string{
				"Open the repo's deploy keys:",
				"     " + keysLinkStyle.Render(deployKeySettingsURL(repoURL)),
				"     For each key below: paste its title and key, tick Allow write access only where it says yes,",
				"     and click Add key.",
				keysHintStyle.Render("     No repo yet? Create it first, empty and private:"),
				"     " + keysLinkStyle.Render(newRepoURL(repoURL)),
			},
			writeLabel: "Allow write access",
		}
	case "gitlab.com":
		return deployKeyHowTo{
			steps: []string{
				"In the project, open Settings → Repository → Deploy keys → Add new key.",
				"     For each key below, paste its title and key, tick Grant write permissions to this key only",
				"     where it says yes, then click Add key. Create the project first if it doesn't exist.",
			},
			writeLabel: "Grant write permissions",
		}
	default:
		return deployKeyHowTo{
			steps: []string{
				"In the repo's settings, open its deploy keys:",
				"       Gitea, Forgejo:  Settings → Deploy Keys → Add Deploy Key",
				"       GitLab:          Settings → Repository → Deploy keys → Add new key",
				"     For each key below, paste its title and key, and allow write access only where it says yes.",
				keysHintStyle.Render("     Create the repo first if it doesn't exist."),
			},
			writeLabel: "Write access",
		}
	}
}

// deployKeysStep is the next step that adds the keys to the repo by hand: where, how, and each key.
// nil when there's no key to add. The keys sit unstyled at column 0, so a triple-click copies exactly
// one.
func deployKeysStep(repoURL string, keys []newDeployKey) *ui.Step {
	if len(keys) == 0 {
		return nil
	}
	repoName := repoDisplayName(repoURL)
	howTo := deployKeyHowToFor(repoURL)

	step := &ui.Step{Text: "Add the deploy keys to " + repoName + ". Skip any you've already added."}
	if len(keys) == 1 {
		step.Text = "Add the deploy key to " + repoName + ", unless you've already added it."
	}
	step.Body = append(step.Body, "     "+howTo.steps[0])
	step.Body = append(step.Body, howTo.steps[1:]...)

	width := 0
	for _, key := range keys {
		width = max(width, len(key.name))
	}
	for _, key := range keys {
		writeAccess := keysHintStyle.Render(howTo.writeLabel + ": no")
		if key.write {
			writeAccess = howTo.writeLabel + ": " + keysWriteOnStyle.Render("yes")
		}
		title := keysHintStyle.Render("Title: ") + keysNameStyle.Render(fmt.Sprintf("%-*s", width, key.name))
		step.Body = append(step.Body, "", "     "+title+"   "+writeAccess, key.authorizedKey)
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

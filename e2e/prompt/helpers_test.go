// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package prompt_test

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

var (
	binaryPath string
	buildOnce  sync.Once
	buildErr   error
)

// buildTestBinary compiles the test harness binary once per test run.
func buildTestBinary(t *testing.T) string {
	t.Helper()

	buildOnce.Do(func() {
		binaryPath = filepath.Join(os.TempDir(), "clusteraid-testcmd")
		//nolint:gosec // test-only build with a fixed binary path.
		cmd := exec.Command("go", "build", "-o", binaryPath, "./e2e/prompt/promptrunner")
		cmd.Dir = repoRoot(t)
		out, err := cmd.CombinedOutput()
		if err != nil {
			buildErr = fmt.Errorf("build failed: %s\n%s", err, out)
		}
	})

	require.NoError(t, buildErr, "test binary build must succeed")
	return binaryPath
}

// repoRoot returns the repository root directory.
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	require.NoError(t, err)
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("could not find repo root (go.mod)")
		}
		dir = parent
	}
}

// setupDummySSHKey copies the pre-generated dummy PEM key to a temp directory
// and returns its absolute path.
func setupDummySSHKey(t *testing.T) string {
	t.Helper()
	root := repoRoot(t)
	src := filepath.Join(root, "e2e", "prompt", "testdata", "dummy_key.pem")
	data, err := os.ReadFile(src)
	require.NoError(t, err, "dummy key must exist at %s", src)

	dst := filepath.Join(t.TempDir(), "dummy_key.pem")
	require.NoError(t, os.WriteFile(dst, data, 0o600)) //nolint:gosec // dst is under t.TempDir().
	return dst
}

// setupPushKey writes a new ed25519 key, so a flow never pushes with the ArgoCD key.
func setupPushKey(t *testing.T) string {
	t.Helper()
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	block, err := ssh.MarshalPrivateKey(privateKey, "e2e-push")
	require.NoError(t, err)

	dst := filepath.Join(t.TempDir(), "push_key")
	require.NoError(t, os.WriteFile(dst, pem.EncodeToMemory(block), 0o600))
	return dst
}

// setupAzureSelfManagedKeys generates the two RSA artifacts the Azure
// self-managed prompt validates : a VM SSH public key (Azure only accepts
// RSA) and a workload-identity OIDC signing key pair (private + .pub).
// Returns the public-key path and the OIDC private-key path.
func setupAzureSelfManagedKeys(t *testing.T) (sshPubPath, oidcKeyPath string) {
	t.Helper()
	dir := t.TempDir()

	writeRSAPair := func(base string) (privPath, pubPath string) {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		require.NoError(t, err)

		privPath = filepath.Join(dir, base)
		privPEM := pem.EncodeToMemory(&pem.Block{
			Type:  "RSA PRIVATE KEY",
			Bytes: x509.MarshalPKCS1PrivateKey(key),
		})
		require.NoError(t, os.WriteFile(privPath, privPEM, 0o600))

		sshPub, err := ssh.NewPublicKey(&key.PublicKey)
		require.NoError(t, err)
		pubPath = privPath + ".pub"
		require.NoError(t, os.WriteFile(pubPath, ssh.MarshalAuthorizedKey(sshPub), 0o600))
		return privPath, pubPath
	}

	_, sshPubPath = writeRSAPair("vm_login_rsa")
	oidcKeyPath, _ = writeRSAPair("azure-oidc-issuer")
	return sshPubPath, oidcKeyPath
}

func setupDummyCert(t *testing.T) string {
	t.Helper()
	root := repoRoot(t)
	src := filepath.Join(root, "e2e", "compose", "configs", "certs", "gitea", "gitea.crt")
	data, err := os.ReadFile(src)
	require.NoError(t, err, "dummy cert must exist at %s", src)

	dst := filepath.Join(t.TempDir(), "client.crt")
	require.NoError(t, os.WriteFile(dst, data, 0o600)) //nolint:gosec // dst is under t.TempDir().
	return dst
}

func setupDummyTLSKey(t *testing.T) string {
	t.Helper()
	root := repoRoot(t)
	src := filepath.Join(root, "e2e", "compose", "configs", "certs", "gitea", "gitea.key")
	data, err := os.ReadFile(src)
	require.NoError(t, err, "dummy TLS key must exist at %s", src)

	dst := filepath.Join(t.TempDir(), "client.key")
	require.NoError(t, os.WriteFile(dst, data, 0o600)) //nolint:gosec // dst is under t.TempDir().
	return dst
}

// console wraps a PTY for driving interactive prompts in tests.
type console struct {
	t    *testing.T
	ptmx *os.File
	buf  bytes.Buffer
	mu   sync.Mutex
	done chan struct{}
}

// newConsole starts the binary under a PTY and returns the console for driving prompts.
func newConsole(t *testing.T, binary, outputDir string, extraEnv ...string) (*console, *exec.Cmd) {
	t.Helper()

	cmd := exec.Command(binary, outputDir) //nolint:gosec // test-only fixed binary path.

	// Strip SSH_AUTH_SOCK so the prompt doesn't auto-pick the YubiKey flow,
	// and point HOME at a scratch dir so ~/.aws and ~/.ssh lookups come up
	// empty. XDG_CONFIG_HOME goes too, or the fake GitHub token would
	// replace the real one there.
	env := filterEnv(os.Environ(), "SSH_AUTH_SOCK", "HOME", "XDG_CONFIG_HOME")
	cmd.Env = append(append(env, "HOME="+t.TempDir()), extraEnv...)

	ptmx, err := pty.Start(cmd)
	require.NoError(t, err)

	// Bubbletea-based prompts (huh) skip rendering when the terminal size is
	// zero, which is the PTY default. Set a reasonable size so the UI renders.
	if err := pty.Setsize(ptmx, &pty.Winsize{Rows: 24, Cols: 120}); err != nil {
		t.Fatalf("setting pty size: %v", err)
	}

	c := &console{
		t:    t,
		ptmx: ptmx,
		done: make(chan struct{}),
	}

	// Read all output from the PTY into the buffer in the background.
	// Also respond to Device Status Report (DSR) queries (\x1b[6n)
	// that survey uses to detect cursor position.
	go func() {
		defer close(c.done)
		tmp := make([]byte, 4096)
		for {
			n, err := ptmx.Read(tmp)
			if n > 0 {
				chunk := tmp[:n]
				c.mu.Lock()
				c.buf.Write(chunk)
				c.mu.Unlock()

				// Respond to cursor position queries (DSR).
				// survey sends \x1b[6n and expects \x1b[<row>;<col>R.
				if bytes.Contains(chunk, []byte("\x1b[6n")) {
					_, _ = ptmx.Write([]byte("\x1b[1;1R"))
				}
			}
			if err != nil {
				return
			}
		}
	}()

	t.Cleanup(func() { _ = ptmx.Close() })
	return c, cmd
}

// Colour codes: lipgloss styles some text a rune at a time in a colour terminal, which splits the words.
var sgrPattern = regexp.MustCompile(`\x1b\[[0-9;:]*m`)

// output is what the binary printed so far, without colour codes.
func (c *console) output() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return sgrPattern.ReplaceAllString(c.buf.String(), "")
}

// expectString waits until the accumulated output contains the given substring.
func (c *console) expectString(s string) {
	c.t.Helper()
	deadline := time.After(30 * time.Second)
	for {
		if strings.Contains(c.output(), s) {
			return
		}
		select {
		case <-deadline:
			output := c.output()
			c.t.Fatalf("timed out waiting for %q\n\naccumulated output:\n%s", s, output)
		case <-time.After(50 * time.Millisecond):
			// poll again
		}
	}
}

// expectAnyString waits until output contains any provided substring and
// returns the first matched value.
func (c *console) expectAnyString(values ...string) string {
	c.t.Helper()
	deadline := time.After(30 * time.Second)
	for {
		out := c.output()
		for _, v := range values {
			if strings.Contains(out, v) {
				return v
			}
		}

		select {
		case <-deadline:
			c.t.Fatalf("timed out waiting for one of %q\n\naccumulated output:\n%s", values, out)
		case <-time.After(50 * time.Millisecond):
			// poll again
		}
	}
}

// send writes raw bytes to the PTY.
func (c *console) send(s string) {
	c.t.Helper()
	_, err := io.WriteString(c.ptmx, s)
	require.NoError(c.t, err)
}

// sendLine writes text followed by a newline to the PTY. A leading Ctrl+U
// clears any pre-filled default in huh's text inputs so the sent value
// replaces the default rather than appending to it.
func (c *console) sendLine(s string) {
	c.t.Helper()
	c.send("\x15" + s + "\r")
	time.Sleep(200 * time.Millisecond) // let grouped forms move focus after text submission
}

// selectOption sends N down-arrow keystrokes then enter.
func (c *console) selectOption(index int) {
	c.t.Helper()
	for range index {
		c.send("\x1b[B")
		time.Sleep(50 * time.Millisecond) // let the prompt process the keystroke
	}
	time.Sleep(100 * time.Millisecond)
	c.send("\r")
	time.Sleep(200 * time.Millisecond) // let grouped forms move focus after select submission
}

// acceptDefault sends enter to accept the default value (pre-filled in huh).
func (c *console) acceptDefault() {
	c.t.Helper()
	c.send("\r")
	time.Sleep(100 * time.Millisecond) // let grouped forms advance before the next scripted input
}

// abort presses Ctrl+C once the form reads keys; before that, the terminal sends SIGINT instead.
func (c *console) abort() {
	c.t.Helper()
	time.Sleep(300 * time.Millisecond)
	c.send("\x03")
}

// filterEnv removes any of the named variables from the environment slice.
func filterEnv(env []string, names ...string) []string {
	prefixes := make([]string, len(names))
	for i, n := range names {
		prefixes[i] = n + "="
	}
	filtered := make([]string, 0, len(env))
	for _, e := range env {
		keep := true
		for _, p := range prefixes {
			if strings.HasPrefix(e, p) {
				keep = false
				break
			}
		}
		if keep {
			filtered = append(filtered, e)
		}
	}
	return filtered
}

// readGeneratedFile reads a file from the output directory.
func readGeneratedFile(t *testing.T, outputDir, filename string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(outputDir, filename))
	require.NoError(t, err, "generated %s must exist", filename)
	return string(data)
}

// localK0sOffered says whether the provider question offers local-k0s, which runs on Linux only.
func localK0sOffered() bool {
	return runtime.GOOS == "linux"
}

// bareMetalOption is bare-metal's index in the provider question : local-k0s may come before it.
func bareMetalOption() int {
	if localK0sOffered() {
		return 6
	}
	return 5
}

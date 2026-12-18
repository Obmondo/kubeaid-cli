// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

// Package githubapp logs in to github.com as the clusteraid GitHub App, then adds deploy keys and
// opens and merges pull requests with the user's token. See docs/architecture/github-app-login.md.
package githubapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/charmbracelet/lipgloss"
	"github.com/pkg/browser"
	"golang.org/x/oauth2"
	"golang.org/x/term"

	"github.com/Obmondo/clusteraid/pkg/utils/progress"
	"github.com/Obmondo/clusteraid/pkg/utils/ui"
)

// Release builds set these with -ldflags -X. A build without ClientID never logs in, and every
// caller falls back to the manual steps. There's no client secret: the device code doesn't need one.
var (
	ClientID string
	AppSlug  = "clusteraid"
)

var (
	// ErrNotConfigured means the build has no client ID, so the caller falls back to the manual steps.
	ErrNotConfigured = errors.New("this clusteraid build has no GitHub App")
	// ErrNoLogin means a GitHub login failed or was skipped earlier in this run. clusteraid doesn't
	// ask again, and the caller falls back to the manual steps without a second warning.
	ErrNoLogin = errors.New("no GitHub login in this run")
)

// The browser's own output, like Chrome's "Opening in existing browser session.", would land in the
// terminal under a box and throw off its erase. nil is /dev/null: an io.Writer would make exec
// create a pipe, and a browser the opener starts keeps it open until it exits.
func init() {
	browser.Stdout, browser.Stderr = nil, nil
}

// openURL opens url without waiting: xdg-open can run as long as the browser it starts.
func openURL(url string) error {
	go func() { _ = browser.OpenURL(url) }()
	return nil
}

// terminalHere is true when someone can read the login code and answer it.
func terminalHere() bool {
	return term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stderr.Fd())) //nolint:gosec // G115: file descriptors fit an int.
}

// webURL is GitHub's web address. The e2e tests point it, and apiBaseURL, at a fake GitHub with
// -ldflags -X; the unit tests swap the rest.
var (
	webURL      = "https://github.com"
	openBrowser = openURL
	tokenFile   = defaultTokenFile
	hasTerminal = terminalHere
)

var (
	tokenMu sync.Mutex
	current *oauth2.Token
	// noLogin is set when a login fails or Ctrl+C skips it, so one run asks once.
	noLogin bool
)

// oauthConfig reads webURL when it's called: an endpoint built at init time could be folded into the
// binary before -X sets webURL.
func oauthConfig() *oauth2.Config {
	return &oauth2.Config{
		ClientID: ClientID,
		Endpoint: oauth2.Endpoint{
			TokenURL:      webURL + "/login/oauth/access_token",
			DeviceAuthURL: webURL + "/login/device/code",
			AuthStyle:     oauth2.AuthStyleInParams,
		},
	}
}

// Token returns the saved token, or logs in when there's none or GitHub no longer takes it. The app
// has user token expiry off, since refreshing a token needs the client secret.
func Token(ctx context.Context) (string, error) {
	if ClientID == "" {
		return "", ErrNotConfigured
	}
	tokenMu.Lock()
	defer tokenMu.Unlock()
	if noLogin {
		return "", ErrNoLogin
	}

	if current == nil {
		current = loadToken()
	}
	if current != nil {
		fresh, err := oauthConfig().TokenSource(ctx, current).Token()
		if err == nil {
			if fresh.AccessToken != current.AccessToken {
				current = fresh
				saveToken(ctx, fresh)
			}
			return fresh.AccessToken, nil
		}
		slog.InfoContext(ctx, "Saved GitHub login no longer works, logging in again", slog.Any("error", err))
	}

	// Without a terminal, like in CI, nobody can enter the code: the run goes on with the manual steps.
	if !hasTerminal() {
		noLogin = true
		return "", fmt.Errorf("%w: no terminal to log in on", ErrNoLogin)
	}

	// Ctrl+C during the login skips GitHub for this run, so a command without its own Ctrl+C handling,
	// like bootstrap, goes on with the manual steps instead of ending.
	loginCtx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	fresh, err := deviceLogin(loginCtx)
	if err != nil {
		noLogin = true
		if loginCtx.Err() != nil && ctx.Err() == nil {
			return "", fmt.Errorf("%w: skipped", ErrNoLogin)
		}
		return "", err
	}
	current = fresh
	saveToken(ctx, fresh)
	return fresh.AccessToken, nil
}

// forgetToken drops a token GitHub refused, so the next Token call logs in again.
func forgetToken() {
	tokenMu.Lock()
	defer tokenMu.Unlock()
	current = nil
	if path, err := tokenFile(); err == nil {
		_ = os.Remove(path)
	}
}

// browserHere is true when a browser opened here is one the user can see: not over SSH, and on Linux,
// with a desktop to open it in. Without one, xdg-open falls back to a text browser in this very
// terminal.
func browserHere() bool {
	if os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != "" {
		return false
	}
	if runtime.GOOS == "linux" {
		return os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != ""
	}
	return true
}

// deviceLogin is the only login: the user enters a short code on GitHub. It needs no client secret
// and no listener here, so it works the same on a laptop, over SSH and in a container.
func deviceLogin(ctx context.Context) (*oauth2.Token, error) {
	cfg := oauthConfig()
	device, err := cfg.DeviceAuth(ctx)
	if err != nil {
		return nil, fmt.Errorf("asking GitHub for a login code: %w", err)
	}

	var token *oauth2.Token
	err = withBox(ctx, ActionBox("Log in to GitHub", device.VerificationURI,
		"Open the link below on any machine and enter the code "+titleStyle.Render(device.UserCode),
		"",
		hintStyle.Render("clusteraid needs this to add deploy keys and open pull requests.  •  Ctrl+C to stop"),
	), "Logged in to GitHub", func(ctx context.Context) error {
		OpenInBrowser(device.VerificationURI)
		token, err = cfg.DeviceAccessToken(ctx, device)
		return err
	})
	return token, err
}

// withBox shows the box while wait runs, with the progress bar paused. When wait succeeds, the box
// goes and done takes its place as a ✓ line. On failure the box stays, for context.
func withBox(ctx context.Context, box, done string, wait func(context.Context) error) error {
	bar := progress.FromCtx(ctx)
	bar.PauseForInput()
	defer bar.Resume()

	block := box + "\n"
	fmt.Fprint(os.Stderr, block)
	if err := wait(ctx); err != nil {
		return err
	}
	progress.EraseBlock(block)
	fmt.Fprintln(os.Stderr, "  "+doneStyle.Render("✓")+" "+done)
	return nil
}

var (
	doneStyle  = lipgloss.NewStyle().Foreground(ui.Success)
	titleStyle = lipgloss.NewStyle().Bold(true)
	hintStyle  = lipgloss.NewStyle().Faint(true)
	linkStyle  = lipgloss.NewStyle().Foreground(ui.LinkColour).Underline(true)
)

// ActionBox says what to do in a box, with the link on its own line under it. The box wraps to the
// terminal, and a wrapped link no longer opens on click.
func ActionBox(title, link string, lines ...string) string {
	return ActionBoxLinks(title, []string{link}, lines...)
}

// ActionBoxLinks is ActionBox with several links, each on its own line under the box, numbered when
// there's more than one.
func ActionBoxLinks(title string, links []string, lines ...string) string {
	box := ui.RenderBox(titleStyle.Render(title), ui.Accent, lines...)
	for i, link := range links {
		prefix := ""
		if len(links) > 1 {
			prefix = fmt.Sprintf("%d. ", i+1)
		}
		box += "\n" + prefix + linkStyle.Render(link)
	}
	return box
}

func defaultTokenFile() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "clusteraid", "github-token.json"), nil
}

// ponytail: token in a 0600 file like gh's hosts.yml fallback; move it to the OS keyring if a user asks.
func loadToken() *oauth2.Token {
	path, err := tokenFile()
	if err != nil {
		return nil
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var token oauth2.Token
	if json.Unmarshal(content, &token) != nil || token.AccessToken == "" {
		return nil
	}
	return &token
}

// saveToken only logs a failure: the login still works for this run.
func saveToken(ctx context.Context, token *oauth2.Token) {
	if err := writeToken(token); err != nil {
		slog.WarnContext(ctx, "Couldn't save the GitHub login, the next run asks again", slog.Any("error", err))
	}
}

func writeToken(token *oauth2.Token) error {
	path, err := tokenFile()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	content, err := json.Marshal(token) //nolint:gosec // G117: storing the token is the point, in a 0600 file.
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, content, 0o600); err != nil {
		return err
	}
	// WriteFile sets the mode only on a file it creates: an older one could be readable by others.
	return os.Chmod(path, 0o600)
}

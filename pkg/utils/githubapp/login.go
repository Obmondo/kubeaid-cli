// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

// Package githubapp logs in to github.com as the clusteraid GitHub App, then adds deploy keys and
// opens and merges pull requests with the user's token. See docs/architecture/github-app-login.md.
package githubapp

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/pkg/browser"
	"golang.org/x/oauth2"

	"github.com/Obmondo/clusteraid/pkg/utils/progress"
	"github.com/Obmondo/clusteraid/pkg/utils/ui"
)

// Release builds set these with -ldflags -X. A build without ClientID never logs in, and every
// caller falls back to the manual steps.
var (
	ClientID     string
	ClientSecret string
	AppSlug      = "clusteraid"
)

var (
	// ErrNotConfigured means the build has no client ID, so the caller falls back to the manual steps.
	ErrNotConfigured = errors.New("this clusteraid build has no GitHub App")
	// ErrNoLogin means a GitHub login failed or was skipped earlier in this run. clusteraid doesn't
	// ask again, and the caller falls back to the manual steps without a second warning.
	ErrNoLogin = errors.New("no GitHub login in this run")
)

// The browser's own output, like Chrome's "Opening in existing browser session.", would land in the
// terminal under a box and throw off its erase.
func init() {
	browser.Stdout, browser.Stderr = io.Discard, io.Discard
}

const loginTimeout = 5 * time.Minute

// webURL is GitHub's web address. The e2e tests point it, and apiBaseURL, at a fake GitHub with
// -ldflags -X; the unit tests swap the rest.
var (
	webURL      = "https://github.com"
	openBrowser = browser.OpenURL
	tokenFile   = defaultTokenFile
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
		ClientID:     ClientID,
		ClientSecret: ClientSecret,
		Endpoint: oauth2.Endpoint{
			AuthURL:       webURL + "/login/oauth/authorize",
			TokenURL:      webURL + "/login/oauth/access_token",
			DeviceAuthURL: webURL + "/login/device/code",
			AuthStyle:     oauth2.AuthStyleInParams,
		},
	}
}

// Token returns the saved token, refreshed when it has expired, or logs in when there's none.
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

	// Ctrl+C during the login skips GitHub for this run, so a command without its own Ctrl+C handling,
	// like bootstrap, goes on with the manual steps instead of ending.
	loginCtx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	fresh, err := login(loginCtx)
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

func login(ctx context.Context) (*oauth2.Token, error) {
	// GitHub's code exchange needs the client secret. The device code needs neither it nor a listener.
	if ClientSecret == "" || !browserHere() {
		return deviceLogin(ctx)
	}
	token, err := browserLogin(ctx)
	if errors.Is(err, errNoBrowser) {
		slog.InfoContext(ctx, "Using the device code instead", slog.Any("error", err))
		return deviceLogin(ctx)
	}
	return token, err
}

// browserHere is true when a browser opened here can reach our 127.0.0.1 listener: not over SSH, and
// on Linux, with a desktop to open it in. Without one, xdg-open falls back to a text browser in this
// very terminal.
func browserHere() bool {
	if os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != "" {
		return false
	}
	if runtime.GOOS == "linux" {
		return os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != ""
	}
	return true
}

type callbackResult struct {
	code string
	err  error
}

var errNoBrowser = errors.New("couldn't open a browser")

func browserLogin(ctx context.Context) (*oauth2.Token, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listening for GitHub's answer: %w", err)
	}

	cfg := oauthConfig()
	cfg.RedirectURL = "http://" + listener.Addr().String() + "/callback"
	state := rand.Text()
	verifier := oauth2.GenerateVerifier()
	authURL := cfg.AuthCodeURL(state, oauth2.S256ChallengeOption(verifier))

	results := make(chan callbackResult, 1)
	server := &http.Server{
		ReadHeaderTimeout: 10 * time.Second,
		Handler:           callbackHandler(state, results),
	}
	go func() { _ = server.Serve(listener) }()
	defer func() { _ = server.Close() }()

	if err := openBrowser(authURL); err != nil {
		return nil, fmt.Errorf("%w: %w", errNoBrowser, err)
	}

	var token *oauth2.Token
	err = withBox(ctx, ActionBox("Log in to GitHub", authURL,
		"Approve clusteraid in your browser, so it can add deploy keys and open pull requests.",
		"",
		hintStyle.Render("No browser window? Open the link below.  •  Ctrl+C to stop"),
	), "Logged in to GitHub", func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, loginTimeout)
		defer cancel()
		select {
		case result := <-results:
			if result.err != nil {
				return result.err
			}
			var err error
			token, err = cfg.Exchange(ctx, result.code, oauth2.VerifierOption(verifier))
			return err
		case <-ctx.Done():
			return fmt.Errorf("nobody logged in to GitHub within %s: %w", loginTimeout, ctx.Err())
		}
	})
	return token, err
}

// callbackHandler takes the first answer whose state matches, and ignores the rest.
func callbackHandler(state string, results chan<- callbackResult) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if r.URL.Path != "/callback" || query.Get("state") != state {
			http.NotFound(w, r)
			return
		}

		result := callbackResult{code: query.Get("code")}
		message := "clusteraid is logged in to GitHub. You can close this tab."
		if refusal := query.Get("error"); refusal != "" || result.code == "" {
			result.err = fmt.Errorf("GitHub didn't log in clusteraid: %s %s", refusal, query.Get("error_description"))
			message = "GitHub didn't log in clusteraid. Go back to the terminal."
		}
		_, _ = io.WriteString(w, message+"\n")

		select {
		case results <- result:
		default:
		}
	})
}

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

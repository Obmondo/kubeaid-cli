// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package progress

import (
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"
	"github.com/schollz/progressbar/v3"
	"golang.org/x/crypto/ssh/agent"

	"github.com/Obmondo/clusteraid/pkg/constants"
	"github.com/Obmondo/clusteraid/pkg/utils/ui"
)

// pausableWriter wraps an io.Writer with a runtime mute switch. While
// muted, Write calls report success but discard the bytes — used to
// silence the progressbar's auto-render goroutine during interactive
// prompts so the spinner doesn't overwrite the prompt line.
type pausableWriter struct {
	inner  io.Writer
	paused atomic.Bool
}

func (w *pausableWriter) Write(p []byte) (int, error) {
	if w.paused.Load() {
		return len(p), nil
	}
	return w.inner.Write(p)
}

const (
	yubikeyTouchActivePrefix = "👉 Tap YubiKey to "

	// majorStepGlyph is the section marker for a major-step header.
	// Filled circle reads as "section bullet" rather than "completed
	// outcome" — the major step is the container, individual ✓
	// substeps inside are the outcomes.
	majorStepGlyph = "● "

	// substepIndent is what each substep line is prefixed with: two
	// spaces so the substeps sit visually under the major-step
	// header, then a "✓ " glyph so completed substeps read as work
	// items checked off.
	substepIndent = "  "
	substepGlyph  = "✓ "

	// inProgressGlyph fronts a transient "  ↻ <text>" sub-step that
	// names a long-running step while it's actually running, then
	// gets erased by the release closure once the work completes
	// (replaced with a permanent "✓ <text>" via Substep). Different
	// glyph from substepGlyph so the operator doesn't misread the
	// transient row as finished work.
	inProgressGlyph = "↻ "

	// A finished substep that took at least this long shows its duration.
	slowSubstepThreshold = 10 * time.Second
)

// completedSubstepStyle dims completed substep rows so the operator's
// eye lands on the spinner / next active block, not on the audit-trail
// list of finished work. Only their tick is coloured, green for done.
var (
	completedSubstepStyle = lipgloss.NewStyle().Faint(true)
	substepTickStyle      = lipgloss.NewStyle().Foreground(ui.Success)
)

// majorStepHeaderStyle bolds the "● <step>" header so each section
// transition reads loud and clear in the transcript. Its "● [1/3]" is
// in the accent colour, like the step numbers everywhere else.
var (
	majorStepHeaderStyle = lipgloss.NewStyle().Bold(true)
	majorStepNumberStyle = lipgloss.NewStyle().Bold(true).Foreground(ui.Accent)
)

// renderStepHeader colours the "● [1/3] " ahead of description, and bolds description.
func renderStepHeader(header, description string) string {
	prefix := strings.TrimSuffix(header, description)
	return majorStepNumberStyle.Render(prefix) + majorStepHeaderStyle.Render(description) + "\n" +
		strings.Repeat("─", utf8.RuneCountInString(header))
}

// StepHeader is a major step's header and the rule under it, as bootstrap prints them:
// "● [2/5] <title>", "● [2] <title>" when the total isn't known yet, or "● <title>" when step is 0
// too. config generate uses it too, so both look alike.
func StepHeader(step, total int, title string) string {
	header := majorStepGlyph + title
	switch {
	case total > 0:
		header = fmt.Sprintf("%s[%d/%d] %s", majorStepGlyph, step, total, title)
	case step > 0:
		header = fmt.Sprintf("%s[%d] %s", majorStepGlyph, step, title)
	}
	return renderStepHeader(header, title)
}

// Bar is a section-style progress logger. The transcript reads as:
//
//	● [1/5] Provisioning Hetzner infrastructure
//	───────────────────────────────────────────
//	  ✓ Created Hetzner Network
//	  ✓ Registered HCloud SSH key
//	  ✓ Created control-plane Load Balancer (1m 4s)
//	⠴   [12s]
//
// Each major step opens a section: bold "● <step>" header on its own
// line, numbered once SetTotalSteps is called, then a horizontal rule the
// same width as the header. Substeps stream below in faint "  ✓ <work>"
// rows as they complete, with how long they took when that's 10s or more.
// The bar's spinner ticks on the line below the section, timing the
// current wait.
//
// A zero-value Bar{} (returned by FromCtx for contexts with no bar
// attached) is silently a no-op — every method nil-guards so test
// code and library callers don't have to care.
type Bar struct {
	bar         *progressbar.ProgressBar
	writer      *pausableWriter
	currentDesc string
	lastSubstep string

	// hasYubiKey is the cached "is a YubiKey-backed identity loaded
	// in the SSH agent" check, run once at New(). Gates
	// RequestYubiKeyTouch so a software-key-only agent (or no card
	// plugged in) doesn't trigger spurious touch sub-steps.
	hasYubiKey bool

	// currentStep and totalSteps number the major-step headers ("[2/4]").
	// Headers are numbered only after SetTotalSteps sets totalSteps.
	currentStep, totalSteps int

	// lastProgressAt is when the last header or substep was printed, so the
	// next substep can show how long it took.
	lastProgressAt time.Time

	// inputWaitStarted is when PauseForInput paused the bar, zero otherwise.
	inputWaitStarted time.Time

	finished bool
}

// New creates a spinner-style progress bar (unknown length) with
// the given header. The header is the whole-run label; it does NOT
// get a "✓" line of its own — the first Describe call starts the
// first real step.
func New(description string) *Bar {
	pw := &pausableWriter{inner: os.Stderr}
	bar := progressbar.NewOptions(-1,
		progressbar.OptionSetWriter(pw),
		progressbar.OptionSetDescription(description),
		progressbar.OptionSpinnerType(14),
		progressbar.OptionClearOnFinish(),
		// Clear the spinner with an erase-line code, not by writing spaces over it: the spaces
		// stay in the terminal and show up when the output is copied.
		progressbar.OptionUseANSICodes(true),
	)
	return &Bar{
		bar:        bar,
		writer:     pw,
		hasYubiKey: detectYubiKeyInAgent(),
	}
}

// Pause silences the bar's writes to stderr — including the spinner's
// 100ms auto-render goroutine inside progressbar/v3. Use around
// interactive stdin prompts so the spinner can't overwrite the prompt
// line via its `\r`-anchored re-render. Internal state (counters,
// elapsed time) keeps updating; only the visible output is suppressed.
//
// Pair with Resume. Calling Pause clears the spinner line via a direct
// stderr write so the prompt has a clean line to print into.
func (b *Bar) Pause() {
	if b == nil || b.writer == nil {
		return
	}
	b.writer.paused.Store(true)
	// Bar's own Clear would now be muted by the paused writer. Write
	// the clear-line + CR escape directly to the un-muted underlying
	// stderr so the spinner row is visibly cleared before the prompt
	// prints into it.
	_, _ = fmt.Fprint(b.writer.inner, "\033[2K\r")
}

// PauseForInput is Pause for a wait on the operator: a prompt, or a change
// they make by hand, like merging a PR. That time isn't bootstrap's, so
// Resume leaves it out of the next substep's duration and restarts the
// spinner's timer. Use plain Pause when the bar is paused for work, like
// KubeOne printing its own output.
func (b *Bar) PauseForInput() {
	if b == nil || b.writer == nil {
		return
	}
	b.Pause()
	b.inputWaitStarted = time.Now()
}

// Resume re-enables the bar's writes. The spinner re-appears on the
// next render (within ~100ms via the auto-tick goroutine, or sooner
// if a Substep/Describe call triggers a render).
func (b *Bar) Resume() {
	if b == nil || b.writer == nil {
		return
	}
	b.leaveOutInputWait()
	b.writer.paused.Store(false)
}

// leaveOutInputWait shifts the substep clock past a PauseForInput wait,
// and restarts the spinner's timer. The spinner isn't on screen while
// paused, so there's nothing to clear first.
func (b *Bar) leaveOutInputWait() {
	if b.inputWaitStarted.IsZero() {
		return
	}
	if !b.lastProgressAt.IsZero() {
		b.lastProgressAt = b.lastProgressAt.Add(time.Since(b.inputWaitStarted))
	}
	b.inputWaitStarted = time.Time{}

	if (b.bar != nil) && !b.finished {
		b.bar.Reset()
	}
}

// detectYubiKeyInAgent dials $SSH_AUTH_SOCK and returns true if any
// loaded identity is hardware-backed (see needsTouch). False when there's
// no agent, no identities, or only software-backed identities.
//
// Run once at Bar construction; the result is cached and re-used
// by every RequestYubiKeyTouch call to avoid hammering the agent.
func detectYubiKeyInAgent() bool {
	sock := os.Getenv(constants.EnvNameSSHAuthSock)
	if sock == "" {
		return false
	}
	conn, err := net.Dial("unix", sock) //nolint:gosec // G704: dialing the operator's own SSH agent socket from $SSH_AUTH_SOCK.
	if err != nil {
		return false
	}
	defer func() { _ = conn.Close() }()
	identities, err := agent.NewClient(conn).List()
	if err != nil {
		return false
	}
	for _, k := range identities {
		if needsTouch(k) {
			return true
		}
	}
	return false
}

// needsTouch spots keys on a hardware token: "cardno:" is how gpg-agent names an OpenPGP card key,
// and sk- key types are FIDO2 keys (ssh-keygen -t ed25519-sk).
func needsTouch(key *agent.Key) bool {
	return strings.Contains(key.Comment, "cardno:") || strings.HasPrefix(key.Format, "sk-")
}

// Describe opens a new major-step section. Prints a blank line (when
// transitioning from a previous section), the bold "● <step>" header,
// and a horizontal rule whose width matches the header text. Substeps
// that follow stream below in faint "  ✓ <work>" rows.
//
// Top-to-bottom the final transcript reads as:
//
//	● Provisioning Hetzner infrastructure
//	─────────────────────────────────────
//	  ✓ Created Hetzner Network
//	  ✓ Created NAT Gateway
//
//	● [2/5] Creating management cluster
//	───────────────────────────────────
//	  ✓ Cloned kubeaid-config repo
//	  ⠴   [12s]
//
// No-op for repeat Describe calls with the same description.
func (b *Bar) Describe(description string) {
	if b == nil || b.bar == nil {
		return
	}
	if description == b.currentDesc {
		return
	}

	b.clearAndRestartTimer()
	header := renderStepHeader(b.nextStepHeader(description), description)
	if b.currentDesc != "" {
		// Blank line between sections; the underline is the section's
		// own opener so we don't need a closing rule on the previous.
		header = "\n" + header
	}
	b.currentDesc = description
	b.lastSubstep = ""

	b.println(header)

	b.refreshCaption()
	b.lastProgressAt = time.Now()
	_ = b.bar.Add(1)
}

// SetTotalSteps numbers the major-step headers from here on, as
// "● [1/4] <step>". Call it before the first Describe.
func (b *Bar) SetTotalSteps(total int) {
	if b == nil {
		return
	}
	b.totalSteps = total
}

// nextStepHeader counts one more major step and returns its header. If a
// run has more steps than it planned, the total grows with it, so the
// header never reads like "[5/4]".
func (b *Bar) nextStepHeader(description string) string {
	if b.totalSteps == 0 {
		return majorStepGlyph + description
	}
	b.currentStep++
	b.totalSteps = max(b.totalSteps, b.currentStep)
	return fmt.Sprintf("%s[%d/%d] %s", majorStepGlyph, b.currentStep, b.totalSteps, description)
}

// clearAndRestartTimer clears the spinner line and restarts the spinner's
// timer, so "⠴ [3m12s]" shows how long the current wait has taken. The
// reset has to follow the clear: it forgets the spinner's line width, so a
// clear after it wouldn't erase a spinner that was still on screen.
func (b *Bar) clearAndRestartTimer() {
	_ = b.bar.Clear()
	if !b.finished {
		b.bar.Reset()
	}
}

// Println prints line above the spinner, which keeps running. One write clears the spinner's
// row and prints the line, so a render can't land in between. Without a bar, it prints to
// fallback.
func (b *Bar) Println(fallback io.Writer, line string) {
	if b == nil || b.writer == nil {
		_, _ = fmt.Fprintln(fallback, line)
		return
	}
	b.println(line)
}

// println clears the spinner's row and prints line, in one write to the terminal : the spinner's
// renders, also one write each, can't land in between and glue it to the line. It writes to the
// terminal the bar was made with, even while a tool's output is piped away from os.Stderr.
func (b *Bar) println(line string) {
	_, _ = fmt.Fprint(b.writer.inner, "\033[2K\r"+line+"\n")
}

// Caption shows text on the spinner's row, before its timer, like the step a tool is on. Empty
// clears it. Cut to the terminal's width, so the row never wraps.
func (b *Bar) Caption(text string) {
	if b == nil || b.bar == nil {
		return
	}
	b.bar.Describe(fitCaption(text, ui.TerminalWidth()))
}

// fitCaption cuts text to leave room on a width-wide row for the spinner and its timer.
func fitCaption(text string, width int) string {
	room := width - 16
	runes := []rune(text)
	if room < 10 || len(runes) <= room {
		return text
	}
	return string(runes[:room-1]) + "…"
}

// RestartTimer starts the spinner's timer over, so it times the work that starts now, like the
// phase a tool just began. Substep durations still measure from the last substep.
func (b *Bar) RestartTimer() {
	if b == nil || b.bar == nil || b.finished {
		return
	}
	b.bar.Reset()
}

// withDuration adds how long a substep took when that's long enough to
// matter, e.g. "Installed and configured ArgoCD (4m 12s)".
func withDuration(text string, took time.Duration) string {
	if took < slowSubstepThreshold {
		return text
	}
	return fmt.Sprintf("%s (%s)", text, FormatDuration(took))
}

// FormatDuration renders d as "1h 2m 3s", "2m 3s" or "3s".
func FormatDuration(d time.Duration) string {
	d = d.Round(time.Second)
	hours := d / time.Hour
	d -= hours * time.Hour
	minutes := d / time.Minute
	d -= minutes * time.Minute
	seconds := d / time.Second

	var b strings.Builder
	if hours > 0 {
		fmt.Fprintf(&b, "%dh ", hours)
	}
	if (minutes > 0) || (hours > 0) {
		fmt.Fprintf(&b, "%dm ", minutes)
	}
	fmt.Fprintf(&b, "%ds", seconds)
	return b.String()
}

// Substep prints "  ✓ <text>" in faint style under the active major-
// step header. Substeps stream below the section's underline as work
// completes; the bar's spinner re-renders below them on its next tick.
//
// Faint styling is applied immediately rather than retroactively
// (each substep is the audit trail of finished work — there's no
// "active substep" concept; the bar's spinner is the active surface).
// Operator's eye scans past the dim list and lands on the spinner.
func (b *Bar) Substep(text string) {
	if b == nil || b.bar == nil {
		return
	}
	line := text
	if !b.lastProgressAt.IsZero() {
		line = withDuration(text, time.Since(b.lastProgressAt))
	}
	b.lastProgressAt = time.Now()

	b.clearAndRestartTimer()
	b.println(substepIndent + substepTickStyle.Render(substepGlyph) + completedSubstepStyle.Render(line))
	b.lastSubstep = text
}

// InProgress emits a transient "  ↻ <text>" sub-step under the
// active major-step header for a long-running step that would
// otherwise look like silent dead time on the spinner — ArgoCD
// app sync (~30s+ each), Helm install of Sealed Secrets / ArgoCD,
// kubeaid-config render, etc. The release closure ERASES the line
// once the step completes; the caller follows up with a
// permanent "✓ <text>" via Substep so the audit trail still shows
// the finished work.
//
// Pair via `defer bar.InProgress("Syncing X")()` around the
// long-running call. Same caveat as RequestYubiKeyTouch: the
// erase assumes no other Substep / InProgress / RequestYubiKeyTouch
// fires between Request and the closure call, so bracket as
// tightly as possible.
func (b *Bar) InProgress(text string) (release func()) {
	if b == nil || b.bar == nil {
		return func() {}
	}
	prevSubstep := b.lastSubstep

	// The spinner below now times this wait. The substep printed after it
	// still measures from the previous line, so it includes the wait.
	b.clearAndRestartTimer()
	b.println(substepIndent + inProgressGlyph + text)
	b.lastSubstep = inProgressGlyph + text

	return func() {
		// Clear the spinner's row, go up to the ↻ line and clear it, in one write.
		_, _ = fmt.Fprint(b.writer.inner, "\033[2K\r\033[F\033[2K\r")
		b.Caption("")
		b.lastSubstep = prevSubstep
	}
}

// RequestYubiKeyTouch emits a transient "👉 Tap YubiKey to <reason>"
// sub-step while the spinner is paused on a hardware-touch SSH
// signature, then ERASES that line once the SSH op completes —
// the work sub-step that follows ("Cloned X", "Pushed Y") is the
// audit trail. We don't keep a permanent "Touched ✓" line because
// a single major step often does several SSH ops back-to-back; a
// stack of identical "Touched ✓" lines would crowd out the real
// progress without adding info.
//
// reason names what the operator is authorizing — "clone repo",
// "push branch", "fetch updates" — and shows up in the prompt so
// they know what they're approving. Keep it short (a few words);
// the prompt is one substep line and shouldn't wrap.
//
// Pair via `defer bar.RequestYubiKeyTouch("...")()` around the actual
// SSH op. Caveat: the erase assumes no other Substep calls fire
// between Request and the closure call, so bracket as tightly as
// possible around the op — emitting other sub-steps in between
// will cause the erase to target the wrong line.
//
// No-op (returns a no-op closure) when no YubiKey-backed identity
// is loaded in the SSH agent — software-only agents never block
// for a hardware touch. Card detection is cached at Bar
// construction; plugging in the YubiKey mid-bootstrap won't be
// picked up until next run.
func (b *Bar) RequestYubiKeyTouch(reason string) (release func()) {
	if b == nil || b.bar == nil || !b.hasYubiKey {
		return func() {}
	}
	prevSubstep := b.lastSubstep

	// Print the touch row directly (NOT through Substep) so it doesn't
	// get the completed-✓ glyph + faint styling. This is an active
	// prompt, not finished work — it should look distinct.
	b.println(substepIndent + yubikeyTouchActivePrefix + reason)
	b.lastSubstep = yubikeyTouchActivePrefix + reason

	return func() {
		// Clear the spinner's row, go up to the "Tap..." row and blank it, in one write : the next
		// render lands the spinner there, so the touch leaves no trace. Restore the pre-touch
		// lastSubstep so any state machinery that consults it sees the right value.
		_, _ = fmt.Fprint(b.writer.inner, "\033[2K\r\033[F\033[2K\r")
		b.lastSubstep = prevSubstep
	}
}

// Finish clears the spinner. Substeps are already a flat list under
// the section header so there's no tree branch to close — the next
// major-step section's header serves as the implicit boundary.
func (b *Bar) Finish() {
	if b == nil || b.bar == nil {
		return
	}
	b.currentDesc = ""
	b.lastSubstep = ""
	b.finished = true
	_ = b.bar.Finish()
}

// refreshCaption clears the spinner caption. The major-step header
// ("● <step>") already names the current section at the top of the
// visible block, and substeps fill the middle — repeating the
// major-step name on the spinner row is redundant noise. Spinner
// shows only its glyph + elapsed-time counter now.
func (b *Bar) refreshCaption() {
	b.bar.Describe("")
}

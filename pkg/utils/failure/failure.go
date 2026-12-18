// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

// Package failure ends a failed run the same way everywhere, and offers to send a failure report.
package failure

import (
	"fmt"
	"log/slog"
	"os"
	"runtime"
	"runtime/debug"
	"sync/atomic"
	"time"

	"github.com/Obmondo/clusteraid/pkg/globals"
	"github.com/Obmondo/clusteraid/pkg/utils/progress"
)

var (
	exiting       atomic.Bool
	configMistake atomic.Bool
)

// MarkConfigMistake says the run is failing because of the user's config files, like a missing
// file or a value that fails validation. Its failure report is saved but not offered for sending:
// the error already says what to fix.
func MarkConfigMistake() {
	configMistake.Store(true)
}

// Exit prints what a bug report needs, offers to send a failure report, then exits with code 1.
// Commands should return their error to main, which calls this. Code that can't return errors
// yet, like the assert helpers, calls it directly. Cancelling isn't a failure, so it exits with
// 130 and doesn't use this.
func Exit() {
	// When two goroutines fail together, the first one reports and exits; the second waits for it,
	// but not forever, in case the first one never gets to exit.
	if exiting.Swap(true) {
		time.Sleep(3*promptTimeout + sendTimeout + time.Minute)
		os.Exit(1)
	}

	progress.StopActive()

	fmt.Fprintf(os.Stderr, "\nclusteraid %s, %s/%s\n", globals.KubeaidCLIVersion, runtime.GOOS, runtime.GOARCH)
	if globals.LogFilePath != "" {
		fmt.Fprintf(os.Stderr, "Log file: %s\n", globals.LogFilePath)
	}

	offerReport()
	os.Exit(1)
}

// ReportCrash, deferred first thing in main, logs a panic in the main goroutine with its stack and
// ends the run through Exit, so a crash gets a failure report too. A panic in another goroutine
// can't be recovered here, and still ends the run without one.
func ReportCrash() {
	if r := recover(); r != nil {
		slog.Error("clusteraid crashed", slog.Any("panic", r), slog.String("stack", string(debug.Stack())))
		Exit()
	}
}

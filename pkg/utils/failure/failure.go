// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

// Package failure ends a failed run the same way everywhere.
package failure

import (
	"fmt"
	"os"
	"runtime"

	"github.com/Obmondo/kubeaid-cli/pkg/globals"
)

// Exit prints what a bug report needs, then exits with code 1. Commands should
// return their error to main, which calls this. Code that can't return errors
// yet, like the assert helpers, calls it directly. Cancelling isn't a failure,
// so it exits with 130 and doesn't use this.
func Exit() {
	fmt.Fprintf(os.Stderr, "\nkubeaid-cli %s, %s/%s\n", globals.KubeaidCLIVersion, runtime.GOOS, runtime.GOARCH)
	if globals.LogFilePath != "" {
		fmt.Fprintf(os.Stderr, "Log file: %s\n", globals.LogFilePath)
	}
	os.Exit(1)
}

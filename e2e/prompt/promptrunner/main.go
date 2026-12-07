// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

// testcmd is a minimal binary that only runs the interactive config prompt.
// It is used by e2e tests to drive the prompt flow via a pseudo-terminal
// without triggering cluster bootstrap side effects.
package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/Obmondo/kubeaid-cli/pkg/config/prompt"
)

// dockerErrorEnv makes the prompt act as if Docker isn't available, with
// this as Docker's error.
const dockerErrorEnv = "KUBEAID_PROMPT_TEST_DOCKER_ERROR"

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: testcmd <configs-directory> [cluster-name]")
		os.Exit(1)
	}

	// Optional so existing single-argument invocations keep driving the
	// prompt with nothing pre-filled.
	var clusterName string
	if len(os.Args) > 2 {
		clusterName = os.Args[2]
	}

	// The tests don't need Docker on the machine. They set this to act as if
	// Docker isn't available.
	var dockerErr error
	if message := os.Getenv(dockerErrorEnv); message != "" {
		dockerErr = errors.New(message)
	}

	// The result carries where it actually wrote; the e2e tests drive this
	// through a PTY and match on prompt text, so nothing is printed for it.
	if _, err := prompt.ConfigFromPrompt(os.Args[1], clusterName, dockerErr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

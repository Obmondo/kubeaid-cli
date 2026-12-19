// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	kubeoneCmd "k8c.io/kubeone/pkg/cmd"

	"github.com/Obmondo/clusteraid/pkg/globals"
	"github.com/Obmondo/clusteraid/pkg/utils/progress"
)

// kubeoneLogLine matches KubeOne's logrus text lines - 'INFO[10:28:22 IST] Installing kubeadm...'.
// Everything else (remote script dumps, kubeadm -v=6 output, the plan block) goes to the log
// file only.
var kubeoneLogLine = regexp.MustCompile(`^(INFO|WARN|ERRO)\[[^\]]*\]\s+(.*)$`)

// runKubeOne runs the embedded KubeOne root command, its output tamed by streamToolOutput.
// --debug bypasses the capture entirely and adds KubeOne's own --verbose flag.
func runKubeOne(ctx context.Context, logLabel string, kubeoneArgs ...string) error {
	if globals.IsDebugModeEnabled {
		return executeKubeOne(ctx, append(kubeoneArgs, "--verbose"))
	}
	return streamToolOutput(ctx, "KubeOne", "kubeone "+logLabel, parseKubeOneLogLine, func() error {
		return executeKubeOne(ctx, kubeoneArgs)
	})
}

// streamToolOutput runs an embedded tool (KubeOne, k0sctl), taming its output : every byte lands
// in this run's log file (the one root.go opened under outputs/logs/), while the spinner shows the
// step parse picks from each line, and WARN / ERRO lines stay on screen. On failure the last
// captured lines are replayed, with a pointer to the log.
func streamToolOutput(
	ctx context.Context,
	tool, logLabel string,
	parse func(line string) (level, message string, ok bool),
	run func() error,
) error {
	logFile := io.Writer(io.Discard)
	if globals.LogFile != nil {
		logFile = globals.LogFile
	}
	_, _ = fmt.Fprintf(logFile, "----- %s : output start -----\n", logLabel)
	defer func() { _, _ = fmt.Fprintf(logFile, "----- %s : output end -----\n", logLabel) }()

	bar := progress.FromCtx(ctx)
	defer bar.Caption("")

	// The tools' loggers bind os.Stderr / os.Stdout when they run - swapping both routes
	// everything into the pipe. Our own writers are immune : the progress bar and the slog logger
	// captured the real handles at construction. The spinner keeps running under the streamed
	// lines, its timer restarted at each one : it times the step the tool is on.
	realStdout, realStderr := os.Stdout, os.Stderr
	pipeReader, pipeWriter, err := os.Pipe()
	if err != nil {
		return fmt.Errorf("creating pipe for %s output: %w", tool, err)
	}

	os.Stdout, os.Stderr = pipeWriter, pipeWriter

	tail := make([]string, 0, toolErrorTailLines)
	scannerDone := make(chan struct{})
	go func() {
		defer close(scannerDone)

		lastShown := ""
		scanner := bufio.NewScanner(pipeReader)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for scanner.Scan() {
			line := scanner.Text()
			_, _ = fmt.Fprintln(logFile, line)

			if len(tail) == toolErrorTailLines {
				tail = append(tail[1:], line)
			} else {
				tail = append(tail, line)
			}

			level, message, ok := parse(line)
			if !ok || (message == lastShown) {
				continue
			}
			lastShown = message

			// The step the tool is on goes on the spinner, timed from when it started. Warnings
			// and errors stay on screen.
			if level == "INFO" {
				bar.Caption(message)
				bar.RestartTimer()
				continue
			}
			bar.Println(realStderr, checkWarnStyle.Render("    ! ")+message)
		}
	}()

	executionErr := run()

	os.Stdout, os.Stderr = realStdout, realStderr
	pipeWriter.Close()
	<-scannerDone
	pipeReader.Close()

	if executionErr != nil {
		bar.Pause()
		_, _ = fmt.Fprintf(realStderr, "\nLast %d lines of %s output :\n\n", len(tail), tool)
		for _, line := range tail {
			_, _ = fmt.Fprintln(realStderr, "  "+line)
		}
		_, _ = fmt.Fprintf(realStderr, "\nFull %s log : %s\n\n", tool, globals.LogFilePath)
		bar.Resume()
	}
	return executionErr
}

const toolErrorTailLines = 30

func executeKubeOne(ctx context.Context, kubeoneArgs []string) error {
	kubeoneRootCmd := kubeoneCmd.NewRoot()
	kubeoneRootCmd.SetArgs(kubeoneArgs)
	return kubeoneRootCmd.ExecuteContext(ctx)
}

// parseKubeOneLogLine extracts the level and (field-stripped) message from a KubeOne logrus
// text line. KubeOne pads the message to a fixed width before appending 'key=value' fields -
// splitting on the first run of 2+ spaces drops them.
func parseKubeOneLogLine(line string) (level, message string, ok bool) {
	match := kubeoneLogLine.FindStringSubmatch(line)
	if match == nil {
		return "", "", false
	}

	message = match[2]
	if i := strings.Index(message, "  "); i > 0 {
		message = message[:i]
	}
	return match[1], strings.TrimSpace(message), true
}

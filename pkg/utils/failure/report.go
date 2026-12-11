// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package failure

import (
	"fmt"
	"runtime"
	"slices"
	"strings"

	"github.com/Obmondo/kubeaid-cli/pkg/globals"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/failure/webtee"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/logger"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/progress"
)

// Size limits, so a report stays small. webtee refuses anything bigger.
const (
	maxFieldSize = 256
	maxErrorSize = 16 << 10
	maxDetails   = 10
	// maxTextSize bounds the error and the earlier errors together.
	maxTextSize = 64 << 10
)

// buildReport gathers this run's failure report, with secrets taken out. It's nil when nothing
// was logged as an error, like when a flag was mistyped.
func buildReport() *webtee.FailureReport {
	loggedErrors := slices.Compact(logger.RecordedErrors())
	if len(loggedErrors) == 0 {
		return nil
	}

	secrets := knownSecrets()
	// Protobuf strings must be valid UTF-8, and pod logs quoted in an error may not be.
	clean := func(text string, limit int) string {
		return truncate(strings.ToValidUTF8(redact(text, secrets), "\uFFFD"), limit)
	}

	report := &webtee.FailureReport{
		Cli:      "kubeaid-cli",
		Version:  clean(globals.KubeaidCLIVersion, maxFieldSize),
		Os:       runtime.GOOS,
		Arch:     runtime.GOARCH,
		Provider: clean(globals.CloudProviderName, maxFieldSize),
		Command:  clean(globals.CommandPath, maxFieldSize),
		Step:     clean(progress.CurrentStep(), maxFieldSize),
		Error:    clean(loggedErrors[len(loggedErrors)-1], maxErrorSize),
	}

	// The last error is the one the run stopped on; the ones before it are details.
	details := loggedErrors[:len(loggedErrors)-1]
	if len(details) > maxDetails {
		details = details[len(details)-maxDetails:]
	}
	for _, detail := range details {
		report.Details = append(report.Details, clean(detail, maxErrorSize))
	}
	report.Details = withinTextSize(report.GetError(), report.GetDetails())
	return report
}

// withinTextSize drops the oldest details until the error and the details fit in maxTextSize.
func withinTextSize(errorText string, details []string) []string {
	size := len(errorText)
	for _, detail := range details {
		size += len(detail)
	}
	for size > maxTextSize && len(details) > 0 {
		size -= len(details[0])
		details = details[1:]
	}
	return details
}

// truncate cuts text to at most limit bytes, without splitting a character.
func truncate(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	const cut = " [cut]"
	return strings.ToValidUTF8(text[:limit-len(cut)], "") + cut
}

// reportText is the report as it's saved and shown: everything that would be sent, except the
// email.
func reportText(report *webtee.FailureReport) string {
	var b strings.Builder
	b.WriteString("kubeaid-cli failure report\n\n")

	field := func(name, value string) {
		if value == "" {
			value = "-"
		}
		fmt.Fprintf(&b, "%-10s %s\n", name+":", value)
	}
	field("Version", report.GetVersion())
	field("Platform", report.GetOs()+"/"+report.GetArch())
	field("Provider", report.GetProvider())
	field("Command", report.GetCommand())
	field("Step", report.GetStep())

	b.WriteString("\nError:\n")
	b.WriteString(indent(report.GetError()))

	if len(report.GetDetails()) > 0 {
		b.WriteString("\nEarlier errors, oldest first:\n")
		for i, detail := range report.GetDetails() {
			fmt.Fprintf(&b, "\n%d.\n%s", i+1, indent(detail))
		}
	}
	return b.String()
}

func indent(text string) string {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	for i, line := range lines {
		lines[i] = "  " + line
	}
	return strings.Join(lines, "\n") + "\n"
}

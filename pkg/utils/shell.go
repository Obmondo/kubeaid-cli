// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package utils

import "strings"

// ShellQuote quotes s for a POSIX shell when it needs it, such as a path under macOS's "Application Support".
func ShellQuote(s string) string {
	if s != "" && !strings.ContainsFunc(s, needsShellQuoting) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func needsShellQuoting(r rune) bool {
	switch {
	case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		return false
	}
	return !strings.ContainsRune("@%+=:,./_-", r)
}

// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package prompt

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every page a question links to has a title, and the file and heading exist.
func TestDocsLinks(t *testing.T) {
	sources, err := filepath.Glob("*.go")
	require.NoError(t, err)
	linked := map[string]bool{}
	for _, source := range sources {
		data, err := os.ReadFile(source)
		require.NoError(t, err)
		for _, match := range regexp.MustCompile(`docsLink\("([^"]+)"\)`).FindAllStringSubmatch(string(data), -1) {
			linked[match[1]] = true
		}
	}
	require.NotEmpty(t, linked)

	for page := range linked {
		assert.Contains(t, docsPages, page, "give %s a title in docsPages", page)
	}
	for page := range docsPages {
		file, anchor, _ := strings.Cut(page, "#")
		data, err := os.ReadFile(filepath.Join("..", "..", "..", "docs", file))
		if !assert.NoError(t, err, page) || anchor == "" {
			continue
		}
		assert.Contains(t, githubAnchors(string(data)), anchor, page)
	}
}

// Tests have no terminal, so the link is its title alone; ui's tests cover the hyperlink.
func TestDocsLink(t *testing.T) {
	assert.Equal(t, "Docs: Git and SSH keys ↗", docsLink("setup/git-ssh-keys.md"))
}

// githubAnchors lists the anchors GitHub makes from a page's headings.
func githubAnchors(markdown string) []string {
	var anchors []string
	for _, line := range strings.Split(markdown, "\n") {
		heading, ok := strings.CutPrefix(strings.TrimLeft(line, "#"), " ")
		if !ok || !strings.HasPrefix(line, "#") {
			continue
		}
		anchor := strings.ToLower(heading)
		anchor = regexp.MustCompile(`[^a-z0-9 -]`).ReplaceAllString(anchor, "")
		anchors = append(anchors, strings.ReplaceAll(anchor, " ", "-"))
	}
	return anchors
}

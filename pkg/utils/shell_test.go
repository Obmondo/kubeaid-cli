// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package utils

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestShellQuote(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "a plain path", in: "/home/acme/.config/kubeaid-cli/acme/kubeconfigs/main.yaml", want: "/home/acme/.config/kubeaid-cli/acme/kubeconfigs/main.yaml"},
		{name: "every safe character", in: "a@b%c+d=e:f,g.h/i_j-k", want: "a@b%c+d=e:f,g.h/i_j-k"},
		{
			name: "a space, as under macOS's Application Support",
			in:   "/Users/acme/Library/Application Support/kubeaid-cli/acme/kubeconfigs/main.yaml",
			want: "'/Users/acme/Library/Application Support/kubeaid-cli/acme/kubeconfigs/main.yaml'",
		},
		{name: "a single quote", in: "/home/acme's/main.yaml", want: `'/home/acme'\''s/main.yaml'`},
		{name: "shell expansion", in: "$HOME/main.yaml", want: "'$HOME/main.yaml'"},
		{name: "empty", in: "", want: "''"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, ShellQuote(tc.in))
		})
	}
}

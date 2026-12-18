// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package aurora

import (
	"fmt"
	"testing"
)

// k0sctl formats the colours' values with %s, Println and String: all of them read as plain text.
func TestColoursLeaveTextAsItIs(t *testing.T) {
	colours := NewAurora(true)
	for _, value := range []Value{
		colours.Bold("x"), colours.Cyan("x"), colours.Green("x"),
		colours.BrightGreen("x"), colours.Red("x"), colours.BrightRed("x"),
	} {
		if got := fmt.Sprintf("%s|%v|%s", value, value, value.String()); got != "x|x|x" {
			t.Fatalf("got %q", got)
		}
	}
}

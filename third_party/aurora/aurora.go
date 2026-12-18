// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

// Package aurora stands in for github.com/logrusorgru/aurora, which k0sctl imports to colour its
// log lines. clusteraid never turns those colours on, so each colour returns its argument as plain
// text. The original is under the Unlicense, which isn't on CNCF's allowlist; go.mod replaces it
// with this. A k0sctl release that calls a colour this lacks fails to build: add it here.
package aurora

import "fmt"

// Value is text a colour was applied to.
type Value interface {
	String() string
}

type plain struct{ arg any }

func (p plain) String() string { return fmt.Sprint(p.arg) }

// Aurora has the colours k0sctl uses.
type Aurora interface {
	Bold(arg any) Value
	Cyan(arg any) Value
	Green(arg any) Value
	BrightGreen(arg any) Value
	Red(arg any) Value
	BrightRed(arg any) Value
}

type noColours struct{}

// NewAurora returns colours that leave text as it is, whether or not enableColors is set.
func NewAurora(bool) Aurora { return noColours{} }

func (noColours) Bold(arg any) Value        { return plain{arg} }
func (noColours) Cyan(arg any) Value        { return plain{arg} }
func (noColours) Green(arg any) Value       { return plain{arg} }
func (noColours) BrightGreen(arg any) Value { return plain{arg} }
func (noColours) Red(arg any) Value         { return plain{arg} }
func (noColours) BrightRed(arg any) Value   { return plain{arg} }

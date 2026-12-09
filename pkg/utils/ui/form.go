// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"github.com/charmbracelet/huh"
	"github.com/charmbracelet/lipgloss"
)

// NewForm is huh.NewForm with formTheme.
func NewForm(groups ...*huh.Group) *huh.Form {
	return huh.NewForm(groups...).WithTheme(formTheme)
}

// huh's default theme draws fields you're not on in the same colours, so you can't tell where you are.
var formTheme = func() *huh.Theme {
	theme := huh.ThemeCharm()
	theme.Focused.Base = theme.Focused.Base.BorderForeground(lipgloss.Color("#F780E2"))

	dim := lipgloss.AdaptiveColor{Light: "250", Dark: "242"}
	blurred := &theme.Blurred
	blurred.Title = blurred.Title.Foreground(dim).Bold(false)
	blurred.Description = blurred.Description.Foreground(dim)
	blurred.SelectSelector = blurred.SelectSelector.Foreground(dim)
	blurred.Option = blurred.Option.Foreground(dim)
	blurred.SelectedOption = blurred.SelectedOption.Foreground(dim)
	blurred.UnselectedOption = blurred.UnselectedOption.Foreground(dim)
	blurred.TextInput.Prompt = blurred.TextInput.Prompt.Foreground(dim)
	blurred.TextInput.Text = blurred.TextInput.Text.Foreground(dim)
	return theme
}()

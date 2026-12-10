// Copyright 2025 Obmondo
// SPDX-License-Identifier: Apache-2.0

package logger

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/Obmondo/kubeaid-cli/pkg/utils/ui"
)

// levelStyles colours each log level from the CLI's palette.
var levelStyles = map[slog.Level]lipgloss.Style{
	slog.LevelDebug: lipgloss.NewStyle().Foreground(ui.Accent),
	slog.LevelInfo:  lipgloss.NewStyle().Foreground(ui.Success),
	slog.LevelWarn:  lipgloss.NewStyle().Foreground(ui.WarningColour),
	slog.LevelError: lipgloss.NewStyle().Foreground(ui.ErrorColour),
}

type CustomTextHandler struct {
	writer  io.Writer
	options *slog.HandlerOptions

	// From WithAttrs, keys already prefixed with their group.
	attrs []slog.Attr

	// From WithGroup, prefixed to the keys of the attributes that follow.
	groupPrefix string
}

func NewCustomTextHandler(writer io.Writer, options *slog.HandlerOptions) *CustomTextHandler {
	return &CustomTextHandler{
		writer:      writer,
		options:     options,
		attrs:       nil,
		groupPrefix: "",
	}
}

func (c *CustomTextHandler) Enabled(ctx context.Context, logLevel slog.Level) bool {
	return (logLevel >= c.options.Level.Level())
}

func (c *CustomTextHandler) Handle(ctx context.Context, record slog.Record) error {
	logSections := []string{}

	// Time.
	logSections = append(logSections,
		fmt.Sprintf("(%s)", record.Time.Format("15:04")),
	)

	// Log level.
	logLevel := record.Level.String() + " :"
	if style, ok := levelStyles[record.Level]; ok {
		logLevel = style.Render(logLevel)
	}
	logSections = append(logSections, logLevel)

	// Message, in the terminal's own colour: forcing white hid it on light terminals.
	logSections = append(logSections, record.Message)

	// Attributes: the handler's, then the record's.
	for _, attribute := range c.attrs {
		logSections = append(logSections, formatAttribute(attribute.Key, attribute.Value))
	}
	record.Attrs(func(attribute slog.Attr) bool {
		logSections = append(logSections, formatAttribute(c.groupPrefix+attribute.Key, attribute.Value))
		return true
	})

	// Write out the log.
	log := strings.Join(logSections, " ") + "\n"
	_, _ = c.writer.Write([]byte(log))

	return nil
}

func formatAttribute(key string, value slog.Value) string {
	return fmt.Sprintf("%s=%s", ui.Label(key), value.String())
}

// clusterctl calls this, through logr's WithValues, for every object it moves.
func (c *CustomTextHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return c
	}

	clone := *c
	// Clipped, so that appending never writes into c's attributes.
	clone.attrs = slices.Clip(c.attrs)
	for _, attr := range attrs {
		clone.attrs = append(clone.attrs, slog.Attr{Key: c.groupPrefix + attr.Key, Value: attr.Value})
	}
	return &clone
}

func (c *CustomTextHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return c
	}

	clone := *c
	clone.groupPrefix += name + "."
	return &clone
}

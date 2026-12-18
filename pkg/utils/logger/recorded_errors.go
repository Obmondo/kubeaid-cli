// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package logger

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
)

const (
	// A failure report sends at most this many errors, so older ones are dropped.
	maxRecordedErrors = 20
	// The longest error kept, in bytes, only so a huge one can't use up memory. The failure report
	// cuts each error to 16 KiB after removing secrets, and leaving out a long base64 value can pull
	// text from far down an error into that, so this cut has to stay well past it: a secret half cut
	// here can't be matched.
	maxRecordedErrorSize = 1 << 20
)

var recordedErrors struct {
	sync.Mutex
	errors []string
}

// RecordedErrors returns the ERROR records logged in this run, oldest first, as
// "message key=value ..." lines. The failure report is built from them.
func RecordedErrors() []string {
	recordedErrors.Lock()
	defer recordedErrors.Unlock()
	return append([]string(nil), recordedErrors.errors...)
}

func recordError(text string) {
	if len(text) > maxRecordedErrorSize {
		// Cutting at a byte count can split a character; drop the broken half.
		text = strings.ToValidUTF8(text[:maxRecordedErrorSize], "") + " [cut]"
	}

	recordedErrors.Lock()
	defer recordedErrors.Unlock()
	recordedErrors.errors = append(recordedErrors.errors, text)
	if len(recordedErrors.errors) > maxRecordedErrors {
		recordedErrors.errors = recordedErrors.errors[1:]
	}
}

// errorRecorder records every ERROR record before passing it on.
type errorRecorder struct {
	handler slog.Handler
	attrs   []slog.Attr
}

func (h *errorRecorder) Enabled(ctx context.Context, level slog.Level) bool {
	return level >= slog.LevelError || h.handler.Enabled(ctx, level)
}

func (h *errorRecorder) Handle(ctx context.Context, record slog.Record) error {
	if record.Level >= slog.LevelError {
		recordError(formatRecord(record, h.attrs))
	}
	if !h.handler.Enabled(ctx, record.Level) {
		return nil
	}
	return h.handler.Handle(ctx, record)
}

func (h *errorRecorder) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &errorRecorder{
		handler: h.handler.WithAttrs(attrs),
		attrs:   append(append([]slog.Attr(nil), h.attrs...), attrs...),
	}
}

func (h *errorRecorder) WithGroup(name string) slog.Handler {
	return &errorRecorder{handler: h.handler.WithGroup(name), attrs: h.attrs}
}

func formatRecord(record slog.Record, attrs []slog.Attr) string {
	var b strings.Builder
	b.WriteString(record.Message)
	write := func(attr slog.Attr) bool {
		fmt.Fprintf(&b, " %s=%s", attr.Key, attr.Value.Resolve())
		return true
	}
	for _, attr := range attrs {
		write(attr)
	}
	record.Attrs(write)
	return b.String()
}

// LogFailureDetail keeps text for the failure report like an error, but writes it only to the log
// file, not the terminal. It's for detail the terminal already showed, like the last status table
// of a wait.
func LogFailureDetail(ctx context.Context, text string) {
	slog.WarnContext(ctx, text)
	recordError(text)
}

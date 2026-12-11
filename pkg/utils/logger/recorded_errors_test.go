// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package logger

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRecordedErrors(t *testing.T) {
	recordedErrors.errors = nil
	CreateLogger(false, []io.Writer{io.Discard, io.Discard})

	ctx := AppendSlogAttributesToCtx(context.Background(), []slog.Attr{slog.String("cluster", "c1")})
	slog.InfoContext(ctx, "not an error")
	slog.With("step", "argocd").ErrorContext(ctx, "Failed installing ArgoCD", Error(io.ErrUnexpectedEOF))

	assert.Equal(t,
		[]string{"Failed installing ArgoCD step=argocd error=unexpected EOF cluster=c1"},
		RecordedErrors(),
	)
}

func TestRecordedErrorsAreBounded(t *testing.T) {
	recordedErrors.errors = nil

	for range maxRecordedErrors + 5 {
		recordError("error")
	}
	recordError(strings.Repeat("x", maxRecordedErrorSize+10))

	errors := RecordedErrors()
	assert.Len(t, errors, maxRecordedErrors, "the oldest are dropped")
	assert.True(t, strings.HasSuffix(errors[len(errors)-1], " [cut]"))
}

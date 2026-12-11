// Copyright 2025 Obmondo
// SPDX-License-Identifier: Apache-2.0

package assert

import (
	"context"
	"log/slog"
	"reflect"

	"github.com/Obmondo/kubeaid-cli/pkg/utils/failure"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/logger"
)

// Panics if the given error isn't nil.
func AssertErrNil(ctx context.Context, err error, customErrorMessage string, attributes ...any) {
	if err == nil {
		return
	}

	attributes = append(attributes, logger.Error(err))
	slog.ErrorContext(ctx, customErrorMessage, attributes...)
	failure.Exit()
}

// AssertConfigErrNil is AssertErrNil for a mistake in the user's config files, like a YAML
// syntax error or a value that fails validation. The failure report is saved but not offered for
// sending: the error already says what to fix.
func AssertConfigErrNil(ctx context.Context, err error, customErrorMessage string, attributes ...any) {
	if err == nil {
		return
	}
	failure.MarkConfigMistake()
	AssertErrNil(ctx, err, customErrorMessage, attributes...)
}

// AssertConfig is Assert for a mistake in the user's config files. See AssertConfigErrNil.
func AssertConfig(ctx context.Context, value bool, errorMessage string, attributes ...any) {
	if value {
		return
	}
	failure.MarkConfigMistake()
	Assert(ctx, value, errorMessage, attributes...)
}

// Panics if the given value isn't nil.
func AssertNil(ctx context.Context, value any, errorMessage string, attributes ...any) {
	if value == nil {
		return
	}

	slog.ErrorContext(ctx, errorMessage, attributes...)
	failure.Exit()
}

// Panics if the given value is nil.
func AssertNotNil(ctx context.Context, value any, errorMessage string, attributes ...any) {
	if (value != nil) && !reflect.ValueOf(value).IsNil() {
		return
	}

	slog.ErrorContext(ctx, errorMessage, attributes...)
	failure.Exit()
}

// Panics if the given value is false.
func Assert(ctx context.Context, value bool, errorMessage string, attributes ...any) {
	if value {
		return
	}

	slog.ErrorContext(ctx, errorMessage, attributes...)
	failure.Exit()
}

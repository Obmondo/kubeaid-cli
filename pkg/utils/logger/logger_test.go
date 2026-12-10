// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package logger

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/go-logr/logr"
	"github.com/muesli/termenv"
	"github.com/stretchr/testify/assert"
	clusterctlLogger "sigs.k8s.io/cluster-api/cmd/clusterctl/log"
)

// withoutColour turns colour codes off for the test, so log lines compare as plain text.
func withoutColour(t *testing.T) {
	t.Helper()
	orig := lipgloss.ColorProfile()
	t.Cleanup(func() { lipgloss.SetColorProfile(orig) })
	lipgloss.SetColorProfile(termenv.Ascii)
}

// Sets up the logger on buffers, and restores the global loggers afterwards.
func createTestLogger(t *testing.T) (file, stdout *bytes.Buffer) {
	t.Helper()

	origDefault, origClusterctl := slog.Default(), clusterctlLogger.Log
	t.Cleanup(func() {
		slog.SetDefault(origDefault)
		clusterctlLogger.SetLogger(origClusterctl)
	})
	withoutColour(t)

	file, stdout = &bytes.Buffer{}, &bytes.Buffer{}
	CreateLogger(false, []io.Writer{file, stdout})
	return file, stdout
}

// clusterctl adds key/values to its logger for every object it moves, right after pausing the
// source Cluster.
func TestClusterctlLoggerTakesKeyValues(t *testing.T) {
	file, stdout := createTestLogger(t)

	assert.NotPanics(t, func() {
		clusterctlLogger.Log.WithName("mover").
			WithValues("resource", "capi-cluster/acme").
			Info("Resource not blocking move", "blockingMove", false)
	})

	assert.Contains(t, file.String(), "INFO : Resource not blocking move resource=capi-cluster/acme logger=mover blockingMove=false\n")
	assert.Empty(t, stdout.String(), "clusterctl logs to the log file only")
}

func TestLoggerWithAttrsKeepsContextualAttributes(t *testing.T) {
	file, _ := createTestLogger(t)
	ctx := AppendSlogAttributesToCtx(context.Background(), []slog.Attr{slog.String("cluster", "acme")})

	slog.With("step", "pivot").InfoContext(ctx, "Moving")

	assert.Contains(t, file.String(), "INFO : Moving step=pivot cluster=acme\n")
}

func TestCustomTextHandlerAttrsAndGroups(t *testing.T) {
	withoutColour(t)

	out := &bytes.Buffer{}
	base := slog.New(NewCustomTextHandler(out, &slog.HandlerOptions{Level: slog.LevelInfo}))

	withCluster := base.With("cluster", "acme")
	withCluster.WithGroup("move").With("step", 2).WithGroup("").Info("first", "object", "Cluster")
	withCluster.Info("second")
	base.Info("third")

	assert.Equal(t,
		[]string{
			"INFO : first cluster=acme move.step=2 move.object=Cluster",
			"INFO : second cluster=acme",
			"INFO : third",
		},
		withoutTimes(out.String()),
	)
}

func TestClusterctlLoggerSetsAreIndependent(t *testing.T) {
	withoutColour(t)

	out := &bytes.Buffer{}
	log := logr.FromSlogHandler(NewCustomTextHandler(out, &slog.HandlerOptions{Level: slog.LevelInfo}))

	first := log.WithValues("a", 1)
	second := log.WithValues("b", 2)
	first.Info("one")
	second.Info("two")

	assert.Equal(t, []string{"INFO : one a=1", "INFO : two b=2"}, withoutTimes(out.String()))
}

// Drops the "(15:04) " prefix of each line.
func withoutTimes(output string) []string {
	lines := []string{}
	for _, line := range bytes.Split(bytes.TrimSuffix([]byte(output), []byte("\n")), []byte("\n")) {
		_, rest, _ := bytes.Cut(line, []byte(") "))
		lines = append(lines, string(rest))
	}
	return lines
}

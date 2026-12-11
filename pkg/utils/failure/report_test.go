// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package failure

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"

	"github.com/Obmondo/kubeaid-cli/pkg/globals"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/failure/webtee"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/logger"
)

func TestBuildReport(t *testing.T) {
	logger.CreateLogger(false, []io.Writer{io.Discard, io.Discard})
	globals.KubeaidCLIVersion = "v1.2.3"
	globals.CommandPath = "kubeaid-cli cluster bootstrap"
	globals.CloudProviderName = "local"
	AddSecret("argocd-admin-secret")
	t.Cleanup(func() { addedSecrets.values = nil })

	slog.Error("Failed getting ArgoCD App. Retrying")
	slog.Error("Failed getting ArgoCD App. Retrying")
	slog.Error("Failed installing ArgoCD", logger.Error(io.ErrUnexpectedEOF), slog.String("password", "argocd-admin-secret"))

	report := buildReport()
	require.NotNil(t, report)

	assert.Equal(t, "kubeaid-cli", report.GetCli())
	assert.Equal(t, "v1.2.3", report.GetVersion())
	assert.Equal(t, "local", report.GetProvider())
	assert.Equal(t, "kubeaid-cli cluster bootstrap", report.GetCommand())
	assert.Equal(t, "Failed installing ArgoCD error=unexpected EOF password=[redacted]", report.GetError())
	assert.Equal(t, []string{"Failed getting ArgoCD App. Retrying"}, report.GetDetails(),
		"repeated errors are kept once, and the last error isn't repeated in the details")

	text := reportText(report)
	assert.Contains(t, text, "Command:   kubeaid-cli cluster bootstrap")
	assert.Contains(t, text, "Earlier errors, oldest first:")
	assert.NotContains(t, text, "argocd-admin-secret")
}

func TestTruncate(t *testing.T) {
	assert.Equal(t, "short", truncate("short", 10))

	cut := truncate(strings.Repeat("é", 20), 15)
	assert.LessOrEqual(t, len(cut), 15)
	assert.True(t, strings.HasSuffix(cut, " [cut]"))
	assert.NotContains(t, cut, "�", "a character isn't split")
}

func TestValidateEmail(t *testing.T) {
	assert.NoError(t, validateEmail(""))
	assert.NoError(t, validateEmail("  ops@example.org "))
	assert.Error(t, validateEmail("not an email"))
	assert.Error(t, validateEmail("Ops <ops@example.org>"), "only a bare address")
}

// fakeWebtee is an in-process webtee that keeps what it receives.
type fakeWebtee struct {
	webtee.UnimplementedWebteeServer
	received *webtee.FailureReport
	err      error
	hang     bool
}

func (f *fakeWebtee) SendFailureReport(ctx context.Context, report *webtee.FailureReport) (*webtee.FailureReportResponse, error) {
	if f.hang {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if f.err != nil {
		return nil, f.err
	}
	f.received = report
	return &webtee.FailureReportResponse{Id: "fr-42"}, nil
}

// useFakeWebtee points send at server for the rest of the test.
func useFakeWebtee(t *testing.T, server *fakeWebtee) {
	t.Helper()

	listener := bufconn.Listen(1 << 20)
	grpcServer := grpc.NewServer()
	webtee.RegisterWebteeServer(grpcServer, server)
	go func() { _ = grpcServer.Serve(listener) }()
	t.Cleanup(grpcServer.Stop)

	previous := newReportClient
	t.Cleanup(func() { newReportClient = previous })
	newReportClient = func() (webtee.WebteeClient, func() error, error) {
		conn, err := grpc.NewClient("passthrough:///bufconn",
			grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
				return listener.DialContext(ctx)
			}),
			grpc.WithTransportCredentials(insecure.NewCredentials()),
		)
		if err != nil {
			return nil, nil, err
		}
		return webtee.NewWebteeClient(conn), conn.Close, nil
	}
}

func TestSend(t *testing.T) {
	server := &fakeWebtee{}
	useFakeWebtee(t, server)

	id, err := send(&webtee.FailureReport{Cli: "kubeaid-cli", Error: "boom", Email: "ops@example.org"})
	require.NoError(t, err)
	assert.Equal(t, "fr-42", id)
	assert.Equal(t, "boom", server.received.GetError())
	assert.Equal(t, "ops@example.org", server.received.GetEmail())
}

func TestSendErrorsInPlainWords(t *testing.T) {
	tests := []struct {
		code codes.Code
		want string
	}{
		{codes.ResourceExhausted, "the server is taking too many reports right now, try again later"},
		{codes.Unimplemented, "the server doesn't take failure reports yet"},
		{codes.Unavailable, "couldn't reach the KubeAid project's server"},
		{codes.InvalidArgument, "error is too long"},
	}
	for _, test := range tests {
		t.Run(test.code.String(), func(t *testing.T) {
			useFakeWebtee(t, &fakeWebtee{err: status.Error(test.code, "error is too long")})

			_, err := send(&webtee.FailureReport{Cli: "kubeaid-cli"})
			require.Error(t, err)
			assert.Equal(t, test.want, err.Error())
		})
	}
}

func TestConfigMistakeIsSavedNotOffered(t *testing.T) {
	logger.CreateLogger(false, []io.Writer{io.Discard, io.Discard})
	globals.LogFilePath = t.TempDir() + "/run.log"
	t.Cleanup(func() {
		globals.LogFilePath = ""
		configMistake.Store(false)
	})

	previous := isInteractive
	isInteractive = func() bool { return true }
	t.Cleanup(func() { isInteractive = previous })

	server := &fakeWebtee{}
	useFakeWebtee(t, server)

	MarkConfigMistake()
	slog.Error("Config validation failed", slog.String("error", "cluster.name is required"))

	// At a terminal a prompt would block here; a config mistake must return without one.
	offerReport()

	saved, err := os.ReadFile(strings.TrimSuffix(globals.LogFilePath, ".log") + "-failure-report.txt")
	require.NoError(t, err)
	assert.Contains(t, string(saved), "Config validation failed")
	assert.Nil(t, server.received, "nothing is sent")
}

func TestReportTextIsValidUTF8(t *testing.T) {
	logger.CreateLogger(false, []io.Writer{io.Discard, io.Discard})
	slog.Error("pod log: \xff\xfe broken bytes")

	report := buildReport()
	require.NotNil(t, report)
	assert.True(t, utf8.ValidString(report.GetError()), "protobuf can only send valid UTF-8")
	_, err := proto.Marshal(report)
	assert.NoError(t, err)
}

// failIfSent makes any attempt to send a report fail the test.
func failIfSent(t *testing.T) {
	t.Helper()
	previous := newReportClient
	t.Cleanup(func() { newReportClient = previous })
	newReportClient = func() (webtee.WebteeClient, func() error, error) {
		t.Error("a report was sent")
		return nil, nil, errors.New("not allowed in this test")
	}
}

func TestNothingIsSentWithoutATerminal(t *testing.T) {
	logger.CreateLogger(false, []io.Writer{io.Discard, io.Discard})
	globals.LogFilePath = t.TempDir() + "/run.log"
	t.Cleanup(func() { globals.LogFilePath = "" })

	previous := isInteractive
	isInteractive = func() bool { return false }
	t.Cleanup(func() { isInteractive = previous })
	failIfSent(t)

	slog.Error("Failed installing ArgoCD")
	offerReport()

	_, err := os.Stat(strings.TrimSuffix(globals.LogFilePath, ".log") + "-failure-report.txt")
	assert.NoError(t, err, "the report is still saved")
}

func TestSendGivesUpOnAHangingServer(t *testing.T) {
	useFakeWebtee(t, &fakeWebtee{hang: true})

	previous := sendTimeout
	sendTimeout = 200 * time.Millisecond
	t.Cleanup(func() { sendTimeout = previous })

	started := time.Now()
	_, err := send(&webtee.FailureReport{Cli: "kubeaid-cli"})
	assert.EqualError(t, err, "couldn't reach the KubeAid project's server")
	assert.Less(t, time.Since(started), 5*time.Second, "sending never holds up the exit for long")
}

func TestWithinTextSize(t *testing.T) {
	detail := strings.Repeat("d", 20<<10)
	details := withinTextSize(strings.Repeat("e", 16<<10), []string{"oldest " + detail, detail, "newest " + detail})

	assert.Len(t, details, 2, "the oldest detail is dropped to fit")
	assert.True(t, strings.HasPrefix(details[len(details)-1], "newest"), "the newest details are kept")
}

func TestNoPromptInCIOrWhenTurnedOff(t *testing.T) {
	t.Setenv("CI", "true")
	assert.False(t, isInteractive(), "CI never asks")

	t.Setenv("CI", "")
	t.Setenv(noReportPromptEnv, "1")
	assert.False(t, isInteractive(), "the opt-out never asks")
}

func TestServerTextIsCleaned(t *testing.T) {
	assert.Equal(t, "fr-42", withoutControlCharacters("fr-\u202e\x1b\a42"), "control and bidi characters are dropped")
	assert.Len(t, []rune(withoutControlCharacters(strings.Repeat("x", 500))), maxServerTextLength, "it's kept short")
}

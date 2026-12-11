// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package failure

import (
	"context"
	"crypto/tls"
	"errors"
	"strings"
	"time"
	"unicode"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"

	"github.com/Obmondo/kubeaid-cli/pkg/utils/failure/webtee"
)

const (
	// webtee runs in obmondo-api-go, behind the /Webtee path on the API's host.
	reportServer = "api.obmondo.com:443"
)

// sendTimeout bounds sending, which must never hold up the exit for long. Tests shorten it.
var sendTimeout = 15 * time.Second

// newReportClient connects to webtee. Tests swap it for an in-process server.
var newReportClient = func() (webtee.WebteeClient, func() error, error) {
	conn, err := grpc.NewClient(reportServer,
		grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{MinVersion: tls.VersionTLS12})),
	)
	if err != nil {
		return nil, nil, err
	}
	return webtee.NewWebteeClient(conn), conn.Close, nil
}

// send sends the report, and returns the ID webtee gave it.
func send(report *webtee.FailureReport) (string, error) {
	client, closeConn, err := newReportClient()
	if err != nil {
		return "", errors.New("couldn't connect to the KubeAid project's server")
	}
	defer func() { _ = closeConn() }()

	ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
	defer cancel()

	reply, err := client.SendFailureReport(ctx, report)
	if err != nil {
		return "", sendError(err)
	}
	return withoutControlCharacters(reply.GetId()), nil
}

// sendError says in plain words why the server didn't take the report.
func sendError(err error) error {
	switch status.Code(err) { //nolint:exhaustive // Any other code's own message says what's wrong.
	case codes.DeadlineExceeded, codes.Unavailable:
		return errors.New("couldn't reach the KubeAid project's server")
	case codes.ResourceExhausted:
		return errors.New("the server is taking too many reports right now, try again later")
	case codes.Unimplemented:
		return errors.New("the server doesn't take failure reports yet")
	default:
		message := withoutControlCharacters(status.Convert(err).Message())
		if message == "" {
			message = "the server refused it (" + status.Code(err).String() + ")"
		}
		return errors.New(message)
	}
}

// maxServerTextLength bounds the text from the server that kubeaid-cli prints.
const maxServerTextLength = 128

// withoutControlCharacters keeps the server's text from moving the cursor, changing colours or
// reordering the line when it's printed, and keeps it short.
func withoutControlCharacters(text string) string {
	printable := strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, text)
	if runes := []rune(printable); len(runes) > maxServerTextLength {
		printable = string(runes[:maxServerTextLength])
	}
	return printable
}

// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package byoh

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"k8c.io/kubeone/pkg/executor"
	kubeonessh "k8c.io/kubeone/pkg/ssh"

	"github.com/Obmondo/kubeaid-cli/pkg/constants"
)

// session runs commands on a host.
type session interface {
	// run runs a shell command and returns its stdout.
	run(cmd string) (string, error)
	// runScript pipes a script into `bash -s` and returns its combined output.
	runScript(script string) (string, error)
	io.Closer
}

type dialFunc func(ctx context.Context, h host) (session, error)

const sshTimeout = 10 * time.Second

func dialSSH(ctx context.Context, h host) (session, error) {
	opts := kubeonessh.Opts{
		Context:    ctx,
		Hostname:   h.address,
		Port:       int(h.sshPort),
		Username:   "root",
		PrivateKey: []byte(h.privateKey),
		Timeout:    sshTimeout,
	}
	if h.privateKey == "" {
		opts.AgentSocket = os.Getenv(constants.EnvNameSSHAuthSock)
	}

	connection, err := kubeonessh.NewConnection(kubeonessh.NewConnector(ctx), opts)
	if err != nil {
		return nil, fmt.Errorf("SSH into %s as root: %w", h.address, err)
	}
	return &sshSession{connection: connection}, nil
}

type sshSession struct {
	connection executor.Interface
}

func (s *sshSession) run(cmd string) (string, error) {
	stdout, stderr, exitCode, err := s.connection.Exec(cmd)
	// kubeone returns an error for a non-zero exit too, with the exit status; it's -1 when the
	// command didn't run to an exit status (a broken session).
	if exitCode > 0 {
		return stdout, &exitError{cmd: cmd, code: exitCode, stderr: stderr}
	}
	if err != nil {
		return stdout, fmt.Errorf("%q: %w: %s", cmd, err, stderr)
	}
	return stdout, nil
}

// exitError : the command ran on the host and exited non-zero. For a yes/no query that's a "no",
// unlike an error running it (a broken SSH session), after which kubeaid-cli can't tell.
type exitError struct {
	cmd    string
	code   int
	stderr string
}

func (e *exitError) Error() string {
	return fmt.Sprintf("%q exited %d: %s", e.cmd, e.code, e.stderr)
}

// ask runs a yes/no query on the host : true when it exits 0, false when it exits non-zero, and an
// error when it couldn't be run, so a broken session never reads as "no".
func ask(sess session, query string) (bool, error) {
	_, err := sess.run(query)
	var exit *exitError
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &exit):
		return false, nil
	}
	return false, fmt.Errorf("checking %q: %w", query, err)
}

func (s *sshSession) runScript(script string) (string, error) {
	output := &limitedBuffer{limit: maxScriptOutput}
	exitCode, err := s.connection.POpen("bash -s", strings.NewReader(script), output, output)
	if err != nil {
		return output.String(), fmt.Errorf("running script: %w", err)
	}
	if exitCode != 0 {
		return output.String(), fmt.Errorf("script exited %d", exitCode)
	}
	return output.String(), nil
}

func (s *sshSession) Close() error {
	return s.connection.Close()
}

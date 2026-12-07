// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package byoh

import (
	"context"
	"fmt"
	"io"
	"os"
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

// dialSSH logs into the host as root, with the host's private key or, when there's none, the SSH
// agent.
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
	if err != nil {
		return stdout, fmt.Errorf("%q: %w: %s", cmd, err, stderr)
	}
	if exitCode != 0 {
		return stdout, fmt.Errorf("%q exited %d: %s", cmd, exitCode, stderr)
	}
	return stdout, nil
}

func (s *sshSession) runScript(script string) (string, error) {
	output := &limitedBuffer{limit: maxScriptOutput}
	exitCode, err := s.connection.POpen("bash -s", stringReader(script), output, output)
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

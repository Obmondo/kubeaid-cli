// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package prompt

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/Obmondo/kubeaid-cli/pkg/constants"
	"github.com/Obmondo/kubeaid-cli/pkg/utils"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/logger"
)

// Swapped in tests, so they don't depend on this machine's Docker or PATH.
var (
	pingDocker = utils.EnsureDockerDaemonReachable
	dockerInfo = utils.DockerInfo
	lookPath   = exec.LookPath
)

// localInstallMemoryBytes is about what a local install used at its peak in
// our tests.
const localInstallMemoryBytes = 4 << 30

// CheckRequirements runs before the first config question, so nobody answers
// everything only to find out at bootstrap that Docker can't be used. It
// prints what's wrong, and returns Docker's error for ConfigFromPrompt.
func CheckRequirements(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	dockerErr := checkDocker(ctx)

	if _, err := lookPath("kubectl"); err != nil {
		fmt.Fprintln(os.Stderr, "\n  Note: kubectl isn't installed. Installing doesn't need it, but the commands"+
			" printed at the end do: https://kubernetes.io/docs/tasks/tools/")
	}

	return dockerErr
}

// checkDocker warns about anything in Docker that would stop or slow down
// the install. It returns the error that stops providers that need Docker.
func checkDocker(ctx context.Context) error {
	if err := pingDocker(ctx); err != nil {
		warnDocker(ctx, err, fmt.Sprintf("Every provider needs Docker, except %s with --%s.",
			constants.CloudProviderBareMetal, constants.FlagNameSkipMonitoringSetup))
		return err
	}

	info, err := dockerInfo(ctx)
	if err != nil {
		// Only the checks below need it, and bootstrap checks again.
		slog.WarnContext(ctx, "Couldn't read Docker info", logger.Error(err))
		return nil
	}

	if err := utils.K3sProblem(info); err != nil {
		warnDocker(ctx, err, fmt.Sprintf("Every provider needs this, except %s.", constants.CloudProviderBareMetal))
		return err
	}

	if info.MemTotal > 0 && info.MemTotal < localInstallMemoryBytes {
		fmt.Fprintf(os.Stderr, "\n  Warning: Docker has %.1f GB of memory, and a local install uses about 4 GB."+
			" Give Docker more memory, or the install may time out.\n", float64(info.MemTotal)/(1<<30))
	}
	return nil
}

// warnDocker shows just the fix on screen. Docker's own error goes to the log
// file.
func warnDocker(ctx context.Context, err error, whoNeedsIt string) {
	slog.WarnContext(ctx, "Docker can't be used", logger.Error(err))

	problem := err.Error()
	var dockerErr *utils.DockerError
	if errors.As(err, &dockerErr) {
		problem = dockerErr.Fix
	}
	if problem != "" {
		problem = strings.ToUpper(problem[:1]) + problem[1:]
	}
	fmt.Fprintf(os.Stderr, "\n  Warning: %s.\n  %s\n", problem, whoNeedsIt)
}

// requireDocker stops providers that need Docker as soon as the provider is
// picked, instead of at bootstrap.
func requireDocker(provider string, dockerErr error) error {
	if dockerErr == nil || provider == constants.CloudProviderBareMetal {
		return nil
	}
	return fmt.Errorf("%s clusters need Docker: %w", provider, dockerErr)
}

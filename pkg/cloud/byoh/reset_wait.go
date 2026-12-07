// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package byoh

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/Obmondo/kubeaid-cli/pkg/config"
)

// hostResetTimeout bounds how long `cluster delete` waits for BYOH to finish resetting the hosts.
// kubeadm reset alone took close to 3 minutes on a host whose Pods were slow to stop.
var hostResetTimeout = 15 * time.Minute

// WaitUntilHostsReset waits until no host in general.yaml runs a Kubernetes node any more.
//
// Cluster API counts a Machine as deleted once BYOH has started releasing its host, but the reset
// itself (kubeadm reset, then BYOH's uninstall script) runs on the host afterwards. `cluster delete`
// waits for it before deleting the management cluster : a host whose reset didn't finish keeps its
// node, and onboarding refuses it next time as belonging to another cluster. Hosts that can't be
// reached are skipped with a warning, since nothing can be checked on them.
func (b *BYOH) WaitUntilHostsReset(ctx context.Context) error {
	byohConfig := config.ParsedGeneralConfig.Cloud.BYOH
	if byohConfig == nil {
		return errors.New("cloud.byoh is not set in general.yaml")
	}

	var running, unreachable []string
	err := poll(ctx, hostResetTimeout, func() (bool, error) {
		running, unreachable = running[:0], unreachable[:0]
		for _, h := range hosts(byohConfig) {
			sess, err := b.dial(ctx, h)
			if err != nil {
				unreachable = append(unreachable, h.address)
				continue
			}
			_, err = sess.run(runsNodeQuery)
			_ = sess.Close()
			if err == nil {
				running = append(running, h.address)
			}
		}
		return len(running) == 0, nil
	}, "the BYOH hosts to be reset")

	if len(unreachable) > 0 {
		slog.WarnContext(ctx, "Couldn't check whether these BYOH hosts were reset, they're unreachable",
			slog.String("hosts", strings.Join(unreachable, ", ")),
		)
	}
	if err != nil && len(running) > 0 {
		return fmt.Errorf("%w: still running a Kubernetes node: %s (see /var/log/pf9/byoh/byoh-agent.log "+
			"on those hosts)", err, strings.Join(running, ", "))
	}
	return err
}

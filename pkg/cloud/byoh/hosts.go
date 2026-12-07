// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package byoh

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/Obmondo/kubeaid-cli/pkg/config"
	"github.com/Obmondo/kubeaid-cli/pkg/constants"
)

// host is one machine from general.yaml, with the pool it belongs to.
type host struct {
	address        string
	privateAddress string
	pool           string

	sshPort    uint
	privateKey string
}

// hosts lists every host in the BYOH config, control plane first, with the SSH settings that
// apply to it (the host's own, else the top-level ones).
func hosts(byohConfig *config.BYOHConfig) []host {
	resolve := func(h *config.BYOHHost, pool string) host {
		resolved := host{
			address: h.Address, privateAddress: h.PrivateAddress, pool: pool, sshPort: byohConfig.SSH.Port,
		}
		if byohConfig.SSH.SSHKeyPairConfig != nil {
			resolved.privateKey = byohConfig.SSH.PrivateKey
		}
		if h.SSH != nil {
			if h.SSH.Port != 0 {
				resolved.sshPort = h.SSH.Port
			}
			if h.SSH.SSHKeyPairConfig != nil {
				resolved.privateKey = h.SSH.PrivateKey
			}
		}
		return resolved
	}

	var all []host
	for _, h := range byohConfig.ControlPlane.Hosts {
		all = append(all, resolve(h, constants.BYOHControlPlanePool))
	}
	for _, nodeGroup := range byohConfig.NodeGroups {
		for _, h := range nodeGroup.Hosts {
			all = append(all, resolve(h, nodeGroup.Name))
		}
	}
	return all
}

// maxHostNameLength matches BYOH: a ByoHost is named "<host name>-<5 character suffix>", which
// has to fit in a 63 character DNS label.
const maxHostNameLength = 55

// normalizeHostName maps a machine's host name to the name BYOH uses for its ByoHost, Node and
// BootstrapKubeconfig, the same way the agent does (common/hostname.Normalize in BYOH).
func normalizeHostName(name string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(name))
	normalized = strings.ReplaceAll(normalized, "_", "-")
	normalized = strings.TrimSuffix(normalized, ".")

	if errs := validation.IsDNS1123Subdomain(normalized); len(errs) > 0 {
		return "", fmt.Errorf("host name %q normalizes to %q, which isn't a valid object name: %s",
			name, normalized, strings.Join(errs, "; "))
	}

	if len(normalized) > maxHostNameLength {
		normalized = strings.TrimRight(normalized[:maxHostNameLength], "-.")
	}
	return normalized, nil
}

// Inventory reads, over SSH, the host name of every host in general.yaml, without changing
// anything : what `cluster sync` compares against the registered ByoHosts to plan its changes.
func (b *BYOH) Inventory(ctx context.Context) (Inventory, error) {
	byohConfig := config.ParsedGeneralConfig.Cloud.BYOH
	if byohConfig == nil {
		return nil, errors.New("cloud.byoh is not set in general.yaml")
	}

	inventory := Inventory{}
	for _, h := range hosts(byohConfig) {
		sess, err := b.dial(ctx, h)
		if err != nil {
			return nil, err
		}
		rawHostName, err := sess.run("hostname")
		_ = sess.Close()
		if err != nil {
			return nil, fmt.Errorf("reading the host name of %s: %w", h.address, err)
		}
		hostName, err := normalizeHostName(rawHostName)
		if err != nil {
			return nil, fmt.Errorf("host %s: %w", h.address, err)
		}
		inventory[hostName] = h.pool
	}
	return inventory, nil
}

// UnregisteredHosts lists the hosts of the inventory with no ByoHost on the target cluster yet,
// as "<host name> (<pool>)".
func UnregisteredHosts(ctx context.Context, target Target, inventory Inventory) ([]string, error) {
	byoHosts := &unstructured.UnstructuredList{}
	byoHosts.SetGroupVersionKind(byoHostListGVK)
	if err := target.Client.List(ctx, byoHosts, client.InNamespace(target.Namespace)); err != nil {
		return nil, fmt.Errorf("listing ByoHosts: %w", err)
	}
	// A moved host is registered already, in its old pool : onboarding relabels it.
	moved := map[string]bool{}
	for _, move := range poolMoves(byoHosts.Items, inventory) {
		moved[move.HostName] = true
	}
	unregistered := Inventory{}
	for hostName, pool := range inventory {
		if !moved[hostName] {
			unregistered[hostName] = pool
		}
	}
	return missingByoHosts(byoHosts.Items, unregistered), nil
}

// PoolMove is a registered host that general.yaml now lists in another pool.
type PoolMove struct {
	ByoHost, HostName, From, To string
	// Attached is set when the host still runs a node of its old pool.
	Attached bool
}

// PoolMoves lists the registered hosts that general.yaml moved to another pool. It fails when a
// moved host still runs a node of its old pool : relabeling it would leave that node in the wrong
// pool.
func PoolMoves(ctx context.Context, target Target, inventory Inventory) ([]PoolMove, error) {
	byoHosts := &unstructured.UnstructuredList{}
	byoHosts.SetGroupVersionKind(byoHostListGVK)
	if err := target.Client.List(ctx, byoHosts, client.InNamespace(target.Namespace)); err != nil {
		return nil, fmt.Errorf("listing ByoHosts: %w", err)
	}
	moves := poolMoves(byoHosts.Items, inventory)

	var attached []string
	for _, move := range moves {
		if move.Attached {
			attached = append(attached, fmt.Sprintf("%s (%s -> %s)", move.HostName, move.From, move.To))
		}
	}
	if len(attached) > 0 {
		return nil, fmt.Errorf("these hosts run a node in the pool general.yaml moved them out of: %s. "+
			"Take them out of general.yaml and run 'kubeaid-cli cluster sync' to free them, then add them "+
			"to their new pool", strings.Join(attached, ", "))
	}
	return moves, nil
}

func poolMoves(byoHosts []unstructured.Unstructured, inventory Inventory) []PoolMove {
	var moves []PoolMove
	for _, byoHost := range byoHosts {
		from, ok := byoHost.GetLabels()[constants.BYOHPoolLabel]
		if !ok {
			continue
		}
		hostName := hostNameOf(byoHost.GetName(), inventory)
		to, listed := inventory[hostName]
		if !listed || to == from {
			continue
		}
		machine, _, _ := unstructured.NestedString(byoHost.Object, "status", "machineRef", "name")
		attached := machine != "" || byoHost.GetLabels()[byoMachineNameLabel] != ""
		moves = append(moves, PoolMove{
			ByoHost: byoHost.GetName(), HostName: hostName, From: from, To: to, Attached: attached,
		})
	}
	sort.Slice(moves, func(i, j int) bool { return moves[i].ByoHost < moves[j].ByoHost })
	return moves
}

// relabelMovedHosts puts the moved hosts' ByoHosts in their new pool. The agent only sets labels
// when it creates its ByoHost.
func relabelMovedHosts(ctx context.Context, target Target, inventory Inventory) error {
	moves, err := PoolMoves(ctx, target, inventory)
	if err != nil {
		return err
	}
	for _, move := range moves {
		byoHost := &unstructured.Unstructured{}
		byoHost.SetGroupVersionKind(byoHostListGVK.GroupVersion().WithKind("ByoHost"))
		byoHost.SetNamespace(target.Namespace)
		byoHost.SetName(move.ByoHost)
		patch := fmt.Appendf(nil, `{"metadata":{"labels":{%q:%q}}}`, constants.BYOHPoolLabel, move.To)
		if err := target.Client.Patch(ctx, byoHost, client.RawPatch(types.MergePatchType, patch)); err != nil {
			return fmt.Errorf("moving host %s from pool %s to %s: %w", move.HostName, move.From, move.To, err)
		}
	}
	return nil
}

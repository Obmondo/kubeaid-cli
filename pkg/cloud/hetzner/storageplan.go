// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package hetzner

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"sort"
	"strconv"

	"gopkg.in/yaml.v3"

	"github.com/Obmondo/kubeaid-cli/pkg/config"
	"github.com/Obmondo/kubeaid-cli/pkg/globals"
	"github.com/Obmondo/kubeaid-cli/pkg/storageplanner"
	"github.com/Obmondo/kubeaid-cli/pkg/storageplanner/storageplan"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/commandexecutor"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/logger"
)

func (h *Hetzner) GenerateStoragePlans(ctx context.Context, hetznerConfig *config.HetznerConfig) error {
	allStoragePlans := make(storageplan.StoragePlans)

	privateKey := hetznerConfig.SSHKeyPair.PrivateKey

	if config.ControlPlaneInHetznerBareMetal() {
		nodeGroupCtx := logger.AppendSlogAttributesToCtx(ctx, []slog.Attr{
			slog.String("node-group", "control-plane"),
		})

		storagePlans := make([]*storageplan.StoragePlan,
			len(hetznerConfig.ControlPlane.BareMetal.BareMetalHosts),
		)

		for i, host := range hetznerConfig.ControlPlane.BareMetal.BareMetalHosts {
			nodeCtx := logger.AppendSlogAttributesToCtx(nodeGroupCtx, []slog.Attr{
				slog.String("server-id", host.ServerID),
			})

			// Pass VG0.Size (the whole VG footprint), not RootVolumeSize:
			// the on-node planner (`kubeaid-storagectl plan execute
			// --os-size {{ vg0.size }}` in the chart's preKubeadm script)
			// reserves the full VG, and unused VG space is LVM headroom —
			// not capacity Ceph/ZFS can claim — so reserving less here
			// over-reports Ceph capacity in the operator prompt.
			// The ZFS size is the control-plane's own: the chart passes
			// `--zfs-pool-size {{ controlPlane.bareMetal.zfs.size }}`.
			sp, err := h.generateStoragePlan(nodeCtx,
				host,
				privateKey,
				hetznerConfig.BareMetal.InstallImage.VG0.Size,
				hetznerConfig.ControlPlane.BareMetal.ZFS.Size,
			)
			if err != nil {
				return fmt.Errorf("control-plane server %s: %w", host.ServerID, err)
			}
			storagePlans[i] = sp

			host.WWNs = collectAndSortWWNs(sp.OS)
		}

		if err := storageplan.CheckStoragePlansAlike(storagePlans); err != nil {
			return fmt.Errorf("control-plane storage plans aren't alike: %w", err)
		}

		allStoragePlans["control-plane"] = storagePlans
		hetznerConfig.ControlPlane.BareMetal.StoragePlan = *storagePlans[0]
	}

	for _, nodeGroup := range hetznerConfig.NodeGroups.BareMetal {
		nodeGroupCtx := logger.AppendSlogAttributesToCtx(ctx, []slog.Attr{
			slog.String("node-group", nodeGroup.Name),
		})

		storagePlans := make([]*storageplan.StoragePlan, len(nodeGroup.BareMetalHosts))

		for i, host := range nodeGroup.BareMetalHosts {
			nodeCtx := logger.AppendSlogAttributesToCtx(nodeGroupCtx, []slog.Attr{
				slog.String("server-id", host.ServerID),
			})

			// Same VG0.Size vs RootVolumeSize rationale as the
			// control-plane branch above — see that comment for the
			// "prompt over-reports Ceph" failure mode this avoids.
			// The ZFS size is the node-group's own, as the chart passes it.
			sp, err := h.generateStoragePlan(nodeCtx,
				host,
				privateKey,
				hetznerConfig.BareMetal.InstallImage.VG0.Size,
				nodeGroup.ZFS.Size,
			)
			if err != nil {
				return fmt.Errorf("node-group %s server %s: %w", nodeGroup.Name, host.ServerID, err)
			}
			storagePlans[i] = sp

			host.WWNs = collectAndSortWWNs(sp.OS)
		}

		if err := storageplan.CheckStoragePlansAlike(storagePlans); err != nil {
			return fmt.Errorf("node-group %s storage plans aren't alike: %w", nodeGroup.Name, err)
		}

		allStoragePlans[nodeGroup.Name] = storagePlans
		nodeGroup.StoragePlan = *storagePlans[0]
	}

	allStoragePlans.GetApproval(ctx)

	// Persist the operator-approved ZFS pool sizes into general.yaml so
	// the file ends up self-describing — a subsequent re-run sees explicit
	// `zfs.size: <N>` values rather than relying on inheritance and the
	// struct's default:"220" tag to refill them. Idempotent: each key is
	// overwritten with the value it was parsed / inherited as.
	if err := persistApprovedZFSSizes(ctx, hetznerConfig); err != nil {
		return fmt.Errorf("persisting approved ZFS pool sizes to general.yaml: %w", err)
	}
	return nil
}

// collectAndSortWWNs extracts each disk's WWN into a freshly-allocated
// slice and returns it sorted lexicographically.
//
// Why sort: the source slice (sp.OS) is filled in the order the
// allocator picked OS disks, which derives from lsblk's enumeration
// order on the node. Linux re-enumerates PCIe / NVMe devices on
// every boot, so the same two physical disks can come back as
// (nvme0n1, nvme1n1) on one boot and (nvme1n1, nvme0n1) on the next.
// Persisting WWNs in that volatile order made the rendered chart
// values churn on every kubeaid-cli re-run — the operator saw a
// noisy `- foo / + bar` diff against kubeaid-config that was a pure
// reordering with no semantic change. CAPH reads the list as a set
// (the WWNs are joined with "|" inside the RAID block), so sorting
// here is free and gives byte-stable renders across runs.
func collectAndSortWWNs(disks []*storageplan.Disk) []string {
	out := make([]string, 0, len(disks))
	for _, d := range disks {
		out = append(out, d.WWN)
	}
	sort.Strings(out)
	return out
}

// persistApprovedZFSSizes writes each position's own zfs.size into
// general.yaml: top-level cloud.hetzner.bareMetal (the inherited
// default), cloud.hetzner.controlPlane.bareMetal (read by the chart's
// KubeadmControlPlane) and every cloud.hetzner.nodeGroups.bareMetal[i]
// (read by the chart's per-host KubeadmConfig). These are the sizes the
// storage plans were generated and approved with, so a per-group size
// set in general.yaml is kept, never overwritten by another position's.
//
// yaml.Node tree manipulation (rather than re-marshalling the parsed
// struct) preserves the file's existing comments — most notably the
// `# Robot main IP: …` annotations alongside each bareMetalHost — and
// the operator's key ordering.
func persistApprovedZFSSizes(ctx context.Context, hetznerConfig *config.HetznerConfig) error {
	path := globals.GeneralConfigFilePath()
	body, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("reading %s: %w", path, err)
	}

	var root yaml.Node
	if err := yaml.Unmarshal(body, &root); err != nil {
		return fmt.Errorf("parsing %s: %w", path, err)
	}
	if len(root.Content) == 0 || root.Content[0].Kind != yaml.MappingNode {
		return fmt.Errorf("%s is not a YAML mapping", path)
	}

	hetzner := findYAMLChild(root.Content[0], "cloud", "hetzner")
	if hetzner == nil {
		return fmt.Errorf("cloud.hetzner not found in %s", path)
	}

	// Top-level bareMetal — required (it holds the inherited default).
	topBareMetal := findYAMLChild(hetzner, "bareMetal")
	if topBareMetal == nil {
		return fmt.Errorf("cloud.hetzner.bareMetal not found in %s", path)
	}
	upsertYAMLIntField(topBareMetal, "zfs", "size", hetznerConfig.BareMetal.ZFS.Size)

	// controlPlane.bareMetal — only present when the CP runs on bare metal.
	// Absent for hcloud-CP modes; skip silently rather than erroring.
	cpBareMetal := findYAMLChild(hetzner, "controlPlane", "bareMetal")
	if cpBareMetal != nil && hetznerConfig.ControlPlane.BareMetal != nil {
		upsertYAMLIntField(cpBareMetal, "zfs", "size", hetznerConfig.ControlPlane.BareMetal.ZFS.Size)
	}

	// nodeGroups.bareMetal[] — entries line up by index with the parsed
	// slice, which yaml.Unmarshal filled in file order. hcloud-only configs
	// have no bareMetal sequence here, so the range below is a no-op.
	ngBareMetal := findYAMLChild(hetzner, "nodeGroups", "bareMetal")
	if ngBareMetal != nil && ngBareMetal.Kind == yaml.SequenceNode {
		nodeGroups := hetznerConfig.NodeGroups.BareMetal
		for i, entry := range ngBareMetal.Content {
			if i >= len(nodeGroups) || nodeGroups[i] == nil || entry.Kind != yaml.MappingNode {
				continue
			}
			upsertYAMLIntField(entry, "zfs", "size", nodeGroups[i].ZFS.Size)
		}
	}

	out, err := yaml.Marshal(&root)
	if err != nil {
		return fmt.Errorf("marshalling %s: %w", path, err)
	}
	if err := os.WriteFile(path, out, 0o600); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}

	slog.InfoContext(ctx, "Persisted operator-approved ZFS pool sizes to general.yaml",
		slog.String("path", path))
	return nil
}

// findYAMLChild walks a yaml.MappingNode following the given key path
// and returns the leaf value node, or nil if any hop is missing or
// the wrong kind.
func findYAMLChild(node *yaml.Node, keys ...string) *yaml.Node {
	current := node
	for _, key := range keys {
		if current == nil || current.Kind != yaml.MappingNode {
			return nil
		}
		next := (*yaml.Node)(nil)
		for i := 0; i+1 < len(current.Content); i += 2 {
			if current.Content[i].Value == key {
				next = current.Content[i+1]
				break
			}
		}
		if next == nil {
			return nil
		}
		current = next
	}
	return current
}

// upsertYAMLIntField sets parent.outerKey.innerKey = value, creating
// the outer mapping and the inner scalar if either is absent. Used so
// persistApprovedZFSSizes can write `zfs: size: <N>` whether or not the
// `zfs:` block already exists under bareMetal.
func upsertYAMLIntField(parent *yaml.Node, outerKey, innerKey string, value int) {
	outer := (*yaml.Node)(nil)
	for i := 0; i+1 < len(parent.Content); i += 2 {
		if parent.Content[i].Value == outerKey {
			outer = parent.Content[i+1]
			break
		}
	}
	if outer == nil {
		outer = &yaml.Node{Kind: yaml.MappingNode}
		parent.Content = append(parent.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Value: outerKey},
			outer,
		)
	}

	valueStr := strconv.Itoa(value)
	for i := 0; i+1 < len(outer.Content); i += 2 {
		if outer.Content[i].Value == innerKey {
			outer.Content[i+1].Kind = yaml.ScalarNode
			outer.Content[i+1].Tag = "!!int"
			outer.Content[i+1].Value = valueStr
			return
		}
	}
	outer.Content = append(outer.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Value: innerKey},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: valueStr},
	)
}

func (h *Hetzner) generateStoragePlan(ctx context.Context,
	host *config.HetznerBareMetalHost,
	privateKey string,
	osSize,
	zfsPoolSize int,
) (*storageplan.StoragePlan, error) {
	address, err := h.getHetznerBareMetalServerIP(host.ServerID)
	if err != nil {
		return nil, fmt.Errorf("getting server IP: %w", err)
	}

	// Reuse the SSH connection isHBMSReachable opened during the
	// install-wait phase. Cache-hit ⇒ no new TCP+KEX, no new yubikey
	// touch. If the cache somehow missed (operator skipped the OS
	// install via idempotency, host SSH-reachable from the start),
	// the pool opens fresh and tells the operator with a touch hint;
	// the same connection then services every storage-plan command
	// (lsblk + ethtool + …) over its single authenticated channel.
	connection, err := h.sshPool.getOrOpen(ctx, address, privateKey,
		fmt.Sprintf("scan disks on Hetzner bare-metal server at %s", address),
	)
	if err != nil {
		return nil, fmt.Errorf("opening SSH connection to %s: %w", address, err)
	}

	commandExecutor := commandexecutor.NewSSHCommandExecutor(connection)

	sp, err := storageplanner.GenerateStoragePlan(ctx,
		host.ServerID,
		commandExecutor,
		osSize,
		zfsPoolSize,
	)
	if err != nil {
		return nil, fmt.Errorf("generating storage plan: %w", err)
	}

	return sp, nil
}

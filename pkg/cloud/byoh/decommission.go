// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package byoh

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/Obmondo/kubeaid-cli/pkg/config"
	"github.com/Obmondo/kubeaid-cli/pkg/constants"
)

// deleteMachineAnnotation makes Cluster API pick this Machine first when it scales its
// MachineDeployment or KubeadmControlPlane down.
const deleteMachineAnnotation = "cluster.x-k8s.io/delete-machine"

var (
	machineGVK    = schema.GroupVersionKind{Group: "cluster.x-k8s.io", Version: "v1beta2", Kind: "Machine"}
	byoMachineGVK = byoHostListGVK.GroupVersion().WithKind("ByoMachine")
)

// RemovedHost is a host registered with the cluster that general.yaml no longer lists.
type RemovedHost struct {
	ByoHost, HostName string
	Pool              string
	Machine           string
	// Address is where to SSH to : the IP the agent reported for the host's default interface.
	Address string
}

// RemovedHosts lists the ByoHosts on the target cluster that kubeaid-cli onboarded (they carry a
// pool label) but whose host isn't in the inventory any more.
func RemovedHosts(ctx context.Context, target Target, inventory Inventory) ([]RemovedHost, error) {
	byoHosts, err := listByoHosts(ctx, target.Client, target.Namespace)
	if err != nil {
		return nil, err
	}

	var removed []RemovedHost
	for _, byoHost := range byoHosts {
		pool, ok := byoHost.GetLabels()[constants.BYOHPoolLabel]
		if !ok {
			continue // Not onboarded by kubeaid-cli.
		}
		hostName := hostNameOf(byoHost.GetName(), inventory)
		if _, listed := inventory[hostName]; listed {
			continue
		}
		machine, err := machineOf(ctx, target, byoHost)
		if err != nil {
			return nil, err
		}
		removed = append(removed, RemovedHost{
			ByoHost:  byoHost.GetName(),
			HostName: hostName,
			Pool:     pool,
			Machine:  machine,
			Address:  defaultIP(byoHost),
		})
	}
	sort.Slice(removed, func(i, j int) bool { return removed[i].ByoHost < removed[j].ByoHost })
	return removed, nil
}

// machineOf returns the Machine a ByoHost runs, if any. BYOH labels the ByoHost with its ByoMachine
// as <namespace>.<name>, and the ByoMachine is owned by the Machine. Cluster API names the two the
// same, which is the fallback when the ByoMachine is already gone.
func machineOf(ctx context.Context, target Target, byoHost unstructured.Unstructured) (string, error) {
	label := byoHost.GetLabels()[byoMachineNameLabel]
	if label == "" {
		return "", nil
	}
	byoMachineName := strings.TrimPrefix(label, byoHost.GetNamespace()+".")

	byoMachine := &unstructured.Unstructured{}
	byoMachine.SetGroupVersionKind(byoMachineGVK)
	key := client.ObjectKey{Namespace: target.Namespace, Name: byoMachineName}
	if err := target.Client.Get(ctx, key, byoMachine); err != nil {
		if apierrors.IsNotFound(err) {
			return byoMachineName, nil
		}
		return "", fmt.Errorf("reading ByoMachine %s of ByoHost %s: %w", byoMachineName, byoHost.GetName(), err)
	}
	for _, owner := range byoMachine.GetOwnerReferences() {
		if owner.Kind == machineGVK.Kind {
			return owner.Name, nil
		}
	}
	return byoMachineName, nil
}

// hostNameOf strips the 5 character suffix the agent adds to a ByoHost name, unless the name is a
// listed host name already (agents without a per-host identity use the bare name).
func hostNameOf(byoHostName string, inventory Inventory) string {
	if _, ok := inventory[byoHostName]; ok {
		return byoHostName
	}
	if i := strings.LastIndex(byoHostName, "-"); i > 0 && len(byoHostName)-i == 6 {
		return byoHostName[:i]
	}
	return byoHostName
}

// defaultIP is the first IP of the ByoHost's default network interface, as its agent reports it.
func defaultIP(byoHost unstructured.Unstructured) string {
	interfaces, _, _ := unstructured.NestedSlice(byoHost.Object, "status", "network")
	for _, iface := range interfaces {
		fields, ok := iface.(map[string]any)
		if !ok || fields["isDefault"] != true {
			continue
		}
		addrs, _, _ := unstructured.NestedStringSlice(fields, "ipAddrs")
		for _, addr := range addrs {
			ip, _, _ := strings.Cut(addr, "/")
			if !strings.Contains(ip, ":") { // Prefer IPv4 : that's what general.yaml uses.
				return ip
			}
		}
	}
	return ""
}

// MarkForRemoval annotates the Machines of the removed hosts, so Cluster API deletes exactly those
// when the replicas go down (it would otherwise pick any Machine).
func MarkForRemoval(ctx context.Context, target Target, removed []RemovedHost) error {
	for _, host := range removed {
		if host.Machine == "" {
			continue
		}
		machine := &unstructured.Unstructured{}
		machine.SetGroupVersionKind(machineGVK)
		key := client.ObjectKey{Namespace: target.Namespace, Name: host.Machine}
		if err := target.Client.Get(ctx, key, machine); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			return fmt.Errorf("reading Machine %s of host %s: %w", host.Machine, host.HostName, err)
		}
		patch := client.MergeFrom(machine.DeepCopy())
		annotations := machine.GetAnnotations()
		if annotations == nil {
			annotations = map[string]string{}
		}
		annotations[deleteMachineAnnotation] = "true"
		machine.SetAnnotations(annotations)
		if err := target.Client.Patch(ctx, machine, patch); err != nil {
			return fmt.Errorf("marking Machine %s of host %s for deletion: %w", host.Machine, host.HostName, err)
		}
	}
	return nil
}

// DeleteMachines runs after the new replica counts are applied : when the replicas stay the same
// (a spare host takes over), no scale-down deletes the marked Machines. Cluster API counts a
// deleting Machine as a replica, so this never removes more nodes than the scale-down.
func DeleteMachines(ctx context.Context, target Target, removed []RemovedHost) error {
	for _, host := range removed {
		if host.Machine == "" {
			continue
		}
		machine := &unstructured.Unstructured{}
		machine.SetGroupVersionKind(machineGVK)
		machine.SetNamespace(target.Namespace)
		machine.SetName(host.Machine)
		if err := target.Client.Delete(ctx, machine); client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("deleting Machine %s of host %s: %w", host.Machine, host.HostName, err)
		}
	}
	return nil
}

// deadAfterFailedDials is how many dials in a row must fail before a removed host counts as dead :
// about a minute, so a host that's only rebooting or slow isn't given up on (and purged mid-reset).
const deadAfterFailedDials = 5

// WaitUntilReleased waits until none of the removed hosts is attached to a Machine any more : BYOH
// has run kubeadm reset and the uninstall script on them. Only the agent detaches a host, so a host
// whose ByoMachine is gone and that stays unreachable is let go of, with a warning.
func (b *BYOH) WaitUntilReleased(ctx context.Context, target Target, removed []RemovedHost) error {
	byohConfig := config.ParsedGeneralConfig.Cloud.BYOH
	if byohConfig == nil {
		return errNoBYOHConfig
	}

	unreachable := map[string]bool{}
	failedDials := map[string]int{}
	var attached []string
	err := poll(ctx, releaseTimeout, func() (bool, error) {
		attached = attached[:0]
		for _, removedHost := range removed {
			if unreachable[removedHost.HostName] {
				continue
			}
			byoMachine, err := byoMachineOf(ctx, target, removedHost.ByoHost)
			switch {
			case err != nil:
				return false, err
			case byoMachine == "":
				continue
			}

			byoMachineGone, err := isGone(ctx, target, byoMachineGVK, byoMachine)
			if err != nil {
				return false, err
			}
			if byoMachineGone {
				if b.reachable(ctx, removedHostSSH(byohConfig, removedHost)) {
					failedDials[removedHost.HostName] = 0
				} else if failedDials[removedHost.HostName]++; failedDials[removedHost.HostName] >= deadAfterFailedDials {
					slog.WarnContext(ctx, "Removed host is unreachable : not waiting for its reset",
						slog.String("host", removedHost.HostName), slog.String("address", removedHost.Address))
					unreachable[removedHost.HostName] = true
					continue
				}
			}
			attached = append(attached, removedHost.HostName)
		}
		return len(attached) == 0, nil
	}, "the removed hosts to be released")
	if err != nil && len(attached) > 0 {
		return fmt.Errorf("%w: still attached: %s", err, strings.Join(attached, ", "))
	}
	return err
}

// byoMachineOf returns the ByoMachine a ByoHost is attached to, if any.
func byoMachineOf(ctx context.Context, target Target, byoHostName string) (string, error) {
	byoHost := &unstructured.Unstructured{}
	byoHost.SetGroupVersionKind(byoHostGVK)
	err := target.Client.Get(ctx, client.ObjectKey{Namespace: target.Namespace, Name: byoHostName}, byoHost)
	if err != nil {
		return "", client.IgnoreNotFound(err)
	}
	name, _, _ := unstructured.NestedString(byoHost.Object, "status", "machineRef", "name")
	return name, nil
}

func isGone(ctx context.Context, target Target, gvk schema.GroupVersionKind, name string) (bool, error) {
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(gvk)
	err := target.Client.Get(ctx, client.ObjectKey{Namespace: target.Namespace, Name: name}, obj)
	if apierrors.IsNotFound(err) {
		return true, nil
	}
	return false, err
}

func (b *BYOH) reachable(ctx context.Context, h host) bool {
	sess, err := b.dial(ctx, h)
	if err != nil {
		return false
	}
	_ = sess.Close()
	return true
}

// removedHostSSH is how to reach a host general.yaml no longer lists : at the address its agent
// last reported, with the top-level SSH settings (its own are gone with it).
func removedHostSSH(byohConfig *config.BYOHConfig, removed RemovedHost) host {
	h := host{address: removed.Address, sshPort: byohConfig.SSH.Port}
	if byohConfig.SSH.SSHKeyPairConfig != nil {
		h.privateKey = byohConfig.SSH.PrivateKey
	}
	return h
}

// Decommission takes released hosts out for good : purges the BYOH agent over SSH, then deletes
// their ByoHost and the BootstrapKubeconfig kubeaid-cli issued for them. A host that can't be
// reached is still removed from the cluster, with a warning to purge its agent by hand.
func (b *BYOH) Decommission(ctx context.Context, target Target, removed []RemovedHost) error {
	byohConfig := config.ParsedGeneralConfig.Cloud.BYOH
	if byohConfig == nil {
		return errNoBYOHConfig
	}

	for _, host := range removed {
		// Still attached : WaitUntilReleased gave up on it as dead, so BYOH never reset it. Purging
		// the agent of a host that comes back would leave its node half torn down.
		byoMachine, err := byoMachineOf(ctx, target, host.ByoHost)
		switch {
		case err != nil:
			return err
		case byoMachine != "":
			slog.WarnContext(ctx, "Removed host was unreachable, so BYOH didn't reset it : once you can reach it, "+
				"run `kubeadm reset -f` and `dpkg --purge pf9-byohost-agent` on it",
				slog.String("host", host.HostName), slog.String("address", host.Address))
		default:
			if err := b.purgeAgent(ctx, byohConfig, target, host); err != nil {
				slog.WarnContext(ctx, "Couldn't purge the BYOH agent (tried the top-level SSH settings : the host's own "+
					"are gone from general.yaml) : run `dpkg --purge pf9-byohost-agent` on the host",
					slog.String("host", host.HostName), slog.String("address", host.Address),
					slog.String("error", err.Error()))
			}
		}

		for _, object := range []struct {
			kind schema.GroupVersionKind
			name string
		}{
			{byoHostGVK, host.ByoHost},
			{bootstrapKubeconfigGVK, "kubeaid-" + host.HostName},
		} {
			obj := &unstructured.Unstructured{}
			obj.SetGroupVersionKind(object.kind)
			obj.SetNamespace(target.Namespace)
			obj.SetName(object.name)
			if err := target.Client.Delete(ctx, obj); client.IgnoreNotFound(err) != nil {
				return fmt.Errorf("deleting %s %s: %w", object.kind.Kind, object.name, err)
			}
		}
	}
	return nil
}

func (b *BYOH) purgeAgent(ctx context.Context, byohConfig *config.BYOHConfig, target Target, removed RemovedHost) error {
	if removed.Address == "" {
		return errors.New("its agent reported no IP address")
	}
	sess, err := b.dial(ctx, removedHostSSH(byohConfig, removed))
	if err != nil {
		return err
	}
	defer sess.Close()

	// The address is the last one the agent reported : DHCP may have handed it to another host since.
	hostName, err := readHostName(sess)
	if err != nil {
		return err
	}
	if hostName != removed.HostName {
		return fmt.Errorf("%s is now host %s, not %s : left it alone", removed.Address, hostName, removed.HostName)
	}
	// Host names repeat across clusters : the host must also be one of this cluster's.
	server, ours, err := agentTalksTo(sess, target)
	if err != nil {
		return err
	}
	if !ours {
		return fmt.Errorf("%s is now a host of another cluster (its agent talks to %s) : left it alone",
			removed.Address, server)
	}

	if _, err := sess.run(purgeAgentCommand); err != nil {
		return fmt.Errorf("purging the agent package: %w", err)
	}
	// What onboarding added besides the package : the privateAddress kubelet drop-in.
	if _, err := sess.run(removeNodeIPDropInCommand); err != nil {
		return fmt.Errorf("removing the kubelet node IP drop-in: %w", err)
	}
	return nil
}

// purgeAgentCommand removes the agent package, waiting for the dpkg lock like the install does.
var purgeAgentCommand = fmt.Sprintf(
	"DEBIAN_FRONTEND=noninteractive apt-get -o DPkg::Lock::Timeout=%d purge -y -q pf9-byohost-agent",
	dpkgLockTimeoutSeconds)

const removeNodeIPDropInCommand = "rm -rf /etc/kubeaid /etc/systemd/system/kubelet.service.d/20-kubeaid-node-ip.conf && " +
	"rmdir --ignore-fail-on-non-empty /etc/systemd/system/kubelet.service.d 2>/dev/null; systemctl daemon-reload"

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

var machineGVK = schema.GroupVersionKind{Group: "cluster.x-k8s.io", Version: "v1beta2", Kind: "Machine"}

// RemovedHost is a host registered with the cluster that general.yaml no longer lists.
type RemovedHost struct {
	// ByoHost name, and the host name it was registered under.
	ByoHost, HostName string
	Pool              string
	// Machine the host is attached to, if any.
	Machine string
	// Address is where to SSH to : the IP the agent reported for the host's default interface.
	Address string
}

// RemovedHosts lists the ByoHosts on the target cluster that kubeaid-cli onboarded (they carry a
// pool label) but whose host isn't in the inventory any more.
func RemovedHosts(ctx context.Context, target Target, inventory Inventory) ([]RemovedHost, error) {
	byoHosts := &unstructured.UnstructuredList{}
	byoHosts.SetGroupVersionKind(byoHostListGVK)
	if err := target.Client.List(ctx, byoHosts, client.InNamespace(target.Namespace)); err != nil {
		return nil, fmt.Errorf("listing ByoHosts: %w", err)
	}

	var removed []RemovedHost
	for _, byoHost := range byoHosts.Items {
		pool, ok := byoHost.GetLabels()[constants.BYOHPoolLabel]
		if !ok {
			continue // Not onboarded by kubeaid-cli.
		}
		hostName := hostNameOf(byoHost.GetName(), inventory)
		if _, listed := inventory[hostName]; listed {
			continue
		}
		removed = append(removed, RemovedHost{
			ByoHost:  byoHost.GetName(),
			HostName: hostName,
			Pool:     pool,
			Machine:  byoHost.GetLabels()[byoMachineNameLabel],
			Address:  defaultIP(byoHost),
		})
	}
	sort.Slice(removed, func(i, j int) bool { return removed[i].ByoHost < removed[j].ByoHost })
	return removed, nil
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

// DeleteMachines deletes the Machines of the removed hosts. Run it once the new replica counts are
// applied : a scale-down picks the marked Machines already, but when the replicas stay the same
// (a spare host takes over) nothing else deletes them. Cluster API counts a deleting Machine as
// a replica, so this never removes more nodes than the scale-down.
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

// WaitUntilReleased waits until none of the removed hosts is attached to a Machine any more : BYOH
// has run kubeadm reset and the uninstall script on them.
func WaitUntilReleased(ctx context.Context, target Target, removed []RemovedHost) error {
	var attached []string
	err := poll(ctx, releaseTimeout, func() (bool, error) {
		attached = attached[:0]
		for _, host := range removed {
			byoHost := &unstructured.Unstructured{}
			byoHost.SetGroupVersionKind(byoHostListGVK.GroupVersion().WithKind("ByoHost"))
			err := target.Client.Get(ctx, client.ObjectKey{Namespace: target.Namespace, Name: host.ByoHost}, byoHost)
			switch {
			case apierrors.IsNotFound(err):
				continue
			case err != nil:
				return false, err
			}
			if name, _, _ := unstructured.NestedString(byoHost.Object, "status", "machineRef", "name"); name != "" {
				attached = append(attached, host.HostName)
			}
		}
		return len(attached) == 0, nil
	}, "the removed hosts to be released")
	if err != nil && len(attached) > 0 {
		return fmt.Errorf("%w: still attached: %s", err, strings.Join(attached, ", "))
	}
	return err
}

// Decommission takes released hosts out for good : purges the BYOH agent over SSH, then deletes
// their ByoHost and the BootstrapKubeconfig kubeaid-cli issued for them. A host that can't be
// reached is still removed from the cluster, with a warning to purge its agent by hand.
func (b *BYOH) Decommission(ctx context.Context, target Target, removed []RemovedHost) error {
	byohConfig := config.ParsedGeneralConfig.Cloud.BYOH
	if byohConfig == nil {
		return errors.New("cloud.byoh is not set in general.yaml")
	}

	for _, host := range removed {
		if err := b.purgeAgent(ctx, byohConfig, host); err != nil {
			slog.WarnContext(ctx, "Couldn't purge the BYOH agent : run `dpkg --purge pf9-byohost-agent` on the host",
				slog.String("host", host.HostName), slog.String("address", host.Address),
				slog.String("error", err.Error()))
		}

		for _, object := range []struct {
			kind schema.GroupVersionKind
			name string
		}{
			{byoHostListGVK.GroupVersion().WithKind("ByoHost"), host.ByoHost},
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

func (b *BYOH) purgeAgent(ctx context.Context, byohConfig *config.BYOHConfig, removed RemovedHost) error {
	if removed.Address == "" {
		return errors.New("its agent reported no IP address")
	}
	h := host{address: removed.Address, sshPort: byohConfig.SSH.Port}
	if byohConfig.SSH.SSHKeyPairConfig != nil {
		h.privateKey = byohConfig.SSH.PrivateKey
	}

	sess, err := b.dial(ctx, h)
	if err != nil {
		return err
	}
	defer sess.Close()

	// The address is the last one the agent reported : DHCP may have handed it to another host since.
	rawHostName, err := sess.run("hostname")
	if err != nil {
		return fmt.Errorf("reading the host name: %w", err)
	}
	if hostName, err := normalizeHostName(rawHostName); err != nil || hostName != removed.HostName {
		return fmt.Errorf("%s is now host %q, not %s : left it alone", removed.Address, strings.TrimSpace(rawHostName),
			removed.HostName)
	}

	if _, err := sess.run("dpkg --purge pf9-byohost-agent"); err != nil {
		return fmt.Errorf("purging the agent package: %w", err)
	}
	// What onboarding added besides the package : the privateAddress kubelet drop-in.
	if _, err := sess.run(removeNodeIPDropInCommand); err != nil {
		return fmt.Errorf("removing the kubelet node IP drop-in: %w", err)
	}
	return nil
}

const removeNodeIPDropInCommand = "rm -rf /etc/kubeaid /etc/systemd/system/kubelet.service.d/20-kubeaid-node-ip.conf && " +
	"rmdir --ignore-fail-on-non-empty /etc/systemd/system/kubelet.service.d 2>/dev/null; systemctl daemon-reload"

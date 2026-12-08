// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package parser

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"regexp"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/Obmondo/kubeaid-cli/pkg/cloud/byoh"
	"github.com/Obmondo/kubeaid-cli/pkg/config"
	"github.com/Obmondo/kubeaid-cli/pkg/constants"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/logger"
)

// checkBYOHKubernetesBundle and listBYOHKubernetesBundles are replaced in tests.
var (
	checkBYOHKubernetesBundle = func(ctx context.Context, ref string) error {
		return byoh.CheckKubernetesBundle(ctx, byoh.DefaultBundleCheckClient, ref)
	}
	listBYOHKubernetesBundles = func(ctx context.Context, byohConfig *config.BYOHConfig) ([]string, error) {
		return byoh.SupportedKubernetesBundleVersions(ctx, byoh.DefaultBundleCheckClient,
			byohConfig.BundleRegistry, byohConfig.OS.Version, byohConfig.OS.Arch, constants.MinSupportedK8sVersion)
	}
)

// byohScriptSafe matches registry, image reference and host name characters : nothing a shell
// would expand inside double quotes.
var byohScriptSafe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@-]*$`)

// validateBYOHScriptValues checks the free-form values that go into the scripts run as root on
// the hosts.
func validateBYOHScriptValues(byohConfig *config.BYOHConfig) error {
	for field, value := range map[string]string{
		"cloud.byoh.bundleRegistry":                  byohConfig.BundleRegistry,
		"cloud.byoh.agentBundle":                     byohConfig.AgentBundle,
		"cloud.byoh.managementCluster.apiServerHost": byohConfig.ManagementCluster.APIServerHost,
	} {
		if value != "" && !byohScriptSafe.MatchString(value) {
			return fmt.Errorf("%s %q has characters a registry, image or host name can't have", field, value)
		}
	}
	return nil
}

// validateBYOHControlPlaneReplicas checks the control plane's replicas against its hosts.
func validateBYOHControlPlaneReplicas(controlPlane *config.BYOHControlPlane) error {
	if err := validateBYOHReplicas(controlPlane.Replicas, len(controlPlane.Hosts),
		"cloud.byoh.controlPlane"); err != nil {
		return err
	}
	// The control plane runs stacked etcd, so Cluster API refuses an even number of nodes : ArgoCD
	// couldn't apply the KubeadmControlPlane. Replicas default to the number of hosts, so adding a
	// spare host without setting replicas gets here too.
	if replicas := controlPlane.DesiredReplicas(); replicas%2 == 0 {
		return fmt.Errorf("the control plane would run %d nodes, but it needs an odd number (1, 3, 5), "+
			"since etcd runs on it : set cloud.byoh.controlPlane.replicas (hosts beyond it are spares)", replicas)
	}
	return nil
}

func validateBYOHConfig(ctx context.Context) error {
	byohConfig := config.ParsedGeneralConfig.Cloud.BYOH

	// NOTE : 'required' passes for an empty (non-nil) slice, which is what 'hosts: []' parses to.
	if len(byohConfig.ControlPlane.Hosts) == 0 {
		return errors.New(
			"no control-plane hosts found under cloud.byoh.controlPlane.hosts : at least one is required",
		)
	}

	if err := validateBYOHScriptValues(byohConfig); err != nil {
		return err
	}

	// kube-vip announces the endpoint as a virtual IP, so it can't be a DNS name.
	if net.ParseIP(byohConfig.ControlPlane.Endpoint.Host) == nil {
		return fmt.Errorf(
			"cloud.byoh.controlPlane.endpoint.host %q must be an IP address : kube-vip holds it as a virtual IP",
			byohConfig.ControlPlane.Endpoint.Host,
		)
	}

	addresses := map[string]string{}
	checkHosts := func(hosts []*config.BYOHHost, where string) error {
		for _, host := range hosts {
			if host.Address == byohConfig.ControlPlane.Endpoint.Host ||
				host.PrivateAddress == byohConfig.ControlPlane.Endpoint.Host {
				return fmt.Errorf("host %s in %s is also the control-plane endpoint : the endpoint must be a free IP",
					host.Address, where)
			}
			if other, ok := addresses[host.Address]; ok {
				return fmt.Errorf("host %s is listed in both %s and %s", host.Address, other, where)
			}
			addresses[host.Address] = where
		}
		return nil
	}
	if err := checkHosts(byohConfig.ControlPlane.Hosts, "controlPlane"); err != nil {
		return err
	}
	if err := validateBYOHControlPlaneReplicas(&byohConfig.ControlPlane); err != nil {
		return err
	}

	nodeGroupNames := map[string]bool{}
	for _, nodeGroup := range byohConfig.NodeGroups {
		// The name is also the host pool label value and part of the MachineDeployment's name.
		if errs := validation.IsDNS1123Label(nodeGroup.Name); len(errs) > 0 {
			return fmt.Errorf("cloud.byoh node group name %q : %v", nodeGroup.Name, errs)
		}
		if nodeGroup.Name == constants.BYOHControlPlanePool {
			return fmt.Errorf("cloud.byoh node group name %q is reserved for the control plane", nodeGroup.Name)
		}
		if nodeGroupNames[nodeGroup.Name] {
			return fmt.Errorf("cloud.byoh has two node groups named %q", nodeGroup.Name)
		}
		nodeGroupNames[nodeGroup.Name] = true

		if len(nodeGroup.Hosts) == 0 {
			return fmt.Errorf("cloud.byoh node group %q has no hosts : at least one is required", nodeGroup.Name)
		}
		if err := checkHosts(nodeGroup.Hosts, "node group "+nodeGroup.Name); err != nil {
			return err
		}
		if err := validateBYOHReplicas(nodeGroup.Replicas, len(nodeGroup.Hosts),
			"cloud.byoh node group "+nodeGroup.Name); err != nil {
			return err
		}
		if err := validateNodeGroup(&nodeGroup.NodeGroup); err != nil {
			return err
		}
	}

	if byohConfig.InstallsKubernetes() {
		return validateBYOHKubernetesBundle(ctx, byohConfig)
	}
	return nil
}

// validateBYOHKubernetesBundle fails when the registry says there's no Kubernetes bundle for the
// cluster's OS and version. When the registry can't be reached, it only warns: the hosts may
// reach a registry this machine can't.
func validateBYOHKubernetesBundle(ctx context.Context, byohConfig *config.BYOHConfig) error {
	ref := byoh.KubernetesBundleRef(byohConfig.BundleRegistry,
		byohConfig.OS.Version, byohConfig.OS.Arch, config.ParsedGeneralConfig.Cluster.K8sVersion)

	err := checkBYOHKubernetesBundle(ctx, ref)
	switch {
	case err == nil:
		return nil

	case errors.Is(err, byoh.ErrBundleNotFound):
		available := "none"
		if versions, listErr := listBYOHKubernetesBundles(ctx, byohConfig); listErr == nil && len(versions) > 0 {
			available = strings.Join(versions, ", ")
		}
		return fmt.Errorf(
			"%w : Platform9 publishes bundles for specific Kubernetes patch versions per Ubuntu release. "+
				"Available for Ubuntu %s : %s. Set cluster.k8sVersion to one of them, pick another "+
				"cloud.byoh.os.version, or set cloud.byoh.installKubernetes to false for golden images",
			err, byohConfig.OS.Version, available,
		)

	default:
		slog.WarnContext(ctx, "Couldn't check that the BYOH Kubernetes bundle exists",
			slog.String("bundle", ref), logger.Error(err))
		return nil
	}
}

// validateBYOHReplicas checks that replicas, when set, fits in the host pool : every node needs a
// host of its own.
func validateBYOHReplicas(replicas *uint, hosts int, where string) error {
	if replicas == nil {
		return nil
	}
	if *replicas == 0 || int(*replicas) > hosts {
		return fmt.Errorf("%s.replicas is %d, but it has %d hosts : it must be between 1 and the number of hosts",
			where, *replicas, hosts)
	}
	return nil
}

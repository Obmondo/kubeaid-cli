// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"time"

	"k8s.io/client-go/tools/clientcmd"

	"github.com/Obmondo/kubeaid-cli/pkg/config"
	"github.com/Obmondo/kubeaid-cli/pkg/constants"
	"github.com/Obmondo/kubeaid-cli/pkg/globals"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/kubernetes"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/kubernetes/k3d"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/logger"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/progress"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/ui"
)

// clusterReachableTimeout bounds the check that the cluster answers before
// the panel tells the operator to run kubectl against it.
const clusterReachableTimeout = 15 * time.Second

// printPostBootstrapNextSteps renders a "next steps" panel at the
// end of a managed-Keycloak VPN bootstrap. It tells the operator
// how to (1) sign in to Keycloak admin to create the first user,
// and (2) log in to NetBird using that user.
//
// keycloakAdminPassword is the live admin password read from the
// keycloak-admin Secret BEFORE the control-plane LB's public IP
// was disabled. Caller reads it while the cluster is still
// reachable from the operator's machine — once disable runs the
// kubeconfig points at a now-defunct public IP and operators not
// on the NetBird mesh can't fetch the password themselves. When
// the live read failed (empty string) the panel falls back to a
// kubectl command the operator has to run from inside the NAT
// gateway, which is much friendlier-than-broken but still extra
// work.
//
// elapsed is how long bootstrap took, rendered into the panel
// title. Zero (the default) prints the bare "Bootstrap complete"
// title without a duration — useful for callers that don't have
// a meaningful start time (tests, future workload-cluster paths).
//
// Managed-Keycloak VPN clusters get the Keycloak-admin + NetBird
// sign-in steps; every other cluster gets the general panel -
// kubeconfig access, the GitOps loop, day-2 upgrades and the ArgoCD
// dashboard - so no bootstrap ever ends without telling the
// operator what to do next.
//
// Writes directly to stdout (not slog) so the box characters and
// alignment survive — slog handlers would add timestamp prefixes
// to each line and break the box. Called after bar.Finish(), so
// there's no live spinner to clash with.
func printPostBootstrapNextSteps(ctx context.Context, keycloakAdminPassword string, elapsed time.Duration) {
	lines := vpnClusterNextStepsLines(keycloakAdminPassword)
	if lines == nil {
		kubeconfigPath := generalKubeconfigPath()
		reachErr := checkClusterReachableOnScreen(os.Stderr, func() error {
			return kubernetes.CheckClusterReachable(ctx, kubeconfigPath, clusterReachableTimeout)
		})
		if reachErr != nil {
			slog.WarnContext(ctx, "The cluster didn't answer with the kubeconfig the next steps use",
				slog.String("kubeconfig", kubeconfigPath), logger.Error(reachErr))
		}
		lines = generalNextStepsLines(ctx, kubeconfigPath, reachErr == nil)
	}

	title := "Bootstrap complete — next steps"
	if elapsed > 0 {
		title = "Bootstrap complete in " + progress.FormatDuration(elapsed) + " — next steps"
	}
	ui.PrintNextStepsBox(title, lines)
}

// checkClusterReachableOnScreen runs check with a line on screen saying
// what's being waited for, then erases the line. The bar is finished by
// now, so without it the terminal would sit silent for up to
// clusterReachableTimeout, as if hung.
func checkClusterReachableOnScreen(w io.Writer, check func() error) error {
	_, _ = fmt.Fprintf(w, "↻ Checking that the cluster answers (up to %s)", progress.FormatDuration(clusterReachableTimeout))
	err := check()
	_, _ = fmt.Fprint(w, "\033[2K\r")
	return err
}

// vpnClusterNextStepsLines returns the managed-Keycloak VPN panel content, or nil when the
// cluster isn't one (the credential it surfaces - the keycloak-admin Secret - only exists
// when kubeaid-cli rendered keycloakx itself).
func vpnClusterNextStepsLines(keycloakAdminPassword string) []string {
	if !config.VPNClusterEnabled() || !config.ManagedKeycloakEnabled() {
		return nil
	}
	cluster := config.ParsedGeneralConfig.Cluster
	if cluster.Keycloak == nil || cluster.NetBird == nil {
		return nil
	}
	keycloakDNS := cluster.Keycloak.DNS
	netbirdDNS := cluster.NetBird.DNS
	realm := cluster.Keycloak.Realm
	if keycloakDNS == "" || netbirdDNS == "" {
		return nil
	}

	lines := []string{
		"",
		"  1. Sign in to Keycloak admin and create a user",
		"",
	}
	lines = append(lines, ui.KeycloakAdminLoginLines(keycloakDNS, realm, keycloakAdminPassword)...)
	lines = append(
		lines,
		"",
		"  2. Join the NetBird mesh with that user",
		"",
		"       Dashboard https://"+netbirdDNS+"/",
		"       Sign-in   click \"Continue\" → Keycloak (confirms the user works)",
		"       Connect   netbird up --management-url https://"+netbirdDNS,
		"                 (opens a browser for Keycloak OIDC sign-in on first run)",
		"",
	)
	return lines
}

// generalKubeconfigPath is the kubeconfig the general panel tells the
// operator to use.
func generalKubeconfigPath() string {
	// The Local provider's K3D cluster is the user's cluster. Its kubeconfig
	// keeps the management path, so existing clusters keep working.
	if globals.CloudProviderName == constants.CloudProviderLocal {
		return constants.OutputPathManagementClusterHostKubeconfig
	}
	return constants.OutputPathMainClusterKubeconfig
}

// An existing cluster keeps the address it was created with, so read it from the kubeconfigs, not general.yaml.
func lanAccessLines(hostKubeconfigPath, lanKubeconfigPath string) []string {
	if globals.CloudProviderName != constants.CloudProviderLocal {
		return nil
	}
	lanAddress := config.ParsedGeneralConfig.Cloud.Local.LANAddress

	address := kubeconfigServerHost(lanKubeconfigPath)
	if address == "" {
		address = kubeconfigServerHost(hostKubeconfigPath)
	}

	switch {
	case address == "0.0.0.0":
		return []string{
			"       ⚠ An older kubeaid-cli created this cluster: its API listens on every network interface,",
			"         but this kubeconfig only works on this machine. Delete it and bootstrap again to fix that.",
		}

	case !k3d.IsLANHost(address):
		if lanAddress == "" {
			return nil
		}
		return []string{
			"       ⚠ This cluster was created before lanAddress was " + lanAddress + ", so only this machine reaches it.",
			"         Delete it and bootstrap again to use the LAN address.",
		}

	case address == lanAddress:
		return []string{"       Other machines on your LAN: use a copy of " + absolutePath(lanKubeconfigPath)}

	default:
		wanted := "lanAddress is no longer set"
		if lanAddress != "" {
			wanted = "not at lanAddress " + lanAddress
		}
		return []string{
			"       ⚠ This cluster still listens on the LAN at " + address + ", " + wanted + ".",
			"         Delete it and bootstrap again to change that. Until then other machines can use " +
				absolutePath(lanKubeconfigPath),
		}
	}
}

// kubeconfigServerHost is the server host in a kubeconfig, or "" when the file can't be read.
func kubeconfigServerHost(kubeconfigPath string) string {
	restConfig, err := clientcmd.BuildConfigFromFlags("", kubeconfigPath)
	if err != nil {
		return ""
	}
	serverURL, err := url.Parse(restConfig.Host)
	if err != nil {
		return ""
	}
	return serverURL.Hostname()
}

// generalNextStepsLines is the closing panel for every non-VPN cluster : how to talk to the
// cluster, where its state lives, and how day-2 changes flow. When the cluster didn't answer,
// it says so above the kubectl commands, and points at the log for why.
func generalNextStepsLines(ctx context.Context, kubeconfigPath string, clusterReachable bool) []string {
	lines := []string{
		"",
		"  1. Talk to the cluster",
		"",
	}
	if !clusterReachable {
		lines = append(lines, "       ⚠ The cluster didn't answer just now, so these commands may fail.")
		if globals.LogFilePath != "" {
			lines = append(lines, "         Why it failed is in the log: "+absolutePath(globals.LogFilePath))
		}
		lines = append(lines, "")
	}
	lines = append(lines,
		"       export KUBECONFIG="+absolutePath(kubeconfigPath),
		"       kubectl get nodes && kubectl get pods -A",
	)
	lines = append(lines, lanAccessLines(kubeconfigPath, constants.OutputPathManagementClusterLANKubeconfig)...)
	lines = append(lines,
		"",
		"  2. Manage everything via GitOps",
		"",
		"       Cluster state lives in "+config.ParsedGeneralConfig.Forks.KubeaidConfigFork.URL,
		"       Edit → PR → merge : ArgoCD reconciles it into the cluster",
		"",
		"  3. Day-2 changes",
		"",
		"       Bump cluster.k8sVersion in general.yaml, then run : kubeaid-cli cluster upgrade",
	)

	switch globals.CloudProviderName {
	// 'cluster sync' covers the changes ArgoCD can't make on its own.
	case constants.CloudProviderBareMetal:
		lines = append(lines,
			"       Other changes (kubelet, helm releases, hosts)     : kubeaid-cli cluster sync",
		)

	case constants.CloudProviderBYOH:
		lines = append(lines,
			"       Add / remove hosts, kubelet tuning                : kubeaid-cli cluster sync",
		)
		// Without clusterctl move the hosts' agents keep talking to the K3D management cluster.
		if getPivotFn(ctx).State != kubernetes.PivotStatePivoted {
			lines = append(lines,
				"       Keep this machine and its K3D management cluster running : the hosts' BYOH",
				"       agents and Cluster API depend on it",
			)
		}
	}

	return append(
		lines,
		"",
		"  4. ArgoCD dashboard",
		"",
		"       kubectl -n argocd port-forward svc/argocd-server 8080:443",
		"       kubectl -n argocd get secret argocd-initial-admin-secret -o jsonpath='{.data.password}' | base64 -d",
		"       Open https://localhost:8080  (user: admin)",
		"       The browser warns about ArgoCD's self-signed cert : continue past it",
		"",
	)
}

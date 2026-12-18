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
	"strings"
	"time"

	"k8s.io/client-go/tools/clientcmd"

	"github.com/Obmondo/clusteraid/pkg/config"
	"github.com/Obmondo/clusteraid/pkg/config/clusterdir"
	"github.com/Obmondo/clusteraid/pkg/constants"
	"github.com/Obmondo/clusteraid/pkg/globals"
	repourl "github.com/Obmondo/clusteraid/pkg/repository/url"
	"github.com/Obmondo/clusteraid/pkg/utils/kubernetes"
	"github.com/Obmondo/clusteraid/pkg/utils/kubernetes/k3d"
	"github.com/Obmondo/clusteraid/pkg/utils/logger"
	"github.com/Obmondo/clusteraid/pkg/utils/progress"
	"github.com/Obmondo/clusteraid/pkg/utils/ui"
)

// clusterReachableTimeout bounds the check that the cluster answers before
// the panel tells the operator to run kubectl against it.
const clusterReachableTimeout = 15 * time.Second

// printPostBootstrapNextSteps prints the closing screen: a box saying bootstrap is done, then the
// numbered next steps, with each command on its own line outside the box so it copies cleanly.
// Managed-Keycloak VPN clusters get the Keycloak and NetBird sign-in steps; every other cluster
// gets kubectl access, the ArgoCD dashboard, the GitOps loop and day-2 upgrades.
//
// keycloakAdminPassword was read from the keycloak-admin Secret before the control-plane LB's
// public IP was disabled, since the kubeconfig stops working after that. When the read failed
// it's "", and the screen shows the kubectl command to read it instead.
//
// elapsed goes in the box title; zero leaves the duration out. Writes to stdout, not slog, so
// no timestamp prefixes break the box. Called after bar.Finish(), so no spinner clashes with it.
func printPostBootstrapNextSteps(ctx context.Context, keycloakAdminPassword string, elapsed time.Duration) {
	if steps := vpnClusterNextSteps(keycloakAdminPassword, elapsed); steps != "" {
		fmt.Print(steps)
		return
	}

	kubeconfigPath := generalKubeconfigPath()
	reachErr := checkClusterReachableOnScreen(os.Stderr, func() error {
		return kubernetes.CheckClusterReachable(ctx, kubeconfigPath, clusterReachableTimeout)
	})
	if reachErr != nil {
		slog.WarnContext(ctx, "The cluster didn't answer with the kubeconfig the next steps use",
			slog.String("kubeconfig", kubeconfigPath), logger.Error(reachErr))
	}
	fmt.Print(generalNextSteps(ctx, kubeconfigPath, reachErr == nil, elapsed))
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

// vpnClusterNextSteps is the closing screen for a managed-Keycloak VPN cluster: create the first
// Keycloak user, then join the NetBird mesh with it. "" when the cluster isn't one (the credential it
// surfaces, the keycloak-admin Secret, only exists when clusteraid rendered keycloakx itself).
func vpnClusterNextSteps(keycloakAdminPassword string, elapsed time.Duration) string {
	if !config.VPNClusterEnabled() || !config.ManagedKeycloakEnabled() {
		return ""
	}
	general := config.ParsedGeneralConfig
	cluster := general.Cluster
	if cluster.Keycloak == nil || cluster.NetBird == nil {
		return ""
	}
	keycloakDNS, netbirdDNS, realm := cluster.Keycloak.DNS, cluster.NetBird.DNS, cluster.Keycloak.Realm
	if keycloakDNS == "" || netbirdDNS == "" {
		return ""
	}
	keycloakConsole := "https://" + keycloakDNS + "/auth/admin/"
	vpnRepoName, _ := repoLinks(general.Forks.KubeaidConfigFork.URL, general.Forks.KubeaidConfigFork.Directory)
	netbirdDashboard := "https://" + netbirdDNS + "/"

	title := "Bootstrap complete"
	if elapsed > 0 {
		title += " in " + progress.FormatDuration(elapsed)
	}
	box := ui.RenderDoneBox(title,
		boxField("Cluster", cluster.Name+" ("+globals.CloudProviderName+", VPN cluster)"),
		boxField("Keycloak", keycloakConsole),
		boxField("NetBird", netbirdDashboard),
		boxField("Config repo", vpnRepoName),
	)

	// The password was read while the cluster was still reachable. When that failed, the
	// operator reads it themselves, from somewhere that still reaches the cluster.
	signIn := ui.Step{
		Text:     "Sign in to " + keycloakConsole + " as " + constants.KeycloakAdminUsername + ", with this password:",
		Commands: []string{keycloakAdminPassword},
	}
	if keycloakAdminPassword == "" {
		signIn = ui.Step{
			Text: "Sign in to " + keycloakConsole + " as " + constants.KeycloakAdminUsername + ". Read the password with:",
			Commands: []string{fmt.Sprintf("kubectl get secret -n %s %s -o jsonpath='{.data.%s}' | base64 -d; echo",
				constants.NamespaceKeycloak, constants.SecretNameKeycloakAdmin, constants.SecretKeyKeycloakPassword)},
		}
	}

	steps := []ui.Step{
		signIn,
		{Text: `Create a user: in the "` + realm + `" realm, go to Users → Add user, then set its password under the Credentials tab.`},
		{Text: "Sign in to " + netbirdDashboard + ` with that user: click "Continue", which confirms the user works.`},
		{
			Text:     "Join this machine to the NetBird mesh:",
			Commands: []string{"netbird up --management-url https://" + netbirdDNS},
			Notes:    []string{"The first run opens a browser to sign in with Keycloak."},
		},
	}
	return "\n" + box + "\n\n" + ui.RenderSteps(steps)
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

// repoLinks names the config repo and the cluster's folder in it. On GitHub both are links to the
// web page, else the repo is its URL and the folder its path.
func repoLinks(repoURL, directory string) (repo, folder string) {
	folder = "k8s/" + directory + "/"
	parsed, err := repourl.Parse(repoURL)
	if err != nil || parsed.Host != "github.com" {
		return repoURL, folder + " in " + repoURL
	}
	name := parsed.Owner + "/" + parsed.Repository
	web := "https://github.com/" + name
	return ui.Link(web, name+" ↗"), ui.Link(web+"/tree/HEAD/"+folder, folder+" in "+name+" ↗")
}

// boxField is a row in the closing box: the label dimmed and padded, so the values line up.
func boxField(label, value string) string {
	return "  " + ui.Field(label, 13, value)
}

// upgradeStep says how this cluster moves to a new Kubernetes version, which depends on who runs the
// control plane: 'cluster upgrade' refuses a Local K3D cluster, and leaves EKS and AKS control planes to AWS and Azure.
func upgradeStep(command func(string) string, repoDirectory string) ui.Step {
	switch {
	case config.LocalK0sEnabled():
		// k0s upgrades in place, like the providers below.

	case globals.CloudProviderName == constants.CloudProviderLocal:
		// An existing K3D cluster keeps the image it was created with.
		return ui.Step{
			Text:     "Change the Kubernetes version: set cluster.k8sVersion in general.yaml, then delete the cluster and bootstrap again:",
			Commands: []string{command("cluster delete management"), command("cluster bootstrap")},
			Notes:    []string{"Your apps come back from kubeaid-config. Data stored inside the cluster doesn't."},
		}

	case config.EKSEnabled(), config.AKSEnabled():
		cloud := "AWS"
		if config.AKSEnabled() {
			cloud = "Azure"
		}
		return ui.Step{
			Text: "Upgrade Kubernetes: change global.kubernetes.version in k8s/" + repoDirectory +
				"/argocd-apps/values-capi-cluster.yaml and merge it. " + cloud + " upgrades the control plane and node groups.",
		}
	}

	step := ui.Step{
		Text:     "Upgrade Kubernetes: set cluster.k8sVersion in general.yaml, then run:",
		Commands: []string{command("cluster upgrade")},
	}
	if globals.CloudProviderName == constants.CloudProviderHetzner {
		step.Notes = []string{"Upgrades on Hetzner are still in progress, not ready for general use."}
	}
	return step
}

// lanAccessLines says how other machines on the LAN reach a Local cluster. Lines starting with ⚠ are a
// warning, the rest a hint. An existing cluster keeps the address it was created with, so read it from
// the kubeconfigs, not general.yaml.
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
			"⚠ An older clusteraid created this cluster: its API listens on every network interface,",
			"  but this kubeconfig only works on this machine. Delete it and bootstrap again to fix that.",
		}

	case !k3d.IsLANHost(address):
		if lanAddress == "" {
			return nil
		}
		return []string{
			"⚠ This cluster was created before lanAddress was " + lanAddress + ", so only this machine reaches it.",
			"  Delete it and bootstrap again to use the LAN address.",
		}

	case address == lanAddress:
		return []string{"Other machines on your LAN: use a copy of " + absolutePath(lanKubeconfigPath)}

	default:
		wanted := "lanAddress is no longer set"
		if lanAddress != "" {
			wanted = "not at lanAddress " + lanAddress
		}
		return []string{
			"⚠ This cluster still listens on the LAN at " + address + ", " + wanted + ".",
			"  Delete it and bootstrap again to change that. Until then other machines can use " +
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

// generalNextSteps is the closing screen for every non-VPN cluster: a box saying it's done, with
// anything to watch out for, then the steps in the order they're usually needed. The commands sit
// outside the box, so copying one picks up no border.
func generalNextSteps(ctx context.Context, kubeconfigPath string, clusterReachable bool, elapsed time.Duration) string {
	general := config.ParsedGeneralConfig
	repo := general.Forks.KubeaidConfigFork.URL
	kubeconfig := absolutePath(kubeconfigPath)

	title := "Bootstrap complete"
	if elapsed > 0 {
		title += " in " + progress.FormatDuration(elapsed)
	}
	repoName, folder := repoLinks(repo, general.Forks.KubeaidConfigFork.Directory)
	provider := globals.CloudProviderName
	if config.LocalK0sEnabled() {
		provider = constants.CloudProviderLocalK0sLabel
	}
	boxLines := []string{boxField("Cluster", general.Cluster.Name+" ("+provider+")")}
	if general.Cluster.K8sVersion != "" {
		boxLines = append(boxLines, boxField("Kubernetes", general.Cluster.K8sVersion))
	}
	boxLines = append(boxLines, boxField("Kubeconfig", kubeconfig), boxField("Config repo", repoName))
	// warn adds a warning to the box, in the warning colour.
	warn := func(lines ...string) {
		boxLines = append(boxLines, "")
		for _, line := range lines {
			boxLines = append(boxLines, "  "+ui.Warning(line))
		}
	}
	if !clusterReachable {
		warning := []string{"⚠ The cluster didn't answer just now, so the commands below may fail."}
		if globals.LogFilePath != "" {
			warning = append(warning, "  Why is in the log: "+absolutePath(globals.LogFilePath))
		}
		warn(warning...)
	}
	lanNotes := lanAccessLines(kubeconfigPath, constants.OutputPathManagementClusterLANKubeconfig)
	if len(lanNotes) > 0 && strings.HasPrefix(lanNotes[0], "⚠") {
		warn(lanNotes...)
		lanNotes = nil
	}
	// Without clusterctl move, the hosts' agents keep talking to the K3D management cluster.
	if globals.CloudProviderName == constants.CloudProviderBYOH && getPivotFn(ctx).State != kubernetes.PivotStatePivoted {
		warn("⚠ Keep this machine and its K3D management cluster running:",
			"  the hosts' BYOH agents and Cluster API depend on it.")
	}

	command := func(name string) string {
		return clusterdir.Command(name, globals.ConfigsDirectory, general.Cluster.Name)
	}
	steps := []ui.Step{
		{Text: "See how it's doing:", Commands: []string{command("cluster status")}},
		{
			Text:     "Use it with kubectl:",
			Commands: []string{"export KUBECONFIG=" + kubeconfig, "kubectl get pods -A"},
			Notes:    lanNotes,
		},
		{
			// port-forward holds the terminal, so the password comes first.
			Text: "Open the ArgoCD dashboard: print the admin password, then leave the port-forward running.",
			Commands: []string{
				"kubectl -n argocd get secret argocd-initial-admin-secret -o jsonpath='{.data.password}' | base64 -d; echo",
				"kubectl -n argocd port-forward svc/argocd-server 8080:443",
			},
			Notes: []string{
				"Then open " + ui.Link("https://localhost:8080", "https://localhost:8080") + " and log in as admin.",
				"Your browser warns about ArgoCD's self-signed certificate: continue past it.",
			},
		},
		{
			Text: "Change the cluster through Git:",
			Body: []string{"     Edit " + folder + ", merge the pull request, and ArgoCD applies it."},
		},
	}
	steps = append(steps, upgradeStep(command, general.Forks.KubeaidConfigFork.Directory))

	// 'cluster sync' covers the changes ArgoCD can't make on its own.
	switch globals.CloudProviderName {
	case constants.CloudProviderBareMetal:
		steps = append(steps, ui.Step{
			Text: "Change the kubelet, Helm releases or hosts:", Commands: []string{command("cluster sync")},
		})
	case constants.CloudProviderBYOH:
		steps = append(steps, ui.Step{
			Text: "Add or remove hosts, or tune the kubelet:", Commands: []string{command("cluster sync")},
		})
	}

	return "\n" + ui.RenderDoneBox(title, boxLines...) + "\n\n" + ui.RenderSteps(steps)
}

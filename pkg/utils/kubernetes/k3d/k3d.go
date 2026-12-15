// Copyright 2025 Obmondo
// SPDX-License-Identifier: Apache-2.0

package k3d

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"

	"github.com/k3d-io/k3d/v5/cmd/cluster"
	k3dClient "github.com/k3d-io/k3d/v5/pkg/client"
	"github.com/k3d-io/k3d/v5/pkg/runtimes"
	k3dTypes "github.com/k3d-io/k3d/v5/pkg/types"
	coreV1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/version"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/Obmondo/kubeaid-cli/pkg/cloud/azure"
	"github.com/Obmondo/kubeaid-cli/pkg/config"
	"github.com/Obmondo/kubeaid-cli/pkg/config/parser"
	"github.com/Obmondo/kubeaid-cli/pkg/constants"
	"github.com/Obmondo/kubeaid-cli/pkg/globals"
	"github.com/Obmondo/kubeaid-cli/pkg/utils"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/logger"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/progress"
	templateUtils "github.com/Obmondo/kubeaid-cli/pkg/utils/templates"
)

//go:embed templates/*
var templates embed.FS

type (
	K3DConfigTemplateValues struct {
		Name,
		K8sVersion,
		K3sVersion string

		ControlPlaneHostname,
		ControlPlaneLBBootstrapPublicIP string

		// Empty keeps k3d's defaults.
		APIHostIP,
		APIHost string

		WorkloadIdentity *WorkloadIdentity

		// ExternalAPIServer publishes the Kubernetes API on a fixed port, with the given address in
		// its certificate, for machines outside this one to reach (BYOH hosts).
		ExternalAPIServer *ExternalAPIServer
	}

	ExternalAPIServer struct {
		Host string
		Port uint
		// BindIP is the address of this machine the API listens on.
		BindIP string
	}

	WorkloadIdentity struct {
		ServiceAccountIssuerURL,

		SSHPublicKeyFilePath,
		SSHPrivateKeyFilePath string
	}
)

type K3DRuntime interface {
	ClusterList(ctx context.Context) ([]*k3dTypes.Cluster, error)
	ClusterCreate(configPath string) error
	ClusterDelete(ctx context.Context, name string) error
	WriteKubeconfig(ctx context.Context, clusterName, outputPath string) error
}

type dockerK3DRuntime struct{}

func (dockerK3DRuntime) ClusterList(ctx context.Context) ([]*k3dTypes.Cluster, error) {
	return k3dClient.ClusterList(ctx, runtimes.Docker)
}

func (dockerK3DRuntime) ClusterCreate(configPath string) error {
	cmd := cluster.NewCmdClusterCreate()
	cmd.SetArgs([]string{"--config", configPath})

	// k3d's cluster create command prints help text (e.g. "kubectl cluster-info")
	// directly to stdout via fmt.Println, bypassing logrus. Temporarily redirect
	// stdout to suppress this output.
	origStdout := os.Stdout
	os.Stdout, _ = os.Open(os.DevNull)
	err := cmd.Execute()
	os.Stdout = origStdout
	return err
}

// Through k3d's library: its delete command exits the process on any error.
func (dockerK3DRuntime) ClusterDelete(ctx context.Context, name string) error {
	k3dCluster, err := k3dClient.ClusterGet(ctx, runtimes.Docker, &k3dTypes.Cluster{Name: name})
	if errors.Is(err, k3dClient.ClusterGetNoNodesFoundError) {
		return nil
	}
	if err != nil {
		return err
	}

	err = k3dClient.ClusterDelete(ctx, runtimes.Docker, k3dCluster, k3dTypes.ClusterDeleteOpts{SkipRegistryCheck: false})
	if err != nil {
		return err
	}

	// Creating it added it to the default kubeconfig, as k3d does unless told not to.
	if err := k3dClient.KubeconfigRemoveClusterFromDefaultConfig(ctx, k3dCluster); err != nil {
		slog.WarnContext(ctx, "Failed removing the k3d cluster from the default kubeconfig", logger.Error(err))
	}
	return nil
}

func (dockerK3DRuntime) WriteKubeconfig(ctx context.Context, clusterName, outputPath string) error {
	_, err := k3dClient.KubeconfigGetWrite(ctx, runtimes.Docker,
		&k3dTypes.Cluster{Name: clusterName},
		outputPath,
		&k3dClient.WriteKubeConfigOptions{OverwriteExisting: true},
	)
	return err
}

// DockerRuntime is the singleton production K3DRuntime.
var DockerRuntime K3DRuntime = dockerK3DRuntime{}

type createK3DClusterParams struct {
	Runtime                 K3DRuntime
	ConfigPath              string
	HostKubeconfigPath      string
	ContainerKubeconfigPath string
	// Empty unless the cluster can have a LAN address.
	LANKubeconfigPath string
}

/*
Does the following :

	(1) Creates a K3D cluster with the given name, if it doesn't already exist.

	(2) Creates 2 kubeconfig files, which can be used to access the cluster, from inside the
	    KubeAid Bootstrap Script container, or from the user's host machine.

	(3) Ensures that each master node has the node-role.kubernetes.io/control-plane= label,
	    just like it is for a Vanilla Kubernetes cluster.

Keep in mind :

	The created K3D cluster and the KubeAid core container, must be running in the same network.
	Otherwise, access to the K3D cluster will break.

	(1) From inside the container, we can access the K3D cluster's API server using
	    https://k3d-management-cluster-server-0:6443.

	(2) And from outside the container, we can use the address in the host kubeconfig.
*/
func CreateK3DCluster(ctx context.Context, name string) error {
	params := &createK3DClusterParams{
		Runtime:                 DockerRuntime,
		ConfigPath:              constants.OutputPathManagementClusterK3DConfig,
		HostKubeconfigPath:      constants.OutputPathManagementClusterHostKubeconfig,
		ContainerKubeconfigPath: constants.OutputPathManagementClusterContainerKubeconfig,
	}
	if globals.CloudProviderName == constants.CloudProviderLocal {
		params.LANKubeconfigPath = constants.OutputPathManagementClusterLANKubeconfig
	}
	return createK3DClusterWithParams(ctx, name, params)
}

func createK3DClusterWithParams(ctx context.Context, name string, params *createK3DClusterParams) error {
	ctx = logger.AppendSlogAttributesToCtx(ctx, []slog.Attr{
		slog.String("cluster-name", name),
	})

	// Ensure that the K3D cluster is created.
	if err := createK3DCluster(ctx, name, params.ConfigPath, params.Runtime); err != nil {
		return fmt.Errorf("creating k3d cluster: %w", err)
	}

	// Ensure existence of the directory which'll contain the kubeconfig file.
	if err := utils.CreateIntermediateDirsForFile(params.HostKubeconfigPath); err != nil {
		return fmt.Errorf("creating intermediate dirs for k3d kubeconfig: %w", err)
	}

	// Create the K3D cluster's host kubeconfig.
	// Its API server address is where the API is published : 127.0.0.1 or lanAddress on Local,
	// BYOH's apiServerHost:apiServerPort, or else https://0.0.0.0:<random port>.
	if err := params.Runtime.WriteKubeconfig(ctx, name, params.HostKubeconfigPath); err != nil {
		return fmt.Errorf("writing k3d cluster kubeconfig: %w", err)
	}

	if err := splitLANKubeconfig(params.HostKubeconfigPath, params.LANKubeconfigPath, name); err != nil {
		return fmt.Errorf("writing LAN kubeconfig: %w", err)
	}

	// For management cluster's in-container kubeconfig, copy and modify the
	// server address to use the container-accessible endpoint.
	if err := writeContainerKubeconfig(params.HostKubeconfigPath, params.ContainerKubeconfigPath, name); err != nil {
		return fmt.Errorf("writing container kubeconfig: %w", err)
	}

	// Fix control-plane node labels: K3D sets
	// node-role.kubernetes.io/control-plane=true, but vanilla Kubernetes uses
	// an empty value. Some ArgoCD Apps rely on this label to get scheduled.
	if err := fixControlPlaneNodeLabelsFn(ctx, params.HostKubeconfigPath); err != nil {
		return fmt.Errorf("fixing control-plane node labels: %w", err)
	}

	return nil
}

// The CLI uses 127.0.0.1, so it keeps working if the LAN address changes or stops resolving.
func splitLANKubeconfig(hostPath, lanPath, clusterName string) error {
	if lanPath == "" {
		return nil
	}

	kubeConfig, err := clientcmd.LoadFromFile(hostPath)
	if err != nil {
		return fmt.Errorf("loading host kubeconfig %q: %w", hostPath, err)
	}
	cluster, ok := kubeConfig.Clusters["k3d-"+clusterName]
	if !ok {
		return nil
	}
	serverURL, err := url.Parse(cluster.Server)
	if err != nil {
		return fmt.Errorf("parsing server %q: %w", cluster.Server, err)
	}
	if !IsLANHost(serverURL.Hostname()) {
		if err := os.Remove(lanPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("removing old LAN kubeconfig: %w", err)
		}
		return nil
	}

	if err := utils.CreateIntermediateDirsForFile(lanPath); err != nil {
		return fmt.Errorf("creating intermediate dirs for LAN kubeconfig: %w", err)
	}
	if err := clientcmd.WriteToFile(*kubeConfig, lanPath); err != nil {
		return fmt.Errorf("writing LAN kubeconfig to %q: %w", lanPath, err)
	}

	cluster.Server = "https://" + net.JoinHostPort("127.0.0.1", serverURL.Port())
	return clientcmd.WriteToFile(*kubeConfig, hostPath)
}

// 0.0.0.0 counts as local: older clusters have it, and it only works on this machine.
func IsLANHost(host string) bool {
	switch host {
	case "", "0.0.0.0", "localhost":
		return false
	}
	ip := net.ParseIP(host)
	return ip == nil || !ip.IsLoopback()
}

// writeContainerKubeconfig copies the host kubeconfig to a container-accessible
// path and rewrites the cluster server to the K3D internal address.
func writeContainerKubeconfig(hostPath, containerPath, clusterName string) error {
	kubeConfig, err := clientcmd.LoadFromFile(hostPath)
	if err != nil {
		return fmt.Errorf("loading host kubeconfig %q: %w", hostPath, err)
	}

	clusterKey := "k3d-" + clusterName
	if cluster, ok := kubeConfig.Clusters[clusterKey]; ok {
		cluster.Server = fmt.Sprintf("https://k3d-%s-server-0:6443", clusterName)
	}

	if err := utils.CreateIntermediateDirsForFile(containerPath); err != nil {
		return fmt.Errorf("creating intermediate dirs for container kubeconfig: %w", err)
	}

	if err := clientcmd.WriteToFile(*kubeConfig, containerPath); err != nil {
		return fmt.Errorf("writing container kubeconfig to %q: %w", containerPath, err)
	}
	return nil
}

// fixControlPlaneNodeLabelsFn relabels control-plane nodes from
// "control-plane=true" (K3D default) to "control-plane=" (vanilla K8s).
var fixControlPlaneNodeLabelsFn = fixControlPlaneNodeLabels

func fixControlPlaneNodeLabels(ctx context.Context, kubeconfigPath string) error {
	kubeconfig, err := clientcmd.BuildConfigFromFlags("", kubeconfigPath)
	if err != nil {
		return fmt.Errorf("building config: %w", err)
	}

	s := runtime.NewScheme()
	_ = coreV1.AddToScheme(s)

	clusterClient, err := client.New(kubeconfig, client.Options{Scheme: s})
	if err != nil {
		return fmt.Errorf("creating client: %w", err)
	}

	var nodeList coreV1.NodeList
	if err := clusterClient.List(ctx, &nodeList, client.MatchingLabels{
		"node-role.kubernetes.io/control-plane": "true",
	}); err != nil {
		return fmt.Errorf("listing control-plane nodes: %w", err)
	}

	for i := range nodeList.Items {
		node := &nodeList.Items[i]
		node.Labels["node-role.kubernetes.io/control-plane"] = ""
		if err := clusterClient.Update(ctx, node); err != nil {
			return fmt.Errorf("updating node %q labels: %w", node.Name, err)
		}
	}
	return nil
}

// generateK3DClusterConfigFile writes the config of a K3D cluster running rancher/k3s:<k3sVersion>
// to configPath.
func generateK3DClusterConfigFile(ctx context.Context, clusterName, configPath, k3sVersion string) error {
	k3dConfigTemplateValues := &K3DConfigTemplateValues{
		Name:       clusterName,
		K3sVersion: k3sVersion,

		ControlPlaneHostname:            globals.ControlPlaneHostname,
		ControlPlaneLBBootstrapPublicIP: globals.ControlPlaneLBBootstrapPublicIP,
	}
	// On Local, only this machine reaches the API unless there's a LAN address.
	if globals.CloudProviderName == constants.CloudProviderLocal {
		k3dConfigTemplateValues.APIHostIP = "127.0.0.1"
		if lanAddress := config.ParsedGeneralConfig.Cloud.Local.LANAddress; lanAddress != "" {
			k3dConfigTemplateValues.APIHostIP = "0.0.0.0"
			k3dConfigTemplateValues.APIHost = lanAddress
		}
	}
	// AKS clusters skip the workload-identity mounts : CAPZ authenticates with
	// the AAD service principal directly, so the management cluster hosts no
	// service-account issuer.
	if globals.CloudProviderName == constants.CloudProviderAzure && !config.AKSEnabled() {
		workloadIdentityConfig := config.ParsedGeneralConfig.Cloud.Azure.WorkloadIdentity

		sshKeys := workloadIdentityConfig.OpenIDProviderSSHKeyPair
		pubKeyPath, err := utils.ToAbsolutePath(sshKeys.PublicKeyFilePath)
		if err != nil {
			return fmt.Errorf("canonicalizing OpenID provider SSH public key path: %w", err)
		}
		privKeyPath, err := utils.ToAbsolutePath(sshKeys.PrivateKeyFilePath)
		if err != nil {
			return fmt.Errorf("canonicalizing OpenID provider SSH private key path: %w", err)
		}

		saIssuerURL, err := azure.GetServiceAccountIssuerURL()
		if err != nil {
			return fmt.Errorf("getting Azure ServiceAccount issuer URL: %w", err)
		}

		k3dConfigTemplateValues.WorkloadIdentity = &WorkloadIdentity{
			ServiceAccountIssuerURL: saIssuerURL,

			SSHPublicKeyFilePath:  pubKeyPath,
			SSHPrivateKeyFilePath: privKeyPath,
		}
	}

	// The BYOH agent on every host talks to the management cluster's Kubernetes API.
	if byohConfig := config.ParsedGeneralConfig.Cloud.BYOH; byohConfig != nil {
		k3dConfigTemplateValues.ExternalAPIServer = &ExternalAPIServer{
			Host:   byohConfig.ManagementCluster.APIServerHost,
			Port:   byohConfig.ManagementCluster.APIServerPort,
			BindIP: apiBindIP(ctx, byohConfig.ManagementCluster.APIServerHost),
		}
	}

	k3dConfigAsBytes := templateUtils.ParseAndExecuteTemplate(ctx,
		&templates, constants.TemplateNameK3DConfig, k3dConfigTemplateValues,
	)

	k3dConfigFile, err := os.OpenFile(configPath,
		os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600,
	)
	if err != nil {
		return fmt.Errorf("opening k3d config file %s: %w", configPath, err)
	}
	defer k3dConfigFile.Close()

	if _, err = k3dConfigFile.Write(k3dConfigAsBytes); err != nil {
		return fmt.Errorf("writing k3d config to file: %w", err)
	}

	return nil
}

// apiBindIP is the address the management cluster's API listens on : only apiServerHost, the one
// the hosts use, when it's an address of this machine. Otherwise (a host name, or an address that
// NAT or a port forward maps to this machine), every address, as before.
func apiBindIP(ctx context.Context, apiServerHost string) string {
	const everyAddress = "0.0.0.0"

	ip := net.ParseIP(apiServerHost)
	if ip == nil || ip.To4() == nil { // k3d publishes the API on IPv4.
		return everyAddress
	}
	addrs, err := localInterfaceAddrs()
	if err != nil {
		slog.WarnContext(ctx, "Couldn't list this machine's addresses : the management cluster's API listens on all of them",
			logger.Error(err))
		return everyAddress
	}
	for _, addr := range addrs {
		if ipNet, ok := addr.(*net.IPNet); ok && ipNet.IP.Equal(ip) {
			return apiServerHost
		}
	}
	return everyAddress
}

// localInterfaceAddrs is a variable so tests can fake this machine's addresses.
var localInterfaceAddrs = net.InterfaceAddrs

// createK3DCluster writes the K3D config to configPath and creates the cluster, unless it exists.
// An existing cluster is reused as it is: its K3s image isn't looked up, and its config isn't
// rewritten.
func createK3DCluster(ctx context.Context, name, configPath string, rt K3DRuntime) error {
	exists, err := doesK3dClusterExist(ctx, name, rt)
	if err != nil {
		return fmt.Errorf("checking if k3d cluster exists: %w", err)
	}

	bar := progress.FromCtx(ctx)

	if exists {
		slog.InfoContext(ctx, "Skipped creating the K3D cluster, since it exists")
		bar.Substep("Using the existing k3d cluster " + name)
		return nil
	}

	k3sImage, imageNote, err := getK3sImage(ctx)
	if err != nil {
		return err
	}
	if err := generateK3DClusterConfigFile(ctx, name, configPath, k3sImage); err != nil {
		return fmt.Errorf("generating k3d cluster config file: %w", err)
	}

	slog.InfoContext(ctx, "Creating the K3D cluster", slog.String("k3sImage", k3sImage))

	if imageNote != "" {
		bar.Substep(imageNote)
	}
	release := bar.InProgress("Creating k3d cluster " + name + " (the first run downloads its images)")
	err = rt.ClusterCreate(configPath)
	release()
	if err != nil {
		return fmt.Errorf("creating k3d cluster: %w", err)
	}

	bar.Substep("Created k3d cluster " + name)
	return nil
}

// doesK3dClusterExist returns whether the given K3D cluster exists.
func doesK3dClusterExist(ctx context.Context, name string, rt K3DRuntime) (bool, error) {
	clusters, err := rt.ClusterList(ctx)
	if err != nil {
		return false, fmt.Errorf("listing k3d clusters: %w", err)
	}

	for _, c := range clusters {
		if c.Name == name {
			return true, nil
		}
	}
	return false, nil
}

// K3DClusterExists returns whether the named K3D cluster exists.
func K3DClusterExists(ctx context.Context, name string) (bool, error) {
	return doesK3dClusterExist(ctx, name, DockerRuntime)
}

// DeleteK3DCluster deletes the named K3D management cluster.
func DeleteK3DCluster(ctx context.Context, name string) error {
	return deleteK3DClusterWithRuntime(ctx, name, DockerRuntime)
}

// ConfiguredClusterName returns the k3d cluster's name in the k3d config file at configPath, or ""
// when there's no such file.
func ConfiguredClusterName(configPath string) (string, error) {
	content, err := os.ReadFile(configPath)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("reading k3d config %s: %w", configPath, err)
	}

	var k3dConfig struct {
		Metadata struct {
			Name string `json:"name"`
		} `json:"metadata"`
	}
	if err := yaml.Unmarshal(content, &k3dConfig); err != nil {
		return "", fmt.Errorf("parsing k3d config %s: %w", configPath, err)
	}
	if k3dConfig.Metadata.Name == "" {
		return "", fmt.Errorf("k3d config %s has no metadata.name", configPath)
	}
	return k3dConfig.Metadata.Name, nil
}

func deleteK3DClusterWithRuntime(ctx context.Context, name string, rt K3DRuntime) error {
	slog.InfoContext(ctx, "Deleting the K3D management cluster", slog.String("name", name))

	if err := rt.ClusterDelete(ctx, name); err != nil {
		return fmt.Errorf("deleting k3d cluster %s: %w", name, err)
	}

	return nil
}

// builtInK3sImagesFn returns the K3s images built into kubeaid-cli. Tests replace it.
var builtInK3sImagesFn = parser.BuiltInK3sImages

// k8sVersionPattern matches K8s versions like v1.36.7, capturing the minor version, 1.36.
var k8sVersionPattern = regexp.MustCompile(`^v(\d+\.\d+)\.\d+$`)

// getK3sImage returns the rancher/k3s tag the K3D cluster runs. On Local, that's the image of
// cluster.k8sVersion itself, so the cluster runs the version the prompt showed. A patch K3s has no
// image for, because it's newer than kubeaid-cli knows or K3s skipped it, runs the newest built-in
// patch of its minor version, with a note saying so. A minor version without built-in images is an
// error listing the versions this kubeaid-cli runs. Elsewhere the K3D cluster is the temporary
// management cluster, with its pinned image.
func getK3sImage(ctx context.Context) (tag, note string, err error) {
	if globals.CloudProviderName != constants.CloudProviderLocal {
		return constants.ManagementClusterK3sVersion, "", nil
	}

	images, err := builtInK3sImagesFn()
	if err != nil {
		return "", "", err
	}

	k8sVersion := config.ParsedGeneralConfig.Cluster.K8sVersion
	minorVersion := ""
	if parts := k8sVersionPattern.FindStringSubmatch(k8sVersion); parts != nil {
		minorVersion = parts[1]
	}
	image, ok := images[minorVersion]
	if !ok {
		return "", "", fmt.Errorf("this kubeaid-cli runs Kubernetes %s on Local; "+
			"set cluster.k8sVersion to one of them, or update kubeaid-cli", joinK8sVersions(images))
	}
	if tag, ok := image.Tags[k8sVersion]; ok {
		return tag, "", nil
	}

	note = fmt.Sprintf("Running Kubernetes %s, the newest %s patch built into kubeaid-cli: K3s has no image for %s",
		image.K8sVersion, "v"+minorVersion, k8sVersion)
	slog.InfoContext(ctx, "K3s has no image for the K8s version general.yaml asks for, running the newest built-in patch",
		slog.String("k8sVersion", k8sVersion), slog.String("k3sImage", image.Tag))
	return image.Tag, note, nil
}

// joinK8sVersions lists the K8s versions the given K3s images run, oldest first, like
// "v1.35.11, v1.36.7 or v1.37.3".
func joinK8sVersions(images map[string]parser.K3sImage) string {
	versions := make([]string, 0, len(images))
	for _, image := range images {
		versions = append(versions, image.K8sVersion)
	}
	sort.Slice(versions, func(i, j int) bool {
		return version.MustParseSemantic(versions[i]).LessThan(version.MustParseSemantic(versions[j]))
	})

	if len(versions) < 2 {
		return strings.Join(versions, "")
	}
	return strings.Join(versions[:len(versions)-1], ", ") + " or " + versions[len(versions)-1]
}

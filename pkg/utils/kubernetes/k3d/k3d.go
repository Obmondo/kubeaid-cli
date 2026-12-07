// Copyright 2025 Obmondo
// SPDX-License-Identifier: Apache-2.0

package k3d

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/k3d-io/k3d/v5/cmd/cluster"
	k3dClient "github.com/k3d-io/k3d/v5/pkg/client"
	"github.com/k3d-io/k3d/v5/pkg/runtimes"
	k3dTypes "github.com/k3d-io/k3d/v5/pkg/types"
	coreV1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/Obmondo/kubeaid-cli/pkg/cloud/azure"
	"github.com/Obmondo/kubeaid-cli/pkg/config"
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

		WorkloadIdentity *WorkloadIdentity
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

	(2) And from outside the container, we can use https://0.0.0.0:<whatever the random port is>.
*/
func CreateK3DCluster(ctx context.Context, name string) error {
	return createK3DClusterWithParams(ctx, name, &createK3DClusterParams{
		Runtime:                 DockerRuntime,
		ConfigPath:              constants.OutputPathManagementClusterK3DConfig,
		HostKubeconfigPath:      constants.OutputPathManagementClusterHostKubeconfig,
		ContainerKubeconfigPath: constants.OutputPathManagementClusterContainerKubeconfig,
	})
}

func createK3DClusterWithParams(ctx context.Context, name string, params *createK3DClusterParams) error {
	ctx = logger.AppendSlogAttributesToCtx(ctx, []slog.Attr{
		slog.String("cluster-name", name),
	})

	// Generate the K3D cluster config file.
	k3sVersion, err := generateK3DClusterConfigFile(ctx, name, params.ConfigPath)
	if err != nil {
		return fmt.Errorf("generating k3d cluster config file: %w", err)
	}

	// Ensure that the K3D cluster is created.
	if err := createK3DCluster(ctx, name, params.ConfigPath, olderK3sPatchNote(k3sVersion), params.Runtime); err != nil {
		return fmt.Errorf("creating k3d cluster: %w", err)
	}

	// Ensure existence of the directory which'll contain the kubeconfig file.
	if err := utils.CreateIntermediateDirsForFile(params.HostKubeconfigPath); err != nil {
		return fmt.Errorf("creating intermediate dirs for k3d kubeconfig: %w", err)
	}

	// Create the K3D management cluster's host kubeconfig.
	// Use https://0.0.0.0:<whatever the random port is> as the API server address.
	if err := params.Runtime.WriteKubeconfig(ctx, name, params.HostKubeconfigPath); err != nil {
		return fmt.Errorf("writing k3d cluster kubeconfig: %w", err)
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

// generateK3DClusterConfigFile writes the K3D config to configPath, and
// returns the K3s version it uses.
func generateK3DClusterConfigFile(ctx context.Context, clusterName, configPath string) (string, error) {
	k3sVersion, err := getK3sVersion(ctx)
	if err != nil {
		return "", fmt.Errorf("getting k3s version: %w", err)
	}

	k3dConfigTemplateValues := &K3DConfigTemplateValues{
		Name:       clusterName,
		K3sVersion: k3sVersion,

		ControlPlaneHostname:            globals.ControlPlaneHostname,
		ControlPlaneLBBootstrapPublicIP: globals.ControlPlaneLBBootstrapPublicIP,
	}
	// AKS clusters skip the workload-identity mounts : CAPZ authenticates with
	// the AAD service principal directly, so the management cluster hosts no
	// service-account issuer.
	if globals.CloudProviderName == constants.CloudProviderAzure && !config.AKSEnabled() {
		workloadIdentityConfig := config.ParsedGeneralConfig.Cloud.Azure.WorkloadIdentity

		sshKeys := workloadIdentityConfig.OpenIDProviderSSHKeyPair
		pubKeyPath, err := utils.ToAbsolutePath(sshKeys.PublicKeyFilePath)
		if err != nil {
			return "", fmt.Errorf("canonicalizing OpenID provider SSH public key path: %w", err)
		}
		privKeyPath, err := utils.ToAbsolutePath(sshKeys.PrivateKeyFilePath)
		if err != nil {
			return "", fmt.Errorf("canonicalizing OpenID provider SSH private key path: %w", err)
		}

		saIssuerURL, err := azure.GetServiceAccountIssuerURL()
		if err != nil {
			return "", fmt.Errorf("getting Azure ServiceAccount issuer URL: %w", err)
		}

		k3dConfigTemplateValues.WorkloadIdentity = &WorkloadIdentity{
			ServiceAccountIssuerURL: saIssuerURL,

			SSHPublicKeyFilePath:  pubKeyPath,
			SSHPrivateKeyFilePath: privKeyPath,
		}
	}

	k3dConfigAsBytes := templateUtils.ParseAndExecuteTemplate(ctx,
		&templates, constants.TemplateNameK3DConfig, k3dConfigTemplateValues,
	)

	k3dConfigFile, err := os.OpenFile(configPath,
		os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600,
	)
	if err != nil {
		return "", fmt.Errorf("opening k3d config file %s: %w", configPath, err)
	}
	defer k3dConfigFile.Close()

	if _, err = k3dConfigFile.Write(k3dConfigAsBytes); err != nil {
		return "", fmt.Errorf("writing k3d config to file: %w", err)
	}

	return k3sVersion, nil
}

// createK3DCluster creates the K3D cluster if it doesn't already exist.
// imageNote, when set, says the cluster gets an older K3s patch than asked
// for. It's shown only when creating the cluster: an existing one keeps the
// image it was created with.
func createK3DCluster(ctx context.Context, name, configPath, imageNote string, rt K3DRuntime) error {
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

	slog.InfoContext(ctx, "Creating the K3D cluster")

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

// Returns K3s version to be used for the cluster being spunup using K3D.
func getK3sVersion(ctx context.Context) (string, error) {
	// For the Local provider, the K3s cluster is the user's cluster, so it
	// uses the K8s version from general.yaml.
	if globals.CloudProviderName == constants.CloudProviderLocal {
		return localK3sVersion(ctx, config.ParsedGeneralConfig.Cluster.K8sVersion)
	}

	// Otherwise it's the temporary management cluster, which runs Cluster API.
	return constants.ManagementClusterK3sVersion, nil
}

var (
	k3sImageTagsURL = constants.K3sImageTagsAPIURL

	// Used for GitHub and Docker Hub, so a slow API can't stall bootstrap.
	k3sHTTPClient = &http.Client{Timeout: 15 * time.Second}

	// Matches K8s versions like v1.36.7.
	k8sVersionPattern = regexp.MustCompile(`^(v\d+\.\d+)\.(\d+)$`)
	// Matches K3s release tags like v1.36.7-k3s1, but not rc or per-architecture tags.
	k3sImageTagPattern = regexp.MustCompile(`^(v\d+\.\d+)\.(\d+)-k3s(\d+)$`)
)

// localK3sVersion returns the newest rancher/k3s image for k8sVersion. K3s
// publishes images a few days after a K8s patch release, so until then it
// uses the newest earlier patch of the same minor version.
func localK3sVersion(ctx context.Context, k8sVersion string) (string, error) {
	// Used when the version is unusual or Docker Hub can't be reached.
	defaultK3sVersion := k8sVersion + "-k3s1"

	k8sVersionParts := k8sVersionPattern.FindStringSubmatch(k8sVersion)
	if k8sVersionParts == nil {
		return defaultK3sVersion, nil
	}
	minorVersion := k8sVersionParts[1]
	wantedPatch, _ := strconv.Atoi(k8sVersionParts[2])

	tags, err := listK3sImageTags(minorVersion + ".")
	if err != nil {
		slog.WarnContext(ctx, "Couldn't check which K3s images exist", logger.Error(err))
		return defaultK3sVersion, nil
	}

	newestTag, newestPatch, newestBuild := "", -1, -1
	for _, tag := range tags {
		tagParts := k3sImageTagPattern.FindStringSubmatch(tag)
		// Docker Hub matches the name anywhere in the tag, so check the minor version again.
		if tagParts == nil || tagParts[1] != minorVersion {
			continue
		}
		patch, _ := strconv.Atoi(tagParts[2])
		build, _ := strconv.Atoi(tagParts[3])

		if patch > wantedPatch {
			continue
		}
		if patch > newestPatch || (patch == newestPatch && build > newestBuild) {
			newestTag, newestPatch, newestBuild = tag, patch, build
		}
	}

	if newestTag == "" {
		return "", fmt.Errorf(
			"K3s has no image for K8s %s yet, set cluster.k8sVersion in general.yaml to an older minor version",
			k8sVersion,
		)
	}
	if newestPatch != wantedPatch {
		slog.WarnContext(ctx, "K3s has no image for this K8s version yet, so the local cluster uses an older patch",
			slog.String("k8sVersion", k8sVersion), slog.String("k3sImage", newestTag))
	}
	return newestTag, nil
}

// olderK3sPatchNote says when the Local provider's K3s image is an older
// patch than cluster.k8sVersion, because K3s hasn't published that one yet.
// Empty for other providers, or when the patch matches.
func olderK3sPatchNote(k3sVersion string) string {
	if globals.CloudProviderName != constants.CloudProviderLocal {
		return ""
	}

	k8sVersion := config.ParsedGeneralConfig.Cluster.K8sVersion
	k8sVersionParts := k8sVersionPattern.FindStringSubmatch(k8sVersion)
	k3sVersionParts := k3sImageTagPattern.FindStringSubmatch(k3sVersion)
	if (k8sVersionParts == nil) || (k3sVersionParts == nil) ||
		(k8sVersionParts[1] != k3sVersionParts[1]) || (k8sVersionParts[2] == k3sVersionParts[2]) {
		return ""
	}
	return fmt.Sprintf("K3s has no image for %s yet, so using %s", k8sVersion, k3sVersion)
}

// listK3sImageTags returns the rancher/k3s tags on Docker Hub that contain nameFilter.
func listK3sImageTags(nameFilter string) ([]string, error) {
	pageURL := k3sImageTagsURL + "?page_size=100&name=" + url.QueryEscape(nameFilter)

	tags := []string{}
	// A minor version has about 60 tags, so 10 pages is plenty. Docker Hub
	// lists the newest tags first.
	for page := 0; pageURL != "" && page < 10; page++ {
		response, err := k3sHTTPClient.Get(pageURL)
		if err != nil {
			return nil, fmt.Errorf("listing K3s image tags: %w", err)
		}
		var tagsPage struct {
			Next    string `json:"next"`
			Results []struct {
				Name string `json:"name"`
			} `json:"results"`
		}
		if response.StatusCode == http.StatusOK {
			err = json.NewDecoder(response.Body).Decode(&tagsPage)
		} else {
			err = fmt.Errorf("unexpected status %d", response.StatusCode)
		}
		response.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("listing K3s image tags: %w", err)
		}

		for _, result := range tagsPage.Results {
			tags = append(tags, result.Name)
		}
		pageURL = tagsPage.Next
	}
	return tags, nil
}

// GetMaxK3sSupportedK8sVersion returns the max K8s version supported by K3s.
func GetMaxK3sSupportedK8sVersion(ctx context.Context) (string, error) {
	latestK3sVersion, err := getLatestK3sVersion()
	if err != nil {
		return "", fmt.Errorf("getting latest k3s version: %w", err)
	}

	// Extract the corresponding K8s version (before '-k3s').
	i := strings.Index(latestK3sVersion, "-")
	if i <= 0 {
		return "", fmt.Errorf("extracting k8s version from k3s version %q: no '-' separator found", latestK3sVersion)
	}

	return latestK3sVersion[:i], nil
}

type GitHubRelease struct {
	TagName string `json:"tag_name"`
}

var k3sReleasesURL = constants.K3sReleasesAPIURL

// getLatestK3sVersion returns the latest K3s version.
func getLatestK3sVersion() (string, error) {
	response, err := k3sHTTPClient.Get(k3sReleasesURL)
	if err != nil {
		return "", fmt.Errorf("fetching latest k3s release: %w", err)
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		return "", fmt.Errorf("fetching latest k3s release: unexpected status %d", response.StatusCode)
	}
	defer response.Body.Close()

	var release GitHubRelease
	if err = json.NewDecoder(response.Body).Decode(&release); err != nil {
		return "", fmt.Errorf("decoding k3s release JSON: %w", err)
	}

	return strings.ReplaceAll(release.TagName, "+", "-"), nil
}

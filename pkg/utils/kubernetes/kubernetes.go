// Copyright 2025 Obmondo
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"time"

	caphV1Beta1 "github.com/syself/cluster-api-provider-hetzner/api/v1beta1"
	veleroV1 "github.com/vmware-tanzu/velero/pkg/apis/velero/v1"
	admissionregistrationV1 "k8s.io/api/admissionregistration/v1"
	appsV1 "k8s.io/api/apps/v1"
	batchV1 "k8s.io/api/batch/v1"
	coordinationV1 "k8s.io/api/coordination/v1"
	coreV1 "k8s.io/api/core/v1"
	discoveryV1 "k8s.io/api/discovery/v1"
	policyV1 "k8s.io/api/policy/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	k8sAPIErrors "k8s.io/apimachinery/pkg/api/errors"
	metaV1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	k8sclientset "k8s.io/client-go/kubernetes"
	restclient "k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	kubeadmConstants "k8s.io/kubernetes/cmd/kubeadm/app/constants"
	capaV1Beta2 "sigs.k8s.io/cluster-api-provider-aws/v2/api/v1beta2"
	capzV1Beta1 "sigs.k8s.io/cluster-api-provider-azure/api/v1beta1"
	kcpV1Beta1 "sigs.k8s.io/cluster-api/api/controlplane/kubeadm/v1beta1"
	clusterAPIV1Beta1 "sigs.k8s.io/cluster-api/api/core/v1beta1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/Obmondo/clusteraid/pkg/config"
	"github.com/Obmondo/clusteraid/pkg/constants"
	"github.com/Obmondo/clusteraid/pkg/globals"
	"github.com/Obmondo/clusteraid/pkg/utils/logger"
	"github.com/Obmondo/clusteraid/pkg/utils/progress"
)

var (
	loadKubeConfigFromFileFn = clientcmd.LoadFromFile
	createKubernetesClientFn = CreateKubernetesClient
	pingKubernetesClusterFn  = pingKubernetesCluster
	newClientFn              = client.New
)

// GetManagementClusterKubeconfigPath returns the management cluster kubeconfig
// file path on the host.
func GetManagementClusterKubeconfigPath(_ context.Context) (string, error) {
	return constants.OutputPathManagementClusterHostKubeconfig, nil
}

// Tries to create a Kubernetes Go client using the Kubeconfig file present at the given path.
// Returns the Kubernetes Go client.
func CreateKubernetesClient(ctx context.Context, kubeconfigPath string) (client.Client, error) {
	ctx = logger.AppendSlogAttributesToCtx(ctx, []slog.Attr{
		slog.String("kubeconfig", kubeconfigPath),
	})

	kubeconfig, err := clientcmd.BuildConfigFromFlags("", kubeconfigPath)
	if err != nil {
		return nil, fmt.Errorf("failed building config from kubeconfig file: %w", err)
	}

	scheme := runtime.NewScheme()

	for _, addScheme := range []struct {
		name string
		fn   func(*runtime.Scheme) error
	}{
		{"Core v1", coreV1.AddToScheme},
		{"Apps v1", appsV1.AddToScheme},
		{"Batch v1", batchV1.AddToScheme},
		{"Policy v1", policyV1.AddToScheme},
		{"Admission Registration v1", admissionregistrationV1.AddToScheme},
		{"Discovery v1", discoveryV1.AddToScheme},
		{"Coordination v1", coordinationV1.AddToScheme},
		{"API Extensions v1", apiextensionsv1.AddToScheme},
		{"ClusterAPI v1beta1", clusterAPIV1Beta1.AddToScheme},
		{"KCP (Kubeadm Control plane Provider) v1beta1", kcpV1Beta1.AddToScheme},
		{"CAPA (ClusterAPI Provider AWS) v1beta2", capaV1Beta2.AddToScheme},
		{"CAPZ (ClusterAPI Provider Azure) v1beta1", capzV1Beta1.AddToScheme},
		{"CAPH (ClusterAPI Provider Hetzner) v1beta1", caphV1Beta1.AddToScheme},
		{"Velero v1", veleroV1.AddToScheme},
	} {
		if err := addScheme.fn(scheme); err != nil {
			return nil, fmt.Errorf("failed adding %s scheme: %w", addScheme.name, err)
		}
	}

	clusterClient, err := newClientFn(kubeconfig, client.Options{
		Scheme: scheme,
	})
	if err != nil {
		return nil, fmt.Errorf("failed creating kube client from kubeconfig: %w", err)
	}

	err = pingKubernetesClusterFn(ctx, clusterClient)
	return clusterClient, err
}

// CreateRESTConfig loads the standard kubectl config rules ($KUBECONFIG, else ~/.kube/config)
// for the current context. The lower-level counterpart to CreateClientset, for callers that
// need the raw *rest.Config itself (e.g. to build a pods/portforward dialer).
func CreateRESTConfig(_ context.Context) (*restclient.Config, error) {
	config, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		clientcmd.NewDefaultClientConfigLoadingRules(),
		&clientcmd.ConfigOverrides{},
	).ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("failed loading kubeconfig (KUBECONFIG or ~/.kube/config): %w", err)
	}
	return config, nil
}

// CreateClientset builds a typed client-go Clientset from CreateRESTConfig. Needed alongside
// CreateKubernetesClient: the controller-runtime client it returns has no equivalent to the
// typed clientset's pods/portforward subresource call. Returns the k8sclientset.Interface (not
// the concrete *Clientset) so callers can substitute k8s.io/client-go/kubernetes/fake in
// tests.
func CreateClientset(ctx context.Context) (k8sclientset.Interface, error) {
	config, err := CreateRESTConfig(ctx)
	if err != nil {
		return nil, err
	}

	clientset, err := k8sclientset.NewForConfig(config)
	if err != nil {
		return nil, fmt.Errorf("failed creating kubernetes clientset from kubeconfig: %w", err)
	}
	return clientset, nil
}

// CheckClusterReachable lists one Node with the kubeconfig at kubeconfigPath,
// as `kubectl get nodes` would. It gives up after timeout, even when the API
// server's address drops packets: the typed clientset does no discovery, and
// the timeout covers dialing too.
func CheckClusterReachable(ctx context.Context, kubeconfigPath string, timeout time.Duration) error {
	config, err := clientcmd.BuildConfigFromFlags("", kubeconfigPath)
	if err != nil {
		return fmt.Errorf("loading kubeconfig %s: %w", kubeconfigPath, err)
	}
	config.Timeout = timeout

	clientset, err := k8sclientset.NewForConfig(config)
	if err != nil {
		return fmt.Errorf("creating kubernetes clientset: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if _, err := clientset.CoreV1().Nodes().List(ctx, metaV1.ListOptions{Limit: 1}); err != nil {
		return fmt.Errorf("listing nodes: %w", err)
	}
	return nil
}

// CreateUnstructuredClient creates a Kubernetes client suitable for working with
// unstructured objects. It reads the kubeconfig path from the KUBECONFIG env var.
func CreateUnstructuredClient(_ context.Context) (client.Client, error) {
	kubeconfigPath := os.Getenv(constants.EnvNameKubeconfig)
	if kubeconfigPath == "" {
		return nil, fmt.Errorf("$KUBECONFIG is not set")
	}

	kubeconfig, err := clientcmd.BuildConfigFromFlags("", kubeconfigPath)
	if err != nil {
		return nil, fmt.Errorf("failed building config from kubeconfig %q: %w", kubeconfigPath, err)
	}

	scheme := runtime.NewScheme()
	if err := coreV1.AddToScheme(scheme); err != nil {
		return nil, fmt.Errorf("failed adding core/v1 scheme: %w", err)
	}

	clusterClient, err := newClientFn(kubeconfig, client.Options{Scheme: scheme})
	if err != nil {
		return nil, fmt.Errorf("failed creating kubernetes client: %w", err)
	}

	return clusterClient, nil
}

func pingKubernetesCluster(ctx context.Context, clusterClient client.Client) error {
	deployments := &appsV1.DeploymentList{}
	err := clusterClient.List(ctx, deployments, &client.ListOptions{
		Namespace: "default",
	})
	if err != nil {
		return fmt.Errorf("failed pinging the kubernetes cluster by listing deployments in the default namespace: %w", err)
	}
	return nil
}

func GetMainClusterEndpoint(ctx context.Context) (*url.URL, error) {
	kubeConfig, err := loadKubeConfigFromFileFn(constants.OutputPathMainClusterKubeconfig)
	if errors.Is(err, os.ErrNotExist) {
		// The kubeconfig file doesn't exist,
		// which means the main cluster hasn't been provisioned yet.
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed reading main cluster's kubeconfig file: %w", err)
	}

	mainCluster, ok := kubeConfig.Clusters[config.ParsedGeneralConfig.Cluster.Name]
	if !ok {
		return nil, nil
	}

	endpoint, err := url.Parse(mainCluster.Server)
	if err != nil {
		return nil, fmt.Errorf("failed parsing main cluster's API server endpoint %q: %w", mainCluster.Server, err)
	}

	// Ping the K8s API server once.

	clusterClient, err := createKubernetesClientFn(ctx, constants.OutputPathMainClusterKubeconfig)
	if err != nil {
		return nil, nil
	}

	err = pingKubernetesClusterFn(ctx, clusterClient)
	if err != nil {
		return nil, nil
	}

	return endpoint, nil
}

// Creates the given namespace (if it doesn't already exist).
func CreateNamespace(ctx context.Context, namespaceName string, clusterClient client.Client) error {
	namespace := &coreV1.Namespace{
		ObjectMeta: metaV1.ObjectMeta{
			Name: namespaceName,
		},
	}

	err := clusterClient.Create(ctx, namespace)
	if k8sAPIErrors.IsAlreadyExists(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("failed creating namespace %q: %w", namespaceName, err)
	}
	return nil
}

// Tries to fetch the given Kubernetes resource using the given Kubernetes cluster client.
func GetKubernetesResource(ctx context.Context, clusterClient client.Client, resource client.Object) error {
	return clusterClient.Get(ctx,
		types.NamespacedName{
			Name:      resource.GetName(),
			Namespace: resource.GetNamespace(),
		},
		resource,
	)
}

// Returns whether the given node object is part of the control plane or not.
func isControlPlaneNode(node *coreV1.Node) bool {
	for key := range node.Labels {
		if key == kubeadmConstants.LabelNodeRoleControlPlane {
			return true
		}
	}
	return false
}

// Triggers the given CRONJob, by creating a Job from its Job template.
func TriggerCRONJob(ctx context.Context, objectKey client.ObjectKey, clusterClient client.Client) error {
	ctx = logger.AppendSlogAttributesToCtx(ctx, []slog.Attr{
		slog.String("cronjob", objectKey.Name),
		slog.String("namespace", objectKey.Namespace),
	})

	// Get the CRONJob.
	cronJob := batchV1.CronJob{
		ObjectMeta: metaV1.ObjectMeta{
			Name:      objectKey.Name,
			Namespace: objectKey.Namespace,
		},
	}
	if err := GetKubernetesResource(ctx, clusterClient, &cronJob); err != nil {
		return fmt.Errorf("failed getting CRONJob %q: %w", objectKey.Name, err)
	}

	// Create a Job using the CRONJob's Job template.
	job := &batchV1.Job{
		ObjectMeta: metaV1.ObjectMeta{
			GenerateName: objectKey.Name,
			Namespace:    objectKey.Namespace,
		},

		Spec: cronJob.Spec.JobTemplate.Spec,
	}
	if err := clusterClient.Create(ctx, job, &client.CreateOptions{}); err != nil {
		return fmt.Errorf("failed creating Job from CRONJob %q: %w", objectKey.Name, err)
	}

	slog.InfoContext(ctx, "Triggered CRONJob", slog.String("job", job.Name))
	return nil
}

// Returns whether there are zero node-groups or not.
// If yes, then we need to remove taints from the control-plane nodes right after the main cluster
// is provisioned.
func IsNodeGroupCountZero(ctx context.Context) bool {
	switch globals.CloudProviderName {
	case constants.CloudProviderAWS:
		return len(config.ParsedGeneralConfig.Cloud.AWS.NodeGroups) == 0

	case constants.CloudProviderAzure:
		return len(config.ParsedGeneralConfig.Cloud.Azure.NodeGroups) == 0

	case constants.CloudProviderHetzner:
		nodeGroups := config.ParsedGeneralConfig.Cloud.Hetzner.NodeGroups
		return (len(nodeGroups.HCloud) + len(nodeGroups.BareMetal)) == 0

	case constants.CloudProviderBareMetal:
		return len(config.ParsedGeneralConfig.Cloud.BareMetal.NodeGroups) == 0

	case constants.CloudProviderBYOH:
		return len(config.ParsedGeneralConfig.Cloud.BYOH.NodeGroups) == 0
	}

	return false
}

// RemoveNoScheduleTaintsFromMasterNodes removes the
// 'node-role.kubernetes.io/control-plane:NoSchedule' taint from master nodes.
func RemoveNoScheduleTaintsFromMasterNodes(ctx context.Context, clusterClient client.Client) error {
	return removeNoScheduleTaintsFromMasterNodes(ctx, clusterClient)
}

func removeNoScheduleTaintsFromMasterNodes(ctx context.Context, clusterClient client.Client) error {
	slog.InfoContext(ctx, "Removing no-schedule taints from master nodes")

	var masterNodeList coreV1.NodeList
	err := clusterClient.List(ctx, &masterNodeList, client.MatchingLabels{
		kubeadmConstants.LabelNodeRoleControlPlane: "",
	})
	if err != nil {
		return fmt.Errorf("failed listing master nodes: %w", err)
	}

	for i := range masterNodeList.Items {
		node := &masterNodeList.Items[i]
		newTaints := make([]coreV1.Taint, 0, len(node.Spec.Taints))
		for _, t := range node.Spec.Taints {
			if t.Key != kubeadmConstants.LabelNodeRoleControlPlane {
				newTaints = append(newTaints, t)
			}
		}
		if len(newTaints) == len(node.Spec.Taints) {
			continue
		}
		node.Spec.Taints = newTaints
		if err := clusterClient.Update(ctx, node); err != nil {
			return fmt.Errorf("failed updating node %q: %w", node.Name, err)
		}
	}
	return nil
}

// UseVanillaControlPlaneLabel relabels control-plane nodes from "control-plane=true" (K3s, k0s)
// to "control-plane=" (vanilla Kubernetes) : some ArgoCD Apps select on the empty value.
func UseVanillaControlPlaneLabel(ctx context.Context, clusterClient client.Client) error {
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

// NodeWaitHints say what to look at when the nodes take longer than they should.
type NodeWaitHints struct {
	// NotRegistered shows when no node has registered after a couple of minutes.
	NotRegistered string
	// NotReady shows when nodes registered, but aren't Ready after a few minutes.
	NotReady string
}

// WaitForNodesReady waits, up to timeout, until the API at kubeconfigPath answers and the cluster
// has nodes, every one Ready, whose kubelet renewed its Lease after since. A restarted kubelet's
// node stays Ready for a while after it stopped : the Lease says it's back. When it takes longer
// than it should, a hint shows on the spinner. It returns a client for the cluster.
func WaitForNodesReady(ctx context.Context, kubeconfigPath string, since time.Time, timeout time.Duration, hints NodeWaitHints) (client.Client, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	bar := progress.FromCtx(ctx)

	started, registered := time.Now(), false
	for {
		clusterClient, err := CreateKubernetesClient(ctx, kubeconfigPath)
		if err == nil {
			nodes := &coreV1.NodeList{}
			registered = registered || (clusterClient.List(ctx, nodes) == nil && len(nodes.Items) > 0)
			if nodesReadySince(ctx, clusterClient, since) {
				return clusterClient, nil
			}
		}
		switch waited := time.Since(started); {
		case !registered && waited > nodeRegisterHintAfter:
			bar.Caption(hints.NotRegistered)
		case registered && waited > nodeReadyHintAfter:
			bar.Caption(hints.NotReady)
		}

		select {
		case <-ctx.Done():
			if !registered {
				return nil, fmt.Errorf("no node registered within %s: %s", progress.FormatDuration(timeout), hints.NotRegistered)
			}
			return nil, fmt.Errorf("nodes not Ready within %s: %s", progress.FormatDuration(timeout), hints.NotReady)
		case <-time.After(5 * time.Second):
		}
	}
}

// How long nodes normally take to register, and to be Ready.
const (
	nodeRegisterHintAfter = 2 * time.Minute
	nodeReadyHintAfter    = 4 * time.Minute
)

// nodesReadySince reports whether the cluster has nodes, every one Ready, whose kubelet renewed
// its Lease after since.
func nodesReadySince(ctx context.Context, clusterClient client.Client, since time.Time) bool {
	nodes := &coreV1.NodeList{}
	if err := clusterClient.List(ctx, nodes); err != nil || len(nodes.Items) == 0 {
		return false
	}
	for i := range nodes.Items {
		node := &nodes.Items[i]
		if nodeReadyStatus(node) != statusReady {
			return false
		}
		lease := &coordinationV1.Lease{}
		key := client.ObjectKey{Namespace: coreV1.NamespaceNodeLease, Name: node.Name}
		if err := clusterClient.Get(ctx, key, lease); err != nil ||
			lease.Spec.RenewTime == nil || !lease.Spec.RenewTime.After(since) {
			return false
		}
	}
	return true
}

// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"os"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	k8sAPIErrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metaV1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	clusterAPIV1Beta1 "sigs.k8s.io/cluster-api/api/core/v1beta1"
	clusterctlV1 "sigs.k8s.io/cluster-api/cmd/clusterctl/api/v1alpha3"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/Obmondo/kubeaid-cli/pkg/config"
)

// PivotState says which cluster's Cluster API manages the main cluster. 'clusterctl move' (the
// pivot) moves its Cluster API objects from the k3d management cluster into the main cluster, and
// 'cluster delete main' moves them back.
type PivotState int

const (
	// A cluster that could hold the Cluster doesn't answer.
	PivotStateUnknown PivotState = iota

	// Neither cluster has the Cluster: it isn't provisioned yet, or was deleted.
	PivotStateNotProvisioned

	// The management cluster manages the main cluster.
	PivotStateNotPivoted

	// The main cluster manages itself.
	PivotStatePivoted

	// A move didn't finish: the Cluster is paused, so nothing manages the main cluster.
	PivotStateUnfinished

	// Both clusters manage the main cluster.
	PivotStateBothActive
)

// ClusterSide is what one cluster holds of the main cluster's Cluster API objects.
type ClusterSide struct {
	// Its kubeconfig doesn't exist.
	Missing bool

	// Why it couldn't be read.
	Err error

	HasCluster bool
	Paused     bool
}

// IsActive says whether it holds the Cluster unpaused, so its Cluster API manages the main cluster.
func (s ClusterSide) IsActive() bool { return s.HasCluster && !s.Paused }

// IsPaused says whether it holds the Cluster paused.
func (s ClusterSide) IsPaused() bool { return s.HasCluster && s.Paused }

// Pivot is where the main cluster's Cluster API objects are.
type Pivot struct {
	Management ClusterSide
	Main       ClusterSide
	State      PivotState
}

// GetPivot reads the Cluster from the management and the main cluster.
func GetPivot(ctx context.Context) Pivot {
	managementKubeconfig, _ := GetManagementClusterKubeconfigPath(ctx)
	return getPivot(ctx, managementKubeconfig, mainClusterKubeconfigPath())
}

func getPivot(ctx context.Context, managementKubeconfig, mainKubeconfig string) Pivot {
	management := ReadClusterSide(ctx, managementKubeconfig)
	main := ReadClusterSide(ctx, mainKubeconfig)
	return Pivot{
		Management: management,
		Main:       main,
		State:      decidePivotState(management, main),
	}
}

// A Cluster that isn't paused is managed. clusterctl creates the target's Cluster paused and
// unpauses it last, so only a manual unpause leaves both managed.
func decidePivotState(management, main ClusterSide) PivotState {
	switch {
	case management.IsActive() && main.IsActive():
		return PivotStateBothActive

	case main.IsActive():
		return PivotStatePivoted

	case management.IsActive():
		return PivotStateNotPivoted

	case management.IsPaused() || main.IsPaused():
		return PivotStateUnfinished

	// Nothing was ever moved into a main cluster without a kubeconfig, so only the management
	// cluster can manage it.
	case main.Missing && management.Err != nil:
		return PivotStateNotPivoted

	case management.Err != nil || main.Err != nil:
		return PivotStateUnknown

	default:
		return PivotStateNotProvisioned
	}
}

// ReadClusterSide reads the main cluster's Cluster from the cluster the kubeconfig points to.
func ReadClusterSide(ctx context.Context, kubeconfigPath string) ClusterSide {
	if _, err := os.Stat(kubeconfigPath); errors.Is(err, os.ErrNotExist) {
		return ClusterSide{Missing: true, Err: nil, HasCluster: false, Paused: false}
	}

	clusterClient, err := createKubernetesClientFn(ctx, kubeconfigPath)
	if err != nil {
		return unreadableSide(err)
	}

	cluster := &clusterAPIV1Beta1.Cluster{}
	err = clusterClient.Get(ctx, client.ObjectKey{
		Name:      config.ParsedGeneralConfig.Cluster.Name,
		Namespace: GetCapiClusterNamespace(),
	}, cluster)
	switch {
	case k8sAPIErrors.IsNotFound(err):
		return ClusterSide{Missing: false, Err: nil, HasCluster: false, Paused: false}

	case meta.IsNoMatchError(err):
		if err := checkNoClusterKind(ctx, clusterClient); err != nil {
			return unreadableSide(err)
		}
		return ClusterSide{Missing: false, Err: nil, HasCluster: false, Paused: false}

	case err != nil:
		return unreadableSide(fmt.Errorf("getting Cluster %s: %w", config.ParsedGeneralConfig.Cluster.Name, err))
	}

	_, hasPausedAnnotation := cluster.Annotations[clusterAPIV1Beta1.PausedAnnotation]
	return ClusterSide{
		Missing:    false,
		Err:        nil,
		HasCluster: true,
		Paused:     cluster.Spec.Paused || hasPausedAnnotation,
	}
}

func unreadableSide(err error) ClusterSide {
	return ClusterSide{Missing: false, Err: err, HasCluster: false, Paused: false}
}

// ErrClusterAPIVersionNotServed: kubeaid-cli can't tell whether such a cluster has the Cluster.
var ErrClusterAPIVersionNotServed = fmt.Errorf("its Cluster API doesn't serve %s, which this kubeaid-cli reads",
	clusterAPIV1Beta1.GroupVersion)

const clusterCRDName = "clusters.cluster.x-k8s.io"

// Called when the API server has no Cluster kind at the version kubeaid-cli reads. That means no
// Cluster only when Cluster API isn't installed, or its CRD isn't established yet: one that no
// longer serves that version may well have Clusters.
func checkNoClusterKind(ctx context.Context, clusterClient client.Client) error {
	crd := &apiextensionsv1.CustomResourceDefinition{}
	err := clusterClient.Get(ctx, client.ObjectKey{Name: clusterCRDName}, crd)
	if k8sAPIErrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("getting CRD %s: %w", clusterCRDName, err)
	}

	for _, version := range crd.Spec.Versions {
		if version.Name == clusterAPIV1Beta1.GroupVersion.Version && version.Served {
			return nil
		}
	}
	return ErrClusterAPIVersionNotServed
}

// CountMovableObjects counts the objects 'clusterctl move' would move out of the Cluster API
// namespace: those of the CRDs carrying clusterctl's label, which is how clusterctl finds them.
// Secrets and ConfigMaps aren't counted.
func CountMovableObjects(ctx context.Context, kubeconfigPath string) (int, error) {
	clusterClient, err := createKubernetesClientFn(ctx, kubeconfigPath)
	if err != nil {
		return 0, err
	}

	crds := &apiextensionsv1.CustomResourceDefinitionList{}
	if err := clusterClient.List(ctx, crds, client.HasLabels{clusterctlV1.ClusterctlLabel}); err != nil {
		return 0, fmt.Errorf("listing clusterctl's CRDs: %w", err)
	}

	count := 0
	for _, crd := range crds.Items {
		// clusterctl's provider inventory isn't moved.
		if crd.Spec.Scope != apiextensionsv1.NamespaceScoped || crd.Spec.Group == clusterctlV1.GroupVersion.Group {
			continue
		}

		version := storageVersion(crd)
		if version == "" {
			continue
		}

		objects := &metaV1.PartialObjectMetadataList{}
		objects.SetGroupVersionKind(schema.GroupVersionKind{
			Group:   crd.Spec.Group,
			Version: version,
			Kind:    crd.Spec.Names.ListKind,
		})
		if err := clusterClient.List(ctx, objects, client.InNamespace(GetCapiClusterNamespace())); err != nil {
			return 0, fmt.Errorf("listing %s: %w", crd.Name, err)
		}
		count += len(objects.Items)
	}
	return count, nil
}

func storageVersion(crd apiextensionsv1.CustomResourceDefinition) string {
	for _, version := range crd.Spec.Versions {
		if version.Storage {
			return version.Name
		}
	}
	return ""
}

// ListClusters returns the namespace/name of every Cluster in the cluster the kubeconfig points
// to. A cluster without Cluster API has none.
func ListClusters(ctx context.Context, kubeconfigPath string) ([]string, error) {
	clusterClient, err := createKubernetesClientFn(ctx, kubeconfigPath)
	if err != nil {
		return nil, err
	}

	clusters := &clusterAPIV1Beta1.ClusterList{}
	err = clusterClient.List(ctx, clusters)
	if meta.IsNoMatchError(err) {
		return nil, checkNoClusterKind(ctx, clusterClient)
	}
	if err != nil {
		return nil, fmt.Errorf("listing Clusters: %w", err)
	}

	names := make([]string, 0, len(clusters.Items))
	for _, cluster := range clusters.Items {
		names = append(names, cluster.Namespace+"/"+cluster.Name)
	}
	return names, nil
}

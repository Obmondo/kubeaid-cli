// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metaV1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	clusterAPIV1Beta1 "sigs.k8s.io/cluster-api/api/core/v1beta1"
	clusterctlV1 "sigs.k8s.io/cluster-api/cmd/clusterctl/api/v1alpha3"
	"sigs.k8s.io/controller-runtime/pkg/client"
	crFake "sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/Obmondo/kubeaid-cli/pkg/config"
)

var (
	sideMissing    = ClusterSide{Missing: true}
	sideErr        = ClusterSide{Err: errors.New("connection refused")}
	sideNoCluster  = ClusterSide{}
	sideActive     = ClusterSide{HasCluster: true}
	sidePaused     = ClusterSide{HasCluster: true, Paused: true}
	errNoKindMatch = &meta.NoKindMatchError{GroupKind: schema.GroupKind{Group: "cluster.x-k8s.io", Kind: "Cluster"}}
)

func TestDecidePivotState(t *testing.T) {
	tests := []struct {
		name       string
		management ClusterSide
		main       ClusterSide
		want       PivotState
	}{
		{name: "both active", management: sideActive, main: sideActive, want: PivotStateBothActive},
		{name: "main active", management: sideNoCluster, main: sideActive, want: PivotStatePivoted},
		{name: "main active, k3d gone", management: sideMissing, main: sideActive, want: PivotStatePivoted},
		{name: "main active, k3d doesn't answer", management: sideErr, main: sideActive, want: PivotStatePivoted},
		{name: "main active, a paused copy in k3d", management: sidePaused, main: sideActive, want: PivotStatePivoted},
		{name: "k3d active", management: sideActive, main: sideNoCluster, want: PivotStateNotPivoted},
		{name: "k3d active, no main kubeconfig", management: sideActive, main: sideMissing, want: PivotStateNotPivoted},
		{name: "k3d active, main doesn't answer", management: sideActive, main: sideErr, want: PivotStateNotPivoted},
		{name: "k3d active, a paused copy in main", management: sideActive, main: sidePaused, want: PivotStateNotPivoted},
		{name: "k3d paused", management: sidePaused, main: sideNoCluster, want: PivotStateUnfinished},
		{name: "main paused", management: sideNoCluster, main: sidePaused, want: PivotStateUnfinished},
		{name: "both paused", management: sidePaused, main: sidePaused, want: PivotStateUnfinished},
		{name: "main paused, k3d doesn't answer", management: sideErr, main: sidePaused, want: PivotStateUnfinished},
		{name: "k3d doesn't answer, no main kubeconfig", management: sideErr, main: sideMissing, want: PivotStateNotPivoted},
		{name: "main doesn't answer, k3d has no Cluster", management: sideNoCluster, main: sideErr, want: PivotStateUnknown},
		{name: "main doesn't answer, k3d gone", management: sideMissing, main: sideErr, want: PivotStateUnknown},
		{name: "neither answers", management: sideErr, main: sideErr, want: PivotStateUnknown},
		{name: "neither has the Cluster", management: sideNoCluster, main: sideNoCluster, want: PivotStateNotProvisioned},
		{name: "nothing there", management: sideMissing, main: sideMissing, want: PivotStateNotProvisioned},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, decidePivotState(tc.management, tc.main))
		})
	}
}

// Points createKubernetesClientFn at a client per kubeconfig path; any other path fails.
func stubClients(t *testing.T, clients map[string]client.Client) {
	t.Helper()
	orig := createKubernetesClientFn
	t.Cleanup(func() { createKubernetesClientFn = orig })

	createKubernetesClientFn = func(_ context.Context, kubeconfigPath string) (client.Client, error) {
		if c, ok := clients[kubeconfigPath]; ok {
			return c, nil
		}
		return nil, errors.New("connection refused")
	}
}

func useTestClusterName(t *testing.T) {
	t.Helper()
	orig := config.ParsedGeneralConfig.Cluster.Name
	t.Cleanup(func() { config.ParsedGeneralConfig.Cluster.Name = orig })
	config.ParsedGeneralConfig.Cluster.Name = testClusterName
}

func writeKubeconfig(t *testing.T, dir, name string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(path, []byte("apiVersion: v1\nkind: Config\n"), 0o600))
	return path
}

func testCluster(paused bool, annotations map[string]string) *clusterAPIV1Beta1.Cluster {
	return &clusterAPIV1Beta1.Cluster{
		ObjectMeta: metaV1.ObjectMeta{
			Name:        testClusterName,
			Namespace:   testCapiClusterNamespace,
			Annotations: annotations,
		},
		Spec: clusterAPIV1Beta1.ClusterSpec{Paused: paused},
	}
}

// Cluster API's CRD of the Cluster kind, serving the given versions.
func clusterCRD(served map[string]bool) *apiextensionsv1.CustomResourceDefinition {
	crd := testCRD(clusterCRDName, "cluster.x-k8s.io", "v1beta2", "Cluster", apiextensionsv1.NamespaceScoped, nil)
	crd.Spec.Versions = nil
	for _, name := range []string{"v1beta1", "v1beta2"} {
		isServed, ok := served[name]
		if !ok {
			continue
		}
		crd.Spec.Versions = append(crd.Spec.Versions, apiextensionsv1.CustomResourceDefinitionVersion{
			Name: name, Served: isServed, Storage: name == "v1beta2",
		})
	}
	return crd
}

// The API server has no Cluster kind at v1beta1; other objects, such as crds, are read as usual.
func noClusterKind(scheme *runtime.Scheme, crds ...client.Object) client.Client {
	notAKind := func(obj any) bool {
		switch obj.(type) {
		case *clusterAPIV1Beta1.Cluster, *clusterAPIV1Beta1.ClusterList:
			return true
		}
		return false
	}
	return crFake.NewClientBuilder().WithScheme(scheme).WithObjects(crds...).WithInterceptorFuncs(interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if notAKind(obj) {
				return errNoKindMatch
			}
			return c.Get(ctx, key, obj, opts...)
		},
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if notAKind(list) {
				return errNoKindMatch
			}
			return c.List(ctx, list, opts...)
		},
	}).Build()
}

func TestReadClusterSide(t *testing.T) {
	// Mutates createKubernetesClientFn and ParsedGeneralConfig — sequential only.
	useTestClusterName(t)
	scheme := newClusterAPITestScheme(t)
	require.NoError(t, apiextensionsv1.AddToScheme(scheme))

	failGet := func(err error) client.Client {
		return crFake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{
			Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
				return err
			},
		}).Build()
	}

	tests := []struct {
		name          string
		noKubeconfig  bool
		clusterClient client.Client
		want          ClusterSide
		wantErr       bool
		wantErrIs     error
	}{
		{
			name:         "no kubeconfig",
			noKubeconfig: true,
			want:         sideMissing,
		},
		{
			name:    "doesn't answer",
			wantErr: true,
		},
		{
			name:          "no Cluster",
			clusterClient: crFake.NewClientBuilder().WithScheme(scheme).Build(),
			want:          sideNoCluster,
		},
		{
			name:          "no Cluster API installed",
			clusterClient: noClusterKind(scheme),
			want:          sideNoCluster,
		},
		{
			name:          "Cluster API's CRD isn't established yet",
			clusterClient: noClusterKind(scheme, clusterCRD(map[string]bool{"v1beta1": true, "v1beta2": true})),
			want:          sideNoCluster,
		},
		{
			// It may well have the Cluster.
			name:          "Cluster API no longer serves v1beta1",
			clusterClient: noClusterKind(scheme, clusterCRD(map[string]bool{"v1beta1": false, "v1beta2": true})),
			wantErrIs:     ErrClusterAPIVersionNotServed,
		},
		{
			name:          "Cluster API dropped v1beta1",
			clusterClient: noClusterKind(scheme, clusterCRD(map[string]bool{"v1beta2": true})),
			wantErrIs:     ErrClusterAPIVersionNotServed,
		},
		{
			name:          "no Cluster kind, and Cluster API's CRD can't be read",
			clusterClient: failGet(errNoKindMatch),
			wantErr:       true,
		},
		{
			name:          "reading the Cluster fails",
			clusterClient: failGet(errors.New("etcdserver: request timed out")),
			wantErr:       true,
		},
		{
			name:          "active",
			clusterClient: crFake.NewClientBuilder().WithScheme(scheme).WithObjects(testCluster(false, nil)).Build(),
			want:          sideActive,
		},
		{
			name:          "paused in its spec",
			clusterClient: crFake.NewClientBuilder().WithScheme(scheme).WithObjects(testCluster(true, nil)).Build(),
			want:          sidePaused,
		},
		{
			name: "paused by annotation",
			clusterClient: crFake.NewClientBuilder().WithScheme(scheme).
				WithObjects(testCluster(false, map[string]string{clusterAPIV1Beta1.PausedAnnotation: ""})).Build(),
			want: sidePaused,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			kubeconfigPath := filepath.Join(t.TempDir(), "kubeconfig.yaml")
			if !tc.noKubeconfig {
				kubeconfigPath = writeKubeconfig(t, t.TempDir(), "kubeconfig.yaml")
			}

			clients := map[string]client.Client{}
			if tc.clusterClient != nil {
				clients[kubeconfigPath] = tc.clusterClient
			}
			stubClients(t, clients)

			got := ReadClusterSide(context.Background(), kubeconfigPath)
			if tc.wantErrIs != nil {
				require.ErrorIs(t, got.Err, tc.wantErrIs)
				assert.False(t, got.HasCluster)
				return
			}
			if tc.wantErr {
				require.Error(t, got.Err)
				assert.NotErrorIs(t, got.Err, ErrClusterAPIVersionNotServed)
				assert.False(t, got.HasCluster)
				return
			}
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestGetPivot(t *testing.T) {
	// Mutates createKubernetesClientFn and ParsedGeneralConfig — sequential only.
	useTestClusterName(t)
	scheme := newClusterAPITestScheme(t)
	dir := t.TempDir()
	managementKubeconfig := writeKubeconfig(t, dir, "host.yaml")
	mainKubeconfig := writeKubeconfig(t, dir, "main.yaml")

	stubClients(t, map[string]client.Client{
		managementKubeconfig: crFake.NewClientBuilder().WithScheme(scheme).Build(),
		mainKubeconfig:       crFake.NewClientBuilder().WithScheme(scheme).WithObjects(testCluster(false, nil)).Build(),
	})

	got := getPivot(context.Background(), managementKubeconfig, mainKubeconfig)
	assert.Equal(t, Pivot{Management: sideNoCluster, Main: sideActive, State: PivotStatePivoted}, got)
}

func TestListClusters(t *testing.T) {
	// Mutates createKubernetesClientFn — sequential only.
	scheme := newClusterAPITestScheme(t)
	require.NoError(t, apiextensionsv1.AddToScheme(scheme))
	kubeconfigPath := writeKubeconfig(t, t.TempDir(), "host.yaml")

	t.Run("lists every Cluster", func(t *testing.T) {
		other := testCluster(false, nil)
		other.Name, other.Namespace = "other", "default"
		stubClients(t, map[string]client.Client{
			kubeconfigPath: crFake.NewClientBuilder().WithScheme(scheme).WithObjects(testCluster(true, nil), other).Build(),
		})

		got, err := ListClusters(context.Background(), kubeconfigPath)
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"capi-cluster/test-cluster", "default/other"}, got)
	})

	t.Run("none without Cluster API", func(t *testing.T) {
		stubClients(t, map[string]client.Client{kubeconfigPath: noClusterKind(scheme)})

		got, err := ListClusters(context.Background(), kubeconfigPath)
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("fails when Cluster API no longer serves v1beta1", func(t *testing.T) {
		stubClients(t, map[string]client.Client{
			kubeconfigPath: noClusterKind(scheme, clusterCRD(map[string]bool{"v1beta1": false, "v1beta2": true})),
		})

		_, err := ListClusters(context.Background(), kubeconfigPath)
		require.ErrorIs(t, err, ErrClusterAPIVersionNotServed)
	})

	t.Run("doesn't answer", func(t *testing.T) {
		stubClients(t, map[string]client.Client{})

		_, err := ListClusters(context.Background(), kubeconfigPath)
		require.Error(t, err)
	})
}

func testCRD(name, group, version, kind string, scope apiextensionsv1.ResourceScope, labels map[string]string) *apiextensionsv1.CustomResourceDefinition {
	return &apiextensionsv1.CustomResourceDefinition{
		ObjectMeta: metaV1.ObjectMeta{Name: name, Labels: labels},
		Spec: apiextensionsv1.CustomResourceDefinitionSpec{
			Group: group,
			Names: apiextensionsv1.CustomResourceDefinitionNames{Kind: kind, ListKind: kind + "List"},
			Scope: scope,
			Versions: []apiextensionsv1.CustomResourceDefinitionVersion{
				{Name: "v1alpha1", Storage: false},
				{Name: version, Storage: true},
			},
		},
	}
}

func TestCountMovableObjects(t *testing.T) {
	// Mutates createKubernetesClientFn — sequential only.
	scheme := newClusterAPITestScheme(t)
	require.NoError(t, apiextensionsv1.AddToScheme(scheme))
	require.NoError(t, clusterctlV1.AddToScheme(scheme))
	kubeconfigPath := writeKubeconfig(t, t.TempDir(), "host.yaml")

	clusterctlLabel := map[string]string{clusterctlV1.ClusterctlLabel: ""}
	otherNamespace := testCluster(false, nil)
	otherNamespace.Name, otherNamespace.Namespace = "other", "default"
	machineSet := &clusterAPIV1Beta1.MachineSet{
		ObjectMeta: metaV1.ObjectMeta{Name: "workers", Namespace: testCapiClusterNamespace},
	}
	provider := &clusterctlV1.Provider{
		ObjectMeta: metaV1.ObjectMeta{Name: "cluster-api", Namespace: testCapiClusterNamespace},
	}

	objects := []runtime.Object{
		testCRD("clusters.cluster.x-k8s.io", "cluster.x-k8s.io", "v1beta1", "Cluster",
			apiextensionsv1.NamespaceScoped, clusterctlLabel),
		testCRD("machinesets.cluster.x-k8s.io", "cluster.x-k8s.io", "v1beta1", "MachineSet",
			apiextensionsv1.NamespaceScoped, clusterctlLabel),
		// Not moved: clusterctl's inventory, CRDs without clusterctl's label, and cluster-scoped kinds.
		testCRD("providers.clusterctl.cluster.x-k8s.io", clusterctlV1.GroupVersion.Group, "v1alpha3", "Provider",
			apiextensionsv1.NamespaceScoped, clusterctlLabel),
		testCRD("machines.cluster.x-k8s.io", "cluster.x-k8s.io", "v1beta1", "Machine",
			apiextensionsv1.NamespaceScoped, nil),
		testCRD("extensionconfigs.runtime.cluster.x-k8s.io", "runtime.cluster.x-k8s.io", "v1alpha1", "ExtensionConfig",
			apiextensionsv1.ClusterScoped, clusterctlLabel),
		testCluster(true, nil), otherNamespace, machineSet, provider,
		&clusterAPIV1Beta1.Machine{ObjectMeta: metaV1.ObjectMeta{Name: "cp-0", Namespace: testCapiClusterNamespace}},
	}
	stubClients(t, map[string]client.Client{
		kubeconfigPath: crFake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(objects...).Build(),
	})

	got, err := CountMovableObjects(context.Background(), kubeconfigPath)
	require.NoError(t, err)
	assert.Equal(t, 2, got, "the Cluster and the MachineSet in the Cluster API namespace")
}

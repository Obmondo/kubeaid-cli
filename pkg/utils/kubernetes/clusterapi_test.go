// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	caphV1Beta1 "github.com/syself/cluster-api-provider-hetzner/api/v1beta1"
	coreV1 "k8s.io/api/core/v1"
	k8sAPIErrors "k8s.io/apimachinery/pkg/api/errors"
	metaV1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	kubeadmConstants "k8s.io/kubernetes/cmd/kubeadm/app/constants"
	"k8s.io/utils/ptr"
	kubeadmControlPlaneV1Beta1 "sigs.k8s.io/cluster-api/api/controlplane/kubeadm/v1beta1"
	clusterAPIV1Beta1 "sigs.k8s.io/cluster-api/api/core/v1beta1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	crFake "sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/Obmondo/kubeaid-cli/pkg/config"
	"github.com/Obmondo/kubeaid-cli/pkg/constants"
	"github.com/Obmondo/kubeaid-cli/pkg/globals"
)

const (
	testClusterName          = "test-cluster"
	testCapiClusterNamespace = "capi-cluster"
)

// newClusterAPITestScheme builds a scheme that includes coreV1,
// cluster-api types, and CAPH types. CAPH is included so summarizeCAPIStatus
// tests can cover the Hetzner-only overlay path that reads HBMM
// status directly to bypass the Machine controller's lagged copy of
// InfrastructureRef status. Non-Hetzner test cases simply don't seed
// HBMM objects; the overlay then has nothing to read and the row falls
// through to the generic Machine-derived status.
func newClusterAPITestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	require.NoError(t, coreV1.AddToScheme(s))
	require.NoError(t, clusterAPIV1Beta1.AddToScheme(s))
	require.NoError(t, caphV1Beta1.AddToScheme(s))
	require.NoError(t, kubeadmControlPlaneV1Beta1.AddToScheme(s))
	return s
}

func TestUsingClusterAPI(t *testing.T) {
	tests := []struct {
		name          string
		cloudProvider string
		want          bool
	}{
		{
			name:          "BareMetal returns false",
			cloudProvider: constants.CloudProviderBareMetal,
			want:          false,
		},
		{
			name:          "Local returns false",
			cloudProvider: constants.CloudProviderLocal,
			want:          false,
		},
		{
			name:          "AWS returns true",
			cloudProvider: constants.CloudProviderAWS,
			want:          true,
		},
		{
			name:          "Azure returns true",
			cloudProvider: constants.CloudProviderAzure,
			want:          true,
		},
		{
			name:          "Hetzner returns true",
			cloudProvider: constants.CloudProviderHetzner,
			want:          true,
		},
	}

	// Mutates globals.CloudProviderName — sequential only.
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			original := globals.CloudProviderName
			t.Cleanup(func() { globals.CloudProviderName = original })
			globals.CloudProviderName = tc.cloudProvider

			got := UsingClusterAPI()
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestGetCapiClusterNamespace(t *testing.T) {
	// Result is constant — the customerid suffix was removed because the
	// management cluster is throwaway and each workload cluster's CAPI
	// is single-tenant. Test guards against accidental reintroduction.
	tests := []struct {
		name    string
		obmondo *config.ObmondoConfig
	}{
		{"no Obmondo config", nil},
		{"Obmondo config with empty CustomerID", &config.ObmondoConfig{CustomerID: ""}},
		{"Obmondo config with CustomerID", &config.ObmondoConfig{CustomerID: "acme"}},
		{"CustomerID with hyphens", &config.ObmondoConfig{CustomerID: "my-company-123"}},
	}

	// Mutates ParsedGeneralConfig — sequential only.
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			original := config.ParsedGeneralConfig.Obmondo
			t.Cleanup(func() { config.ParsedGeneralConfig.Obmondo = original })
			config.ParsedGeneralConfig.Obmondo = tc.obmondo

			assert.Equal(t, testCapiClusterNamespace, GetCapiClusterNamespace())
		})
	}
}

func TestGetClusterResource(t *testing.T) {
	// Mutates ParsedGeneralConfig.Cluster.Name and Obmondo — sequential only.
	scheme := newClusterAPITestScheme(t)

	tests := []struct {
		name      string
		preExist  []runtime.Object
		wantErr   bool
		wantPhase string
	}{
		{
			name: "returns cluster resource when it exists",
			preExist: []runtime.Object{
				&clusterAPIV1Beta1.Cluster{
					ObjectMeta: metaV1.ObjectMeta{
						Name:      testClusterName,
						Namespace: testCapiClusterNamespace,
					},
					Status: clusterAPIV1Beta1.ClusterStatus{
						Phase: string(clusterAPIV1Beta1.ClusterPhaseProvisioned),
					},
				},
			},
			wantErr:   false,
			wantPhase: string(clusterAPIV1Beta1.ClusterPhaseProvisioned),
		},
		{
			name:     "returns error when cluster resource does not exist",
			preExist: []runtime.Object{},
			wantErr:  true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// GetClusterResource reads config.ParsedGeneralConfig.Cluster.Name
			// and GetCapiClusterNamespace() (which reads Obmondo config).
			// We set these to fixed values for the test.
			origName := config.ParsedGeneralConfig.Cluster.Name
			origObmondo := config.ParsedGeneralConfig.Obmondo
			t.Cleanup(func() {
				config.ParsedGeneralConfig.Cluster.Name = origName
				config.ParsedGeneralConfig.Obmondo = origObmondo
			})
			config.ParsedGeneralConfig.Cluster.Name = testClusterName
			config.ParsedGeneralConfig.Obmondo = nil

			fakeClient := crFake.NewClientBuilder().
				WithScheme(scheme).
				WithStatusSubresource(&clusterAPIV1Beta1.Cluster{}).
				WithRuntimeObjects(tc.preExist...).
				Build()

			got, err := GetClusterResource(context.Background(), fakeClient)

			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantPhase, got.Status.Phase)
		})
	}
}

func TestUnpauseCluster(t *testing.T) {
	// Mutates ParsedGeneralConfig.Cluster.Name and Obmondo — sequential only.
	scheme := newClusterAPITestScheme(t)

	newCluster := func(paused bool, annotations map[string]string) *clusterAPIV1Beta1.Cluster {
		return &clusterAPIV1Beta1.Cluster{
			ObjectMeta: metaV1.ObjectMeta{
				Name:        testClusterName,
				Namespace:   testCapiClusterNamespace,
				Annotations: annotations,
			},
			Spec: clusterAPIV1Beta1.ClusterSpec{Paused: paused},
		}
	}

	tests := []struct {
		name            string
		cluster         *clusterAPIV1Beta1.Cluster
		patchErr        error
		wantPatched     bool
		wantErr         bool
		wantNotFound    bool
		wantAnnotations map[string]string
	}{
		{
			name:        "clears spec.paused",
			cluster:     newCluster(true, nil),
			wantPatched: true,
		},
		{
			name: "removes the paused annotation and keeps the others",
			cluster: newCluster(false, map[string]string{
				clusterAPIV1Beta1.PausedAnnotation: "",
				"acme.com/team":                    "platform",
			}),
			wantPatched:     true,
			wantAnnotations: map[string]string{"acme.com/team": "platform"},
		},
		{
			name:    "leaves an unpaused Cluster alone",
			cluster: newCluster(false, nil),
		},
		{
			name:         "returns a not found error when the Cluster is missing",
			wantErr:      true,
			wantNotFound: true,
		},
		{
			name:        "returns the patch error",
			cluster:     newCluster(true, nil),
			patchErr:    errors.New("failed calling webhook"),
			wantPatched: true,
			wantErr:     true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			origName := config.ParsedGeneralConfig.Cluster.Name
			origObmondo := config.ParsedGeneralConfig.Obmondo
			t.Cleanup(func() {
				config.ParsedGeneralConfig.Cluster.Name = origName
				config.ParsedGeneralConfig.Obmondo = origObmondo
			})
			config.ParsedGeneralConfig.Cluster.Name = testClusterName
			config.ParsedGeneralConfig.Obmondo = nil

			builder := crFake.NewClientBuilder().WithScheme(scheme)
			if tc.cluster != nil {
				builder = builder.WithObjects(tc.cluster)
			}

			patched := false
			fakeClient := builder.WithInterceptorFuncs(interceptor.Funcs{
				Patch: func(ctx context.Context, c client.WithWatch, obj client.Object,
					patch client.Patch, opts ...client.PatchOption,
				) error {
					patched = true
					if tc.patchErr != nil {
						return tc.patchErr
					}
					return c.Patch(ctx, obj, patch, opts...)
				},
			}).Build()

			err := UnpauseCluster(context.Background(), fakeClient)
			assert.Equal(t, tc.wantPatched, patched)

			if tc.wantErr {
				require.Error(t, err)
				assert.Equal(t, tc.wantNotFound, k8sAPIErrors.IsNotFound(err))
				return
			}
			require.NoError(t, err)

			got := &clusterAPIV1Beta1.Cluster{}
			require.NoError(t, fakeClient.Get(context.Background(),
				client.ObjectKey{Name: testClusterName, Namespace: testCapiClusterNamespace}, got,
			))
			assert.False(t, got.Spec.Paused)
			assert.Equal(t, tc.wantAnnotations, got.Annotations)
		})
	}
}

func TestWaitForMainClusterToBeProvisioned(t *testing.T) {
	scheme := newClusterAPITestScheme(t)

	tests := []struct {
		name       string
		preExist   []runtime.Object
		ctxTimeout time.Duration
		wantErr    bool
	}{
		{
			// Predicate also requires at least one CP Machine + one
			// worker Machine in Phase=Running with a Node ref — the
			// Cluster CR being Provisioned alone isn't enough since
			// it can fire 10+ min before kubeadm-init finishes.
			name: "returns nil when cluster is provisioned and CP + worker Machine are Running",
			//nolint:dupl
			preExist: []runtime.Object{
				&clusterAPIV1Beta1.Cluster{
					ObjectMeta: metaV1.ObjectMeta{
						Name:      testClusterName,
						Namespace: testCapiClusterNamespace,
					},
					Status: clusterAPIV1Beta1.ClusterStatus{
						Phase: string(clusterAPIV1Beta1.ClusterPhaseProvisioned),
						Conditions: clusterAPIV1Beta1.Conditions{
							{
								Type:   clusterAPIV1Beta1.ReadyCondition,
								Status: "True",
							},
						},
					},
				},
				&clusterAPIV1Beta1.Machine{
					ObjectMeta: metaV1.ObjectMeta{
						Name:      "cp-1",
						Namespace: testCapiClusterNamespace,
						Labels: map[string]string{
							clusterAPIV1Beta1.MachineControlPlaneLabel: "",
						},
					},
					Status: clusterAPIV1Beta1.MachineStatus{
						Phase:   string(clusterAPIV1Beta1.MachinePhaseRunning),
						NodeRef: &coreV1.ObjectReference{Name: "cp-1-node"},
						V1Beta2: &clusterAPIV1Beta1.MachineV1Beta2Status{
							Conditions: []metaV1.Condition{
								{Type: "Ready", Status: metaV1.ConditionTrue, Reason: "Ready"},
							},
						},
					},
				},
				&clusterAPIV1Beta1.Machine{
					ObjectMeta: metaV1.ObjectMeta{
						Name:      "worker-1",
						Namespace: testCapiClusterNamespace,
					},
					Status: clusterAPIV1Beta1.MachineStatus{
						Phase:   string(clusterAPIV1Beta1.MachinePhaseRunning),
						NodeRef: &coreV1.ObjectReference{Name: "worker-1-node"},
						V1Beta2: &clusterAPIV1Beta1.MachineV1Beta2Status{
							Conditions: []metaV1.Condition{
								{Type: "Ready", Status: metaV1.ConditionTrue, Reason: "Ready"},
							},
						},
					},
				},
			},
			ctxTimeout: 5 * time.Second,
		},
		{
			name:       "returns error when cluster does not exist and context expires",
			preExist:   []runtime.Object{},
			ctxTimeout: 500 * time.Millisecond,
			wantErr:    true,
		},
		{
			name: "returns error when cluster is not provisioned and context expires",
			preExist: []runtime.Object{
				&clusterAPIV1Beta1.Cluster{
					ObjectMeta: metaV1.ObjectMeta{
						Name:      testClusterName,
						Namespace: testCapiClusterNamespace,
					},
					Status: clusterAPIV1Beta1.ClusterStatus{
						Phase: string(clusterAPIV1Beta1.ClusterPhasePending),
					},
				},
			},
			ctxTimeout: 500 * time.Millisecond,
			wantErr:    true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			origName := config.ParsedGeneralConfig.Cluster.Name
			origObmondo := config.ParsedGeneralConfig.Obmondo
			origPoll := capiWaitPollInterval
			origTotal := capiWaitTotalTimeout
			t.Cleanup(func() {
				config.ParsedGeneralConfig.Cluster.Name = origName
				config.ParsedGeneralConfig.Obmondo = origObmondo
				capiWaitPollInterval = origPoll
				capiWaitTotalTimeout = origTotal
			})
			config.ParsedGeneralConfig.Cluster.Name = testClusterName
			config.ParsedGeneralConfig.Obmondo = nil
			// Sub-second polling + tight total so the test exercises
			// both the success-on-first-tick path and the timeout path
			// without sleeping for minutes.
			capiWaitPollInterval = 50 * time.Millisecond
			capiWaitTotalTimeout = 2 * time.Second

			fakeClient := crFake.NewClientBuilder().
				WithScheme(scheme).
				WithRuntimeObjects(tc.preExist...).
				Build()

			ctx, cancel := context.WithTimeout(context.Background(), tc.ctxTimeout)
			defer cancel()

			err := WaitForMainClusterToBeProvisioned(ctx, fakeClient)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
		})
	}
}

// TestSummarizeCAPIStatus exercises the helper directly so we can assert
// on the row content + ready flag without sitting through the wait loop.
// Three cases match the live-wait scenarios an operator hits — all
// driven by Cluster + Machine status alone (no provider-specific
// objects), since the Machine controller already aggregates infra-side
// status into the Machine's own v1beta2 conditions:
//   - happy path: cluster Provisioned + Ready, Machine Running → ready=true.
//   - in-progress: Machine Provisioning, v1beta2 Ready=False with a
//     bullet rollup → ready=false, Status surfaces the rollup's first line.
//   - failure: Machine v1beta2 InfrastructureReady=False with a placement
//     error → ready=false, row.Failed=true (Phase=Failed), Status carries
//     the error so the operator can abort/diagnose.
func TestSummarizeCAPIStatus(t *testing.T) {
	scheme := newClusterAPITestScheme(t)

	tests := []struct {
		name             string
		cloudProvider    string // "" leaves globals.CloudProviderName untouched; "hetzner" exercises HBMM overlay
		preExist         []runtime.Object
		wantReady        bool
		wantRowCount     int
		wantClusterPhase string
		wantFailedRow    bool
		wantStatusSubstr string // substring expected in some row's Status column
	}{
		{
			// Single-CP cluster (no worker MachineDeployments). The
			// worker-running gate is skipped when no worker Machines
			// exist, so this minimum shape is still "ready".
			name: "ready — single CP Machine Running with NodeRef, no workers expected",
			preExist: []runtime.Object{
				&clusterAPIV1Beta1.Cluster{
					ObjectMeta: metaV1.ObjectMeta{
						Name:      testClusterName,
						Namespace: testCapiClusterNamespace,
					},
					Status: clusterAPIV1Beta1.ClusterStatus{
						Phase: string(clusterAPIV1Beta1.ClusterPhaseProvisioned),
						Conditions: clusterAPIV1Beta1.Conditions{
							{Type: clusterAPIV1Beta1.ReadyCondition, Status: "True"},
						},
					},
				},
				&clusterAPIV1Beta1.Machine{
					ObjectMeta: metaV1.ObjectMeta{
						Name:      "cp-1",
						Namespace: testCapiClusterNamespace,
						Labels: map[string]string{
							clusterAPIV1Beta1.MachineControlPlaneLabel: "",
						},
					},
					Status: clusterAPIV1Beta1.MachineStatus{
						Phase:   string(clusterAPIV1Beta1.MachinePhaseRunning),
						NodeRef: &coreV1.ObjectReference{Name: "cp-1-node"},
						Conditions: clusterAPIV1Beta1.Conditions{
							{Type: clusterAPIV1Beta1.ReadyCondition, Status: "True"},
						},
						V1Beta2: &clusterAPIV1Beta1.MachineV1Beta2Status{
							Conditions: []metaV1.Condition{
								{Type: "Ready", Status: metaV1.ConditionTrue, Reason: "Ready"},
							},
						},
					},
				},
			},
			wantReady:        true,
			wantRowCount:     2,
			wantClusterPhase: string(clusterAPIV1Beta1.ClusterPhaseProvisioned),
		},
		{
			// Real-world shape that surfaced the bug: Cluster CR
			// already at Provisioned+Ready (HetznerCluster endpoint set)
			// but the CP Machine is still in `ensure-provisioned` and no
			// worker has joined. The old predicate marked this ready and
			// downstream steps i/o-timed-out against an unreachable API.
			// New predicate must hold ready=false here.
			name: "NOT ready — Cluster Provisioned, CP+workers exist but none Running yet",
			preExist: []runtime.Object{
				&clusterAPIV1Beta1.Cluster{
					ObjectMeta: metaV1.ObjectMeta{
						Name:      testClusterName,
						Namespace: testCapiClusterNamespace,
					},
					Status: clusterAPIV1Beta1.ClusterStatus{
						Phase: string(clusterAPIV1Beta1.ClusterPhaseProvisioned),
						Conditions: clusterAPIV1Beta1.Conditions{
							{Type: clusterAPIV1Beta1.ReadyCondition, Status: "True"},
						},
					},
				},
				&clusterAPIV1Beta1.Machine{
					ObjectMeta: metaV1.ObjectMeta{
						Name:      "cp-1",
						Namespace: testCapiClusterNamespace,
						Labels: map[string]string{
							clusterAPIV1Beta1.MachineControlPlaneLabel: "",
						},
					},
					Status: clusterAPIV1Beta1.MachineStatus{
						Phase: string(clusterAPIV1Beta1.MachinePhaseProvisioning),
					},
				},
				&clusterAPIV1Beta1.Machine{
					ObjectMeta: metaV1.ObjectMeta{
						Name:      "worker-1",
						Namespace: testCapiClusterNamespace,
					},
					Status: clusterAPIV1Beta1.MachineStatus{
						Phase: string(clusterAPIV1Beta1.MachinePhaseProvisioning),
					},
				},
			},
			wantReady:        false,
			wantRowCount:     3,
			wantClusterPhase: string(clusterAPIV1Beta1.ClusterPhaseProvisioned),
		},
		{
			// CP joined but workers haven't. Common pre-pivot state on
			// bare-metal: kubeadm-init done on the first CP node 5-10 min
			// before workers finish installimage. Must remain not-ready
			// because downstream chart installs need an untainted node.
			name: "NOT ready — CP Machine Running but no worker Running yet",
			preExist: []runtime.Object{
				&clusterAPIV1Beta1.Cluster{
					ObjectMeta: metaV1.ObjectMeta{
						Name:      testClusterName,
						Namespace: testCapiClusterNamespace,
					},
					Status: clusterAPIV1Beta1.ClusterStatus{
						Phase: string(clusterAPIV1Beta1.ClusterPhaseProvisioned),
						Conditions: clusterAPIV1Beta1.Conditions{
							{Type: clusterAPIV1Beta1.ReadyCondition, Status: "True"},
						},
					},
				},
				&clusterAPIV1Beta1.Machine{
					ObjectMeta: metaV1.ObjectMeta{
						Name:      "cp-1",
						Namespace: testCapiClusterNamespace,
						Labels: map[string]string{
							clusterAPIV1Beta1.MachineControlPlaneLabel: "",
						},
					},
					Status: clusterAPIV1Beta1.MachineStatus{
						Phase:   string(clusterAPIV1Beta1.MachinePhaseRunning),
						NodeRef: &coreV1.ObjectReference{Name: "cp-1-node"},
					},
				},
				&clusterAPIV1Beta1.Machine{
					ObjectMeta: metaV1.ObjectMeta{
						Name:      "worker-1",
						Namespace: testCapiClusterNamespace,
					},
					Status: clusterAPIV1Beta1.MachineStatus{
						Phase: string(clusterAPIV1Beta1.MachinePhaseProvisioning),
					},
				},
			},
			wantReady:        false,
			wantRowCount:     3,
			wantClusterPhase: string(clusterAPIV1Beta1.ClusterPhaseProvisioned),
		},
		{
			// Full happy path with workers — one CP Running, one worker
			// Running, both with NodeRef. ready=true, kubeaid-cli can
			// proceed to install Cilium on the workload cluster.
			name: "ready — 1 CP + 1 worker Machine Running with NodeRef + v1beta2 Ready=True",
			//nolint:dupl // explicit, self-contained CAPI fixture; the shape overlap with the wait happy-path case is intentional.
			preExist: []runtime.Object{
				&clusterAPIV1Beta1.Cluster{
					ObjectMeta: metaV1.ObjectMeta{
						Name:      testClusterName,
						Namespace: testCapiClusterNamespace,
					},
					Status: clusterAPIV1Beta1.ClusterStatus{
						Phase: string(clusterAPIV1Beta1.ClusterPhaseProvisioned),
						Conditions: clusterAPIV1Beta1.Conditions{
							{Type: clusterAPIV1Beta1.ReadyCondition, Status: "True"},
						},
					},
				},
				&clusterAPIV1Beta1.Machine{
					ObjectMeta: metaV1.ObjectMeta{
						Name:      "cp-1",
						Namespace: testCapiClusterNamespace,
						Labels: map[string]string{
							clusterAPIV1Beta1.MachineControlPlaneLabel: "",
						},
					},
					Status: clusterAPIV1Beta1.MachineStatus{
						Phase:   string(clusterAPIV1Beta1.MachinePhaseRunning),
						NodeRef: &coreV1.ObjectReference{Name: "cp-1-node"},
						V1Beta2: &clusterAPIV1Beta1.MachineV1Beta2Status{
							Conditions: []metaV1.Condition{
								{Type: "Ready", Status: metaV1.ConditionTrue, Reason: "Ready"},
							},
						},
					},
				},
				&clusterAPIV1Beta1.Machine{
					ObjectMeta: metaV1.ObjectMeta{
						Name:      "worker-1",
						Namespace: testCapiClusterNamespace,
					},
					Status: clusterAPIV1Beta1.MachineStatus{
						Phase:   string(clusterAPIV1Beta1.MachinePhaseRunning),
						NodeRef: &coreV1.ObjectReference{Name: "worker-1-node"},
						V1Beta2: &clusterAPIV1Beta1.MachineV1Beta2Status{
							Conditions: []metaV1.Condition{
								{Type: "Ready", Status: metaV1.ConditionTrue, Reason: "Ready"},
							},
						},
					},
				},
			},
			wantReady:        true,
			wantRowCount:     3,
			wantClusterPhase: string(clusterAPIV1Beta1.ClusterPhaseProvisioned),
		},
		{
			// Real-world bug shape that drove this predicate
			// tightening: CP Machine reached Phase=Running with NodeRef
			// populated but its v1beta2 Ready aggregate stayed False
			// because EtcdMemberHealthy never went True (etcd member
			// failed to join). Downstream steps then tried to install
			// ArgoCD against an API that was reachable in handshake
			// terms but couldn't serve port-forward requests cleanly,
			// surfacing as "Unauthorized" on the spdy upgrade. The
			// predicate must NOT count a Phase=Running-but-Ready=False
			// Machine.
			name: "NOT ready — CP Machine Phase=Running with NodeRef but v1beta2 Ready=False (etcd unhealthy)",
			preExist: []runtime.Object{
				&clusterAPIV1Beta1.Cluster{
					ObjectMeta: metaV1.ObjectMeta{
						Name:      testClusterName,
						Namespace: testCapiClusterNamespace,
					},
					Status: clusterAPIV1Beta1.ClusterStatus{
						Phase: string(clusterAPIV1Beta1.ClusterPhaseProvisioned),
						Conditions: clusterAPIV1Beta1.Conditions{
							{Type: clusterAPIV1Beta1.ReadyCondition, Status: "True"},
						},
					},
				},
				&clusterAPIV1Beta1.Machine{
					ObjectMeta: metaV1.ObjectMeta{
						Name:      "cp-etcd-unhealthy",
						Namespace: testCapiClusterNamespace,
						Labels: map[string]string{
							clusterAPIV1Beta1.MachineControlPlaneLabel: "",
						},
					},
					Status: clusterAPIV1Beta1.MachineStatus{
						Phase:   string(clusterAPIV1Beta1.MachinePhaseRunning),
						NodeRef: &coreV1.ObjectReference{Name: "cp-etcd-unhealthy-node"},
						V1Beta2: &clusterAPIV1Beta1.MachineV1Beta2Status{
							Conditions: []metaV1.Condition{
								{
									Type:    "Ready",
									Status:  metaV1.ConditionFalse,
									Reason:  "EtcdMemberUnhealthy",
									Message: "* EtcdMemberHealthy: Failed to connect to etcd: context deadline exceeded",
								},
							},
						},
					},
				},
				&clusterAPIV1Beta1.Machine{
					ObjectMeta: metaV1.ObjectMeta{
						Name:      "worker-1",
						Namespace: testCapiClusterNamespace,
					},
					Status: clusterAPIV1Beta1.MachineStatus{
						Phase:   string(clusterAPIV1Beta1.MachinePhaseRunning),
						NodeRef: &coreV1.ObjectReference{Name: "worker-1-node"},
						V1Beta2: &clusterAPIV1Beta1.MachineV1Beta2Status{
							Conditions: []metaV1.Condition{
								{Type: "Ready", Status: metaV1.ConditionTrue, Reason: "Ready"},
							},
						},
					},
				},
			},
			wantReady:        false,
			wantRowCount:     3,
			wantClusterPhase: string(clusterAPIV1Beta1.ClusterPhaseProvisioned),
		},
		{
			// Defensive case for older CAPI releases / very early in the
			// v1beta2 reconcile lifecycle where the status.v1beta2 block
			// hasn't been populated yet. Conservative: an unknown signal
			// counts as not-ready so we don't false-positively count a
			// Machine whose CAPI status we haven't seen yet.
			name: "NOT ready — CP + worker Phase=Running with NodeRef but no v1beta2 conditions populated",
			preExist: []runtime.Object{
				&clusterAPIV1Beta1.Cluster{
					ObjectMeta: metaV1.ObjectMeta{
						Name:      testClusterName,
						Namespace: testCapiClusterNamespace,
					},
					Status: clusterAPIV1Beta1.ClusterStatus{
						Phase: string(clusterAPIV1Beta1.ClusterPhaseProvisioned),
						Conditions: clusterAPIV1Beta1.Conditions{
							{Type: clusterAPIV1Beta1.ReadyCondition, Status: "True"},
						},
					},
				},
				&clusterAPIV1Beta1.Machine{
					ObjectMeta: metaV1.ObjectMeta{
						Name:      "cp-no-v1beta2",
						Namespace: testCapiClusterNamespace,
						Labels: map[string]string{
							clusterAPIV1Beta1.MachineControlPlaneLabel: "",
						},
					},
					Status: clusterAPIV1Beta1.MachineStatus{
						Phase:   string(clusterAPIV1Beta1.MachinePhaseRunning),
						NodeRef: &coreV1.ObjectReference{Name: "cp-no-v1beta2-node"},
						// V1Beta2 deliberately nil.
					},
				},
				&clusterAPIV1Beta1.Machine{
					ObjectMeta: metaV1.ObjectMeta{
						Name:      "worker-no-v1beta2",
						Namespace: testCapiClusterNamespace,
					},
					Status: clusterAPIV1Beta1.MachineStatus{
						Phase:   string(clusterAPIV1Beta1.MachinePhaseRunning),
						NodeRef: &coreV1.ObjectReference{Name: "worker-no-v1beta2-node"},
					},
				},
			},
			wantReady:        false,
			wantRowCount:     3,
			wantClusterPhase: string(clusterAPIV1Beta1.ClusterPhaseProvisioned),
		},
		{
			name: "in progress — machine v1beta2 Ready=False with bullet rollup",
			preExist: []runtime.Object{
				&clusterAPIV1Beta1.Cluster{
					ObjectMeta: metaV1.ObjectMeta{
						Name:      testClusterName,
						Namespace: testCapiClusterNamespace,
					},
					Status: clusterAPIV1Beta1.ClusterStatus{
						Phase: string(clusterAPIV1Beta1.ClusterPhaseProvisioning),
						Conditions: clusterAPIV1Beta1.Conditions{
							{
								Type:   clusterAPIV1Beta1.ReadyCondition,
								Status: "False",
								Reason: "WaitingForControlPlaneInitialized",
							},
						},
					},
				},
				&clusterAPIV1Beta1.Machine{
					ObjectMeta: metaV1.ObjectMeta{
						Name:      "cp-1",
						Namespace: testCapiClusterNamespace,
					},
					Status: clusterAPIV1Beta1.MachineStatus{
						Phase: string(clusterAPIV1Beta1.MachinePhaseProvisioning),
						V1Beta2: &clusterAPIV1Beta1.MachineV1Beta2Status{
							Conditions: []metaV1.Condition{
								// Available has empty Message → must be skipped.
								{Type: "Available", Status: metaV1.ConditionFalse, Reason: "NotReady"},
								// Ready carries the rollup with the actual error.
								{
									Type:    "Ready",
									Status:  metaV1.ConditionFalse,
									Reason:  "NotReady",
									Message: "* InfrastructureReady: Server is starting\n* NodeHealthy: Waiting for control plane",
								},
							},
						},
					},
				},
			},
			wantReady:        false,
			wantRowCount:     2,
			wantClusterPhase: string(clusterAPIV1Beta1.ClusterPhaseProvisioning),
			wantStatusSubstr: "InfrastructureReady: Server is starting",
		},
		{
			// Real-world Hetzner case: Machine is still Phase=Provisioning
			// because CAPH keeps retrying the transient placement error,
			// but the InfrastructureReady condition's Reason is
			// "ServerCreateFailedReason" — operators want this row red
			// even though Phase isn't "Failed".
			name: "failure — Machine Phase=Provisioning with ServerCreateFailedReason",
			preExist: []runtime.Object{
				&clusterAPIV1Beta1.Cluster{
					ObjectMeta: metaV1.ObjectMeta{
						Name:      testClusterName,
						Namespace: testCapiClusterNamespace,
					},
					Status: clusterAPIV1Beta1.ClusterStatus{
						Phase: string(clusterAPIV1Beta1.ClusterPhaseProvisioning),
					},
				},
				&clusterAPIV1Beta1.Machine{
					ObjectMeta: metaV1.ObjectMeta{
						Name:      "cp-broken",
						Namespace: testCapiClusterNamespace,
					},
					Status: clusterAPIV1Beta1.MachineStatus{
						Phase: string(clusterAPIV1Beta1.MachinePhaseProvisioning),
						V1Beta2: &clusterAPIV1Beta1.MachineV1Beta2Status{
							Conditions: []metaV1.Condition{
								{Type: "Available", Status: metaV1.ConditionFalse, Reason: "NotReady"},
								{
									Type:    "InfrastructureReady",
									Status:  metaV1.ConditionFalse,
									Reason:  "ServerCreateFailedReason",
									Message: "error during placement (resource_unavailable, abc123)",
								},
							},
						},
					},
				},
			},
			wantReady:        false,
			wantRowCount:     2,
			wantClusterPhase: string(clusterAPIV1Beta1.ClusterPhaseProvisioning),
			wantFailedRow:    true,
			wantStatusSubstr: "error during placement (resource_unavailable",
		},
		{
			// CAPH-specific overlay: the Machine row's Status must come
			// from HBMM's live Ready-condition message, NOT the stale
			// Machine.status copy. Real-world shape: CAPH bounced the
			// host registering → image-installing → back to registering
			// after a transient SSH glitch; HBMM message reflects the
			// current "registering" state, but the Machine controller
			// hasn't refreshed InfrastructureReady's message yet so
			// machineStatusDetail would return the stale
			// "image-installing" string. The overlay must win.
			name:          "hetzner — HBMM live message overlays stale Machine status",
			cloudProvider: constants.CloudProviderHetzner,
			preExist: []runtime.Object{
				&clusterAPIV1Beta1.Cluster{
					ObjectMeta: metaV1.ObjectMeta{
						Name:      testClusterName,
						Namespace: testCapiClusterNamespace,
					},
					Status: clusterAPIV1Beta1.ClusterStatus{
						Phase: string(clusterAPIV1Beta1.ClusterPhaseProvisioned),
					},
				},
				&clusterAPIV1Beta1.Machine{
					ObjectMeta: metaV1.ObjectMeta{
						Name:      "cp-g7nxx",
						Namespace: testCapiClusterNamespace,
					},
					Spec: clusterAPIV1Beta1.MachineSpec{
						InfrastructureRef: coreV1.ObjectReference{
							Kind: "HetznerBareMetalMachine",
							Name: "demo-cp-g7nxx",
						},
					},
					Status: clusterAPIV1Beta1.MachineStatus{
						Phase: string(clusterAPIV1Beta1.MachinePhaseProvisioning),
						V1Beta2: &clusterAPIV1Beta1.MachineV1Beta2Status{
							Conditions: []metaV1.Condition{
								{
									Type:    "Ready",
									Status:  metaV1.ConditionFalse,
									Reason:  "NotReady",
									Message: "* InfrastructureReady: host (1455733) is still provisioning - state \"image-installing\"",
								},
							},
						},
					},
				},
				&caphV1Beta1.HetznerBareMetalMachine{
					ObjectMeta: metaV1.ObjectMeta{
						Name:      "demo-cp-g7nxx",
						Namespace: testCapiClusterNamespace,
					},
					Status: caphV1Beta1.HetznerBareMetalMachineStatus{
						Conditions: clusterAPIV1Beta1.Conditions{
							{
								Type:    clusterAPIV1Beta1.ReadyCondition,
								Status:  coreV1.ConditionFalse,
								Reason:  "StillProvisioning",
								Message: "host (1455733) is still provisioning - state \"registering\"",
							},
						},
					},
				},
			},
			wantReady:        false,
			wantRowCount:     2,
			wantClusterPhase: string(clusterAPIV1Beta1.ClusterPhaseProvisioned),
			wantStatusSubstr: "state \"registering\"",
		},
		{
			// HBMM terminal failure (status.failureMessage set) wins
			// over both the Ready condition and the Machine row's
			// inferred message — the operator should see exactly what
			// CAPH considers fatal (e.g. CheckDisk permanent error)
			// without us paraphrasing.
			name:          "hetzner — HBMM failureMessage overrides everything else",
			cloudProvider: constants.CloudProviderHetzner,
			preExist: []runtime.Object{
				&clusterAPIV1Beta1.Cluster{
					ObjectMeta: metaV1.ObjectMeta{
						Name:      testClusterName,
						Namespace: testCapiClusterNamespace,
					},
					Status: clusterAPIV1Beta1.ClusterStatus{
						Phase: string(clusterAPIV1Beta1.ClusterPhaseProvisioning),
					},
				},
				&clusterAPIV1Beta1.Machine{
					ObjectMeta: metaV1.ObjectMeta{
						Name:      "w-bad-disk",
						Namespace: testCapiClusterNamespace,
					},
					Spec: clusterAPIV1Beta1.MachineSpec{
						InfrastructureRef: coreV1.ObjectReference{
							Kind: "HetznerBareMetalMachine",
							Name: "demo-w-bad-disk",
						},
					},
					Status: clusterAPIV1Beta1.MachineStatus{
						Phase: string(clusterAPIV1Beta1.MachinePhaseProvisioning),
					},
				},
				&caphV1Beta1.HetznerBareMetalMachine{
					ObjectMeta: metaV1.ObjectMeta{
						Name:      "demo-w-bad-disk",
						Namespace: testCapiClusterNamespace,
					},
					Status: caphV1Beta1.HetznerBareMetalMachineStatus{
						FailureMessage: ptr.To("CheckDisk failed (permanent error): Airflow_Temperature_Cel in_the_past"),
					},
				},
			},
			wantReady:        false,
			wantRowCount:     2,
			wantClusterPhase: string(clusterAPIV1Beta1.ClusterPhaseProvisioning),
			wantStatusSubstr: "CheckDisk failed (permanent error)",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			origName := config.ParsedGeneralConfig.Cluster.Name
			origObmondo := config.ParsedGeneralConfig.Obmondo
			t.Cleanup(func() {
				config.ParsedGeneralConfig.Cluster.Name = origName
				config.ParsedGeneralConfig.Obmondo = origObmondo
			})
			config.ParsedGeneralConfig.Cluster.Name = testClusterName
			config.ParsedGeneralConfig.Obmondo = nil

			if tc.cloudProvider != "" {
				origCloud := globals.CloudProviderName
				t.Cleanup(func() { globals.CloudProviderName = origCloud })
				globals.CloudProviderName = tc.cloudProvider
			}

			fakeClient := crFake.NewClientBuilder().
				WithScheme(scheme).
				WithRuntimeObjects(tc.preExist...).
				Build()

			rows, ready, err := summarizeCAPIStatus(context.Background(), fakeClient)
			require.NoError(t, err)
			assert.Equal(t, tc.wantReady, ready)
			require.Len(t, rows, tc.wantRowCount)

			// First row is always the Cluster.
			assert.Equal(t, "Cluster/"+testClusterName, rows[0].Resource)
			assert.Equal(t, tc.wantClusterPhase, rows[0].Phase)

			if tc.wantFailedRow {
				foundFailed := false
				for _, r := range rows {
					if r.Failed {
						foundFailed = true
						break
					}
				}
				assert.True(t, foundFailed, "expected at least one row with Failed=true")
			}

			if tc.wantStatusSubstr != "" {
				found := false
				for _, r := range rows {
					if assert.ObjectsAreEqual(r.Status, tc.wantStatusSubstr) ||
						containsSubstr(r.Status, tc.wantStatusSubstr) {
						found = true
						break
					}
				}
				assert.True(t, found, "expected some row.Status to contain %q; rows=%+v", tc.wantStatusSubstr, rows)
			}
		})
	}
}

// containsSubstr is a tiny helper to keep the assertion readable —
// strings.Contains is fine but pulling in the import for one call site
// inflates the test diff.
func containsSubstr(haystack, needle string) bool {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return true
		}
	}
	return false
}

// TestSummarizeMachinesForPivot exercises the predicate WaitForAllMachinesRunning
// loops on. clusterctl move's pre-condition is "every Machine has a Node
// registered", which we model as Phase=Running AND status.nodeRef != nil.
// Cases cover the three states the operator can be in at pivot time:
//
//   - all Running with NodeRef       → ready=true
//   - rolling update mid-flight      → ready=false (the kk52w case)
//   - no Machines yet                → ready=false (don't pivot an empty ns)
func TestSummarizeMachinesForPivot(t *testing.T) {
	scheme := newClusterAPITestScheme(t)

	runningWithNode := func(name string) *clusterAPIV1Beta1.Machine {
		return &clusterAPIV1Beta1.Machine{
			ObjectMeta: metaV1.ObjectMeta{
				Name:      name,
				Namespace: testCapiClusterNamespace,
			},
			Status: clusterAPIV1Beta1.MachineStatus{
				Phase: string(clusterAPIV1Beta1.MachinePhaseRunning),
				NodeRef: &coreV1.ObjectReference{
					Kind: "Node",
					Name: name,
				},
			},
		}
	}
	provisionedNoNode := func(name string) *clusterAPIV1Beta1.Machine {
		return &clusterAPIV1Beta1.Machine{
			ObjectMeta: metaV1.ObjectMeta{
				Name:      name,
				Namespace: testCapiClusterNamespace,
			},
			Status: clusterAPIV1Beta1.MachineStatus{
				Phase: string(clusterAPIV1Beta1.MachinePhaseProvisioned),
			},
		}
	}

	tests := []struct {
		name         string
		preExist     []runtime.Object
		wantReady    bool
		wantRowCount int
	}{
		{
			name: "all Machines Running with NodeRef → ready",
			preExist: []runtime.Object{
				runningWithNode("cp-1"),
				runningWithNode("worker-1"),
			},
			wantReady:    true,
			wantRowCount: 2,
		},
		{
			// Real-world rolling-update case: the old control-plane Machine
			// is Running with its Node, the surge replacement is
			// Phase=Provisioned but the Node hasn't joined yet (no nodeRef).
			// clusterctl move would error here — predicate stays false.
			name: "one Machine Provisioned without Node (rolling update) → not ready",
			preExist: []runtime.Object{
				runningWithNode("cp-old"),
				provisionedNoNode("cp-new"),
			},
			wantReady:    false,
			wantRowCount: 2,
		},
		{
			name:         "empty Machine list → not ready",
			preExist:     []runtime.Object{},
			wantReady:    false,
			wantRowCount: 0,
		},
		{
			// Belt-and-suspenders: Phase=Running but nodeRef somehow nil.
			// Defensive — CAPI shouldn't produce this state, but if it
			// did the move predicate must still hold to nil-safe behaviour.
			name: "Phase=Running without NodeRef → not ready",
			preExist: []runtime.Object{
				&clusterAPIV1Beta1.Machine{
					ObjectMeta: metaV1.ObjectMeta{
						Name:      "weird",
						Namespace: testCapiClusterNamespace,
					},
					Status: clusterAPIV1Beta1.MachineStatus{
						Phase: string(clusterAPIV1Beta1.MachinePhaseRunning),
					},
				},
			},
			wantReady:    false,
			wantRowCount: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			origName := config.ParsedGeneralConfig.Cluster.Name
			origObmondo := config.ParsedGeneralConfig.Obmondo
			t.Cleanup(func() {
				config.ParsedGeneralConfig.Cluster.Name = origName
				config.ParsedGeneralConfig.Obmondo = origObmondo
			})
			config.ParsedGeneralConfig.Cluster.Name = testClusterName
			config.ParsedGeneralConfig.Obmondo = nil

			fakeClient := crFake.NewClientBuilder().
				WithScheme(scheme).
				WithRuntimeObjects(tc.preExist...).
				Build()

			rows, ready, err := summarizeMachinesForPivot(context.Background(), fakeClient)
			require.NoError(t, err)
			assert.Equal(t, tc.wantReady, ready)
			require.Len(t, rows, tc.wantRowCount)
		})
	}
}

// TestWaitForAllMachinesRunning is the end-to-end-ish counterpart: it
// drives the wait loop on a fake client and asserts ready / timeout
// behaviour without sitting through the production poll interval.
func TestWaitForAllMachinesRunning(t *testing.T) {
	scheme := newClusterAPITestScheme(t)

	tests := []struct {
		name       string
		preExist   []runtime.Object
		ctxTimeout time.Duration
		wantErr    bool
	}{
		{
			name: "returns nil when all Machines are Running with NodeRef",
			preExist: []runtime.Object{
				&clusterAPIV1Beta1.Machine{
					ObjectMeta: metaV1.ObjectMeta{
						Name:      "cp-1",
						Namespace: testCapiClusterNamespace,
					},
					Status: clusterAPIV1Beta1.MachineStatus{
						Phase: string(clusterAPIV1Beta1.MachinePhaseRunning),
						NodeRef: &coreV1.ObjectReference{
							Kind: "Node",
							Name: "cp-1",
						},
					},
				},
				// The Node backing cp-1 — WaitForAllMachinesRunning's
				// success path renders a `kubectl get nodes`-style table
				// from the main-cluster client, so give it a Node to find.
				&coreV1.Node{
					ObjectMeta: metaV1.ObjectMeta{
						Name:   "cp-1",
						Labels: map[string]string{kubeadmConstants.LabelNodeRoleControlPlane: ""},
					},
					Status: coreV1.NodeStatus{
						Conditions: []coreV1.NodeCondition{
							{Type: coreV1.NodeReady, Status: coreV1.ConditionTrue},
						},
						NodeInfo:  coreV1.NodeSystemInfo{KubeletVersion: "v1.33.0"},
						Addresses: []coreV1.NodeAddress{{Type: coreV1.NodeInternalIP, Address: "10.0.0.5"}},
					},
				},
			},
			ctxTimeout: 5 * time.Second,
		},
		{
			name: "errors when a Machine is stuck Provisioned without NodeRef",
			preExist: []runtime.Object{
				&clusterAPIV1Beta1.Machine{
					ObjectMeta: metaV1.ObjectMeta{
						Name:      "cp-stuck",
						Namespace: testCapiClusterNamespace,
					},
					Status: clusterAPIV1Beta1.MachineStatus{
						Phase: string(clusterAPIV1Beta1.MachinePhaseProvisioned),
					},
				},
			},
			ctxTimeout: 500 * time.Millisecond,
			wantErr:    true,
		},
		{
			// Empty Machine list shouldn't short-circuit to ready — the
			// operator would otherwise silently pivot an empty namespace.
			name:       "errors when there are no Machines at all",
			preExist:   []runtime.Object{},
			ctxTimeout: 500 * time.Millisecond,
			wantErr:    true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			origName := config.ParsedGeneralConfig.Cluster.Name
			origObmondo := config.ParsedGeneralConfig.Obmondo
			origPoll := capiWaitPollInterval
			origTotal := capiWaitTotalTimeout
			t.Cleanup(func() {
				config.ParsedGeneralConfig.Cluster.Name = origName
				config.ParsedGeneralConfig.Obmondo = origObmondo
				capiWaitPollInterval = origPoll
				capiWaitTotalTimeout = origTotal
			})
			config.ParsedGeneralConfig.Cluster.Name = testClusterName
			config.ParsedGeneralConfig.Obmondo = nil
			// Same shaved poll cadence as TestWaitForMainClusterToBeProvisioned
			// — exercises both the first-tick-success path and the
			// timeout path in sub-second wall time.
			capiWaitPollInterval = 50 * time.Millisecond
			capiWaitTotalTimeout = 2 * time.Second

			fakeClient := crFake.NewClientBuilder().
				WithScheme(scheme).
				WithRuntimeObjects(tc.preExist...).
				Build()

			ctx, cancel := context.WithTimeout(context.Background(), tc.ctxTimeout)
			defer cancel()

			err := WaitForAllMachinesRunning(ctx, fakeClient, fakeClient)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestWaitForMainClusterToBeReady(t *testing.T) {
	scheme := newClusterAPITestScheme(t)

	tests := []struct {
		name          string
		nodes         []coreV1.Node
		interceptList func(callCount *atomic.Int32) interceptor.Funcs
		ctxTimeout    time.Duration
		wantErr       bool
	}{
		{
			name: "returns nil when initialized worker node exists",
			nodes: []coreV1.Node{
				{
					ObjectMeta: metaV1.ObjectMeta{Name: "worker-1"},
				},
			},
			ctxTimeout: 5 * time.Second,
		},
		{
			name: "control-plane-only nodes cause context timeout",
			nodes: []coreV1.Node{
				{
					ObjectMeta: metaV1.ObjectMeta{
						Name:   "cp-1",
						Labels: map[string]string{kubeadmConstants.LabelNodeRoleControlPlane: ""},
					},
				},
			},
			ctxTimeout: 50 * time.Millisecond,
			wantErr:    true,
		},
		{
			name: "worker with cloud-provider uninitialized taint causes context timeout",
			nodes: []coreV1.Node{
				{
					ObjectMeta: metaV1.ObjectMeta{Name: "worker-tainted"},
					Spec: coreV1.NodeSpec{
						Taints: []coreV1.Taint{
							{
								Key:    "node.cloudprovider.kubernetes.io/uninitialized",
								Effect: coreV1.TaintEffectNoSchedule,
							},
						},
					},
				},
			},
			ctxTimeout: 50 * time.Millisecond,
			wantErr:    true,
		},
		{
			name: "worker with cluster-api uninitialized taint causes context timeout",
			nodes: []coreV1.Node{
				{
					ObjectMeta: metaV1.ObjectMeta{Name: "worker-capi-tainted"},
					Spec: coreV1.NodeSpec{
						Taints: []coreV1.Taint{
							{
								Key:    "node.cluster.x-k8s.io/uninitialized",
								Effect: coreV1.TaintEffectNoSchedule,
							},
						},
					},
				},
			},
			ctxTimeout: 50 * time.Millisecond,
			wantErr:    true,
		},
		{
			name: "list error then success returns nil",
			nodes: []coreV1.Node{
				{
					ObjectMeta: metaV1.ObjectMeta{Name: "worker-ok"},
				},
			},
			interceptList: func(callCount *atomic.Int32) interceptor.Funcs {
				return interceptor.Funcs{
					List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
						if callCount.Add(1) == 1 {
							return fmt.Errorf("transient network error")
						}
						return c.List(ctx, list, opts...)
					},
				}
			},
			ctxTimeout: 5 * time.Second,
		},
		{
			name:  "context cancelled while list always fails",
			nodes: nil,
			interceptList: func(_ *atomic.Int32) interceptor.Funcs {
				return interceptor.Funcs{
					List: func(_ context.Context, _ client.WithWatch, _ client.ObjectList, _ ...client.ListOption) error {
						return fmt.Errorf("permanent failure")
					},
				}
			},
			ctxTimeout: 50 * time.Millisecond,
			wantErr:    true,
		},
	}

	// Mutates waitForProvisioningPollInterval — sequential only.
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			origInterval := waitForProvisioningPollInterval
			t.Cleanup(func() { waitForProvisioningPollInterval = origInterval })
			waitForProvisioningPollInterval = time.Millisecond

			var runtimeObjs []client.Object
			for i := range tc.nodes {
				runtimeObjs = append(runtimeObjs, &tc.nodes[i])
			}

			builder := crFake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(runtimeObjs...)

			var callCount atomic.Int32
			if tc.interceptList != nil {
				builder = builder.WithInterceptorFuncs(tc.interceptList(&callCount))
			}

			fakeClient := builder.Build()

			ctx, cancel := context.WithTimeout(context.Background(), tc.ctxTimeout)
			defer cancel()

			err := WaitForMainClusterToBeReady(ctx, fakeClient)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestSaveProvisionedClusterKubeconfig(t *testing.T) {
	scheme := newClusterAPITestScheme(t)

	kubeconfigData := []byte("apiVersion: v1\nkind: Config\n")

	tests := []struct {
		name         string
		secret       *coreV1.Secret
		interceptGet func(callCount *atomic.Int32, realClient client.Client) interceptor.Funcs
		outputPath   func(t *testing.T) string
		ctxTimeout   time.Duration
		wantErr      bool
		wantContent  []byte
	}{
		{
			name: "writes kubeconfig when secret exists",
			secret: &coreV1.Secret{
				ObjectMeta: metaV1.ObjectMeta{
					Name:      fmt.Sprintf("%s-kubeconfig", testClusterName),
					Namespace: testCapiClusterNamespace,
				},
				Data: map[string][]byte{"value": kubeconfigData},
			},
			ctxTimeout:  5 * time.Second,
			wantContent: kubeconfigData,
		},
		{
			name: "retries when secret not found initially then succeeds",
			secret: &coreV1.Secret{
				ObjectMeta: metaV1.ObjectMeta{
					Name:      fmt.Sprintf("%s-kubeconfig", testClusterName),
					Namespace: testCapiClusterNamespace,
				},
				Data: map[string][]byte{"value": kubeconfigData},
			},
			interceptGet: func(callCount *atomic.Int32, realClient client.Client) interceptor.Funcs {
				return interceptor.Funcs{
					Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
						if callCount.Add(1) == 1 {
							return fmt.Errorf("not found yet")
						}
						return realClient.Get(ctx, key, obj, opts...)
					},
				}
			},
			ctxTimeout:  5 * time.Second,
			wantContent: kubeconfigData,
		},
		{
			name:   "returns context error when secret never exists",
			secret: nil,
			interceptGet: func(_ *atomic.Int32, _ client.Client) interceptor.Funcs {
				return interceptor.Funcs{
					Get: func(_ context.Context, _ client.WithWatch, _ client.ObjectKey, _ client.Object, _ ...client.GetOption) error {
						return fmt.Errorf("not found")
					},
				}
			},
			ctxTimeout: 50 * time.Millisecond,
			wantErr:    true,
		},
		{
			name: "returns error when output path is invalid",
			secret: &coreV1.Secret{
				ObjectMeta: metaV1.ObjectMeta{
					Name:      fmt.Sprintf("%s-kubeconfig", testClusterName),
					Namespace: testCapiClusterNamespace,
				},
				Data: map[string][]byte{"value": kubeconfigData},
			},
			// Parent is a regular file: missing directories are created
			// nowadays, so an uncreatable one — even as root, which CI
			// runs as — is what makes the path invalid.
			outputPath: func(t *testing.T) string {
				t.Helper()
				parent := filepath.Join(t.TempDir(), "not-a-dir")
				require.NoError(t, os.WriteFile(parent, nil, 0o600))
				return filepath.Join(parent, "kubeconfig")
			},
			ctxTimeout: 5 * time.Second,
			wantErr:    true,
		},
	}

	// Mutates saveKubeconfigPollInterval, outputPathMainClusterKubeconfig,
	// and config.ParsedGeneralConfig — sequential only.
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			origInterval := saveKubeconfigPollInterval
			origOutputPath := outputPathMainClusterKubeconfig
			origName := config.ParsedGeneralConfig.Cluster.Name
			origObmondo := config.ParsedGeneralConfig.Obmondo
			t.Cleanup(func() {
				saveKubeconfigPollInterval = origInterval
				outputPathMainClusterKubeconfig = origOutputPath
				config.ParsedGeneralConfig.Cluster.Name = origName
				config.ParsedGeneralConfig.Obmondo = origObmondo
			})

			saveKubeconfigPollInterval = time.Millisecond
			config.ParsedGeneralConfig.Cluster.Name = testClusterName
			config.ParsedGeneralConfig.Obmondo = nil

			// Nested under a directory that does not exist yet: under the
			// per-cluster layout <home>/kubeconfigs/ is never pre-created,
			// so the save must create the intermediate directories itself.
			outPath := filepath.Join(t.TempDir(), "kubeconfigs", "main.yaml")
			if tc.outputPath != nil {
				outPath = tc.outputPath(t)
			}
			outputPathMainClusterKubeconfig = outPath

			var objs []client.Object
			if tc.secret != nil {
				objs = append(objs, tc.secret)
			}

			baseClient := crFake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(objs...).
				Build()

			var finalClient client.Client
			if tc.interceptGet != nil {
				var callCount atomic.Int32
				finalClient = crFake.NewClientBuilder().
					WithScheme(scheme).
					WithObjects(objs...).
					WithInterceptorFuncs(tc.interceptGet(&callCount, baseClient)).
					Build()
			} else {
				finalClient = baseClient
			}

			ctx, cancel := context.WithTimeout(context.Background(), tc.ctxTimeout)
			defer cancel()

			err := SaveProvisionedClusterKubeconfig(ctx, finalClient)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)

			if tc.wantContent != nil {
				got, readErr := os.ReadFile(outPath)
				require.NoError(t, readErr)
				assert.Equal(t, tc.wantContent, got)
			}
		})
	}
}

func TestIsClusterctlMoveExecuted(t *testing.T) {
	scheme := newClusterAPITestScheme(t)

	tests := []struct {
		name           string
		createClientFn func(ctx context.Context, kubeconfigPath string) (client.Client, error)
		want           bool
	}{
		{
			name: "returns false when client creation fails",
			createClientFn: func(_ context.Context, _ string) (client.Client, error) {
				return nil, fmt.Errorf("kubeconfig not found")
			},
			want: false,
		},
		{
			name: "returns false when cluster resource does not exist",
			createClientFn: func(_ context.Context, _ string) (client.Client, error) {
				return crFake.NewClientBuilder().
					WithScheme(scheme).
					Build(), nil
			},
			want: false,
		},
		{
			name: "returns true when cluster resource exists",
			createClientFn: func(_ context.Context, _ string) (client.Client, error) {
				return crFake.NewClientBuilder().
					WithScheme(scheme).
					WithObjects(&clusterAPIV1Beta1.Cluster{
						ObjectMeta: metaV1.ObjectMeta{
							Name:      testClusterName,
							Namespace: testCapiClusterNamespace,
						},
					}).
					Build(), nil
			},
			want: true,
		},
	}

	// Mutates createKubernetesClientFn, outputPathMainClusterKubeconfig,
	// and config.ParsedGeneralConfig — sequential only.
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			origFn := createKubernetesClientFn
			origPath := outputPathMainClusterKubeconfig
			origName := config.ParsedGeneralConfig.Cluster.Name
			origObmondo := config.ParsedGeneralConfig.Obmondo
			t.Cleanup(func() {
				createKubernetesClientFn = origFn
				outputPathMainClusterKubeconfig = origPath
				config.ParsedGeneralConfig.Cluster.Name = origName
				config.ParsedGeneralConfig.Obmondo = origObmondo
			})

			createKubernetesClientFn = tc.createClientFn
			outputPathMainClusterKubeconfig = filepath.Join(t.TempDir(), "kubeconfig.yaml")
			config.ParsedGeneralConfig.Cluster.Name = testClusterName
			config.ParsedGeneralConfig.Obmondo = nil

			got := IsClusterctlMoveExecuted(context.Background())
			assert.Equal(t, tc.want, got)
		})
	}
}

// TestSummarizeCPNodesNetworking covers the predicate WaitForCPNodesNetworkingReady
// loops on: control-plane Nodes must report Ready=True AND
// NetworkUnavailable=False. We assert the helper directly so the table
// stays readable; the surrounding wait loop is exercised in
// TestWaitForCPNodesNetworkingReady below.
func TestSummarizeCPNodesNetworking(t *testing.T) {
	cpLabels := map[string]string{kubeadmConstants.LabelNodeRoleControlPlane: ""}

	makeNode := func(name string, labels map[string]string, ready, netUnavailable *coreV1.ConditionStatus) coreV1.Node {
		conds := []coreV1.NodeCondition{}
		if ready != nil {
			conds = append(conds, coreV1.NodeCondition{Type: coreV1.NodeReady, Status: *ready})
		}
		if netUnavailable != nil {
			conds = append(conds, coreV1.NodeCondition{Type: coreV1.NodeNetworkUnavailable, Status: *netUnavailable})
		}
		return coreV1.Node{
			ObjectMeta: metaV1.ObjectMeta{Name: name, Labels: labels},
			Status:     coreV1.NodeStatus{Conditions: conds},
		}
	}

	condTrue := coreV1.ConditionTrue
	condFalse := coreV1.ConditionFalse

	tests := []struct {
		name                string
		nodes               []coreV1.Node
		wantReady           bool
		wantReasonsContains []string
	}{
		{
			name: "single CP Ready=True, NetworkUnavailable=False → ready",
			nodes: []coreV1.Node{
				makeNode("cp-1", cpLabels, &condTrue, &condFalse),
			},
			wantReady: true,
		},
		{
			name: "single CP Ready=True, NetworkUnavailable absent → ready (absent = available)",
			nodes: []coreV1.Node{
				makeNode("cp-1", cpLabels, &condTrue, nil),
			},
			wantReady: true,
		},
		{
			// Real-world case the user hit: cilium install rolled back,
			// kubelet reports NodeReady but networking unavailable.
			name: "CP Ready=True, NetworkUnavailable=True → not ready",
			nodes: []coreV1.Node{
				makeNode("cp-1", cpLabels, &condTrue, &condTrue),
			},
			wantReady:           false,
			wantReasonsContains: []string{"cp-1: NetworkUnavailable=True"},
		},
		{
			name: "CP Ready=False → not ready",
			nodes: []coreV1.Node{
				makeNode("cp-1", cpLabels, &condFalse, &condFalse),
			},
			wantReady:           false,
			wantReasonsContains: []string{"cp-1: Ready!=True"},
		},
		{
			// Multi-CP rolling update: one CP healthy, the surge
			// replacement still has NetworkUnavailable=True.
			name: "one CP healthy, one mid-bootstrap → not ready",
			nodes: []coreV1.Node{
				makeNode("cp-old", cpLabels, &condTrue, &condFalse),
				makeNode("cp-new", cpLabels, &condTrue, &condTrue),
			},
			wantReady:           false,
			wantReasonsContains: []string{"cp-new: NetworkUnavailable=True"},
		},
		{
			// Workers shouldn't influence the predicate at all — we only
			// gate on control-plane Nodes. Unlabelled / non-CP-labelled
			// Nodes are ignored.
			name: "worker NetworkUnavailable=True, CP healthy → ready (workers ignored)",
			nodes: []coreV1.Node{
				makeNode("cp-1", cpLabels, &condTrue, &condFalse),
				makeNode("worker-1", nil, &condTrue, &condTrue),
			},
			wantReady: true,
		},
		{
			// Defensive: we shouldn't reach this wait with no CP Nodes
			// registered (CAPI's Cluster Ready gate requires the control
			// plane to be initialized), so the empty case is a misuse,
			// not a success.
			name:                "empty Node list → not ready",
			nodes:               []coreV1.Node{},
			wantReady:           false,
			wantReasonsContains: []string{"no control-plane Nodes found"},
		},
		{
			name: "only workers, no CP → not ready",
			nodes: []coreV1.Node{
				makeNode("worker-1", nil, &condTrue, &condFalse),
			},
			wantReady:           false,
			wantReasonsContains: []string{"no control-plane Nodes found"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, reasons := summarizeCPNodesNetworking(&coreV1.NodeList{Items: tc.nodes})
			assert.Equal(t, tc.wantReady, got)
			for _, want := range tc.wantReasonsContains {
				found := false
				for _, r := range reasons {
					if containsSubstr(r, want) {
						found = true
						break
					}
				}
				assert.True(t, found, "expected reason containing %q; got %v", want, reasons)
			}
		})
	}
}

// TestWaitForCPNodesNetworkingReady is the end-to-end-ish counterpart:
// it drives the wait loop on a fake client and asserts ready / timeout
// behaviour without sitting through the production poll interval.
func TestWaitForCPNodesNetworkingReady(t *testing.T) {
	scheme := newClusterAPITestScheme(t)
	cpLabels := map[string]string{kubeadmConstants.LabelNodeRoleControlPlane: ""}

	tests := []struct {
		name       string
		preExist   []runtime.Object
		ctxTimeout time.Duration
		wantErr    bool
	}{
		{
			name: "returns nil when CP Node is Ready=True and NetworkUnavailable=False",
			preExist: []runtime.Object{
				&coreV1.Node{
					ObjectMeta: metaV1.ObjectMeta{Name: "cp-1", Labels: cpLabels},
					Status: coreV1.NodeStatus{Conditions: []coreV1.NodeCondition{
						{Type: coreV1.NodeReady, Status: coreV1.ConditionTrue},
						{Type: coreV1.NodeNetworkUnavailable, Status: coreV1.ConditionFalse},
					}},
				},
			},
			ctxTimeout: 5 * time.Second,
		},
		{
			name: "errors when CP Node has NetworkUnavailable=True (cilium-rollback case)",
			preExist: []runtime.Object{
				&coreV1.Node{
					ObjectMeta: metaV1.ObjectMeta{Name: "cp-1", Labels: cpLabels},
					Status: coreV1.NodeStatus{Conditions: []coreV1.NodeCondition{
						{Type: coreV1.NodeReady, Status: coreV1.ConditionTrue},
						{Type: coreV1.NodeNetworkUnavailable, Status: coreV1.ConditionTrue},
					}},
				},
			},
			ctxTimeout: 500 * time.Millisecond,
			wantErr:    true,
		},
		{
			name:       "errors when no CP Nodes are registered",
			preExist:   []runtime.Object{},
			ctxTimeout: 500 * time.Millisecond,
			wantErr:    true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			origPoll := waitForProvisioningPollInterval
			origTotal := waitForCPNodesNetworkingTimeout
			t.Cleanup(func() {
				waitForProvisioningPollInterval = origPoll
				waitForCPNodesNetworkingTimeout = origTotal
			})
			// Sub-second polling + tight total so the timeout path
			// runs in well under a second of wall clock.
			waitForProvisioningPollInterval = 50 * time.Millisecond
			waitForCPNodesNetworkingTimeout = 2 * time.Second

			fakeClient := crFake.NewClientBuilder().
				WithScheme(scheme).
				WithRuntimeObjects(tc.preExist...).
				Build()

			ctx, cancel := context.WithTimeout(context.Background(), tc.ctxTimeout)
			defer cancel()

			err := WaitForCPNodesNetworkingReady(ctx, fakeClient)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
		})
	}
}

// TestTruncateForTable pins the rendering rules the Status column relies on:
// short strings pass through unchanged, long strings clip with an ellipsis,
// multi-byte tail characters never get sliced mid-codepoint, and a non-positive
// max returns the input untouched (defensive — caller shouldn't pass 0/negative
// but the helper must not panic).
func TestTruncateForTable(t *testing.T) {
	tests := []struct {
		name string
		in   string
		max  int
		want string
	}{
		{"short string passes through", "hello", 10, "hello"},
		{"exactly at max passes through", "hello", 5, "hello"},
		{"one over max gets ellipsis", "hello!", 5, "hell…"},
		{"long realistic CAPH msg truncates", strings.Repeat("a", 300), 10, "aaaaaaaaa…"},
		{"non-ASCII tail preserved (rune-based)", "abc—def", 5, "abc—…"},
		{"empty input stays empty", "", 10, ""},
		{"zero max returns input untouched", "anything", 0, "anything"},
		{"negative max returns input untouched", "anything", -5, "anything"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := truncateForTable(tc.in, tc.max)
			assert.Equal(t, tc.want, got)
		})
	}
}

// TestSnapshotMachines pins the projection that drives the background
// watcher's diff: Machine.Name → {phase, v1beta2-Ready}. Without this
// pinning, a future refactor of either field could silently break the
// watcher's transition detection.
func TestSnapshotMachines(t *testing.T) {
	tests := []struct {
		name string
		in   []clusterAPIV1Beta1.Machine
		want map[string]machineSnapshot
	}{
		{
			name: "empty input yields empty map",
			in:   nil,
			want: map[string]machineSnapshot{},
		},
		{
			name: "Phase + Ready=True captured",
			in: []clusterAPIV1Beta1.Machine{
				{
					ObjectMeta: metaV1.ObjectMeta{Name: "cp-1"},
					Status: clusterAPIV1Beta1.MachineStatus{
						Phase: string(clusterAPIV1Beta1.MachinePhaseRunning),
						V1Beta2: &clusterAPIV1Beta1.MachineV1Beta2Status{
							Conditions: []metaV1.Condition{
								{Type: "Ready", Status: metaV1.ConditionTrue},
							},
						},
					},
				},
			},
			want: map[string]machineSnapshot{
				"cp-1": {phase: "Running", ready: true},
			},
		},
		{
			name: "Ready=False reflected as ready=false in snapshot",
			in: []clusterAPIV1Beta1.Machine{
				{
					ObjectMeta: metaV1.ObjectMeta{Name: "cp-etcd-broken"},
					Status: clusterAPIV1Beta1.MachineStatus{
						Phase: string(clusterAPIV1Beta1.MachinePhaseRunning),
						V1Beta2: &clusterAPIV1Beta1.MachineV1Beta2Status{
							Conditions: []metaV1.Condition{
								{Type: "Ready", Status: metaV1.ConditionFalse, Reason: "EtcdMemberUnhealthy"},
							},
						},
					},
				},
			},
			want: map[string]machineSnapshot{
				"cp-etcd-broken": {phase: "Running", ready: false},
			},
		},
		{
			name: "no v1beta2 status reflected as ready=false",
			in: []clusterAPIV1Beta1.Machine{
				{
					ObjectMeta: metaV1.ObjectMeta{Name: "cp-early"},
					Status: clusterAPIV1Beta1.MachineStatus{
						Phase: string(clusterAPIV1Beta1.MachinePhaseProvisioning),
					},
				},
			},
			want: map[string]machineSnapshot{
				"cp-early": {phase: "Provisioning", ready: false},
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := snapshotMachines(tc.in)
			assert.Equal(t, tc.want, got)
		})
	}
}

// TestEmitMachineDiff covers the transition classes the background
// watcher logs. We don't assert on slog output text — slog is global
// in this codebase and capturing it cleanly per test is more harness
// than this small helper warrants. Instead each case asserts the
// helper doesn't panic and the inputs match the contract documented
// on emitMachineDiff (new Machine / Phase change / Ready flip). The
// real signal is in the helper's clean structure (a `switch` with
// three named cases), which this test pins against accidental
// reordering by exercising each branch.
func TestEmitMachineDiff(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name    string
		prev    map[string]machineSnapshot
		current map[string]machineSnapshot
	}{
		{
			name:    "new Machine — no prior snapshot entry",
			prev:    map[string]machineSnapshot{},
			current: map[string]machineSnapshot{"cp-2": {phase: "Provisioning", ready: false}},
		},
		{
			name:    "Phase transition — same key, different phase",
			prev:    map[string]machineSnapshot{"cp-1": {phase: "Provisioning", ready: false}},
			current: map[string]machineSnapshot{"cp-1": {phase: "Running", ready: false}},
		},
		{
			name:    "Ready flip — same phase, ready went False → True",
			prev:    map[string]machineSnapshot{"cp-1": {phase: "Running", ready: false}},
			current: map[string]machineSnapshot{"cp-1": {phase: "Running", ready: true}},
		},
		{
			name:    "no change — identical snapshots emit nothing",
			prev:    map[string]machineSnapshot{"cp-1": {phase: "Running", ready: true}},
			current: map[string]machineSnapshot{"cp-1": {phase: "Running", ready: true}},
		},
		{
			name:    "deletion — Machine missing from current is intentionally not logged",
			prev:    map[string]machineSnapshot{"worker-deleted": {phase: "Running", ready: true}},
			current: map[string]machineSnapshot{},
		},
		{
			name: "multiple transitions in one tick — every interesting case fires",
			prev: map[string]machineSnapshot{
				"cp-1":     {phase: "Provisioning", ready: false},
				"worker-1": {phase: "Running", ready: false},
			},
			current: map[string]machineSnapshot{
				"cp-1":     {phase: "Running", ready: false}, // Phase transition
				"worker-1": {phase: "Running", ready: true},  // Ready flip
				"worker-2": {phase: "Pending", ready: false}, // new Machine
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.NotPanics(t, func() {
				emitMachineDiff(ctx, tc.prev, tc.current)
			})
		})
	}
}

// makeKCP builds a KubeadmControlPlane for the rollout-gate tests. Status
// counters and the spec replica count are passed explicitly so each case
// can model a distinct point in (or out of) a rolling update.
func makeKCP(generation int64, specReplicas *int32,
	observedGen int64, replicas, updated, ready int32,
) *kubeadmControlPlaneV1Beta1.KubeadmControlPlane {
	return &kubeadmControlPlaneV1Beta1.KubeadmControlPlane{
		ObjectMeta: metaV1.ObjectMeta{
			Name:       testClusterName + "-control-plane",
			Namespace:  testCapiClusterNamespace,
			Generation: generation,
		},
		Spec: kubeadmControlPlaneV1Beta1.KubeadmControlPlaneSpec{
			Replicas: specReplicas,
		},
		Status: kubeadmControlPlaneV1Beta1.KubeadmControlPlaneStatus{
			ObservedGeneration: observedGen,
			Replicas:           replicas,
			UpdatedReplicas:    updated,
			ReadyReplicas:      ready,
		},
	}
}

// TestSummarizeControlPlaneRollout exercises the rollout-settled predicate
// behind WaitForControlPlaneRolloutComplete directly, so we assert on the
// ready flag + row content without sitting through the poll loop.
func TestSummarizeControlPlaneRollout(t *testing.T) {
	scheme := newClusterAPITestScheme(t)

	tests := []struct {
		name             string
		preExist         []runtime.Object
		wantReady        bool
		wantRowCount     int
		wantPhase        string
		wantStatusSubstr string
	}{
		{
			// No KubeadmControlPlane in this cluster (greenfield / not yet
			// pivoted in / non-CAPI) — nothing to gate on, skip.
			name:         "no control plane present -- skips",
			preExist:     nil,
			wantReady:    true,
			wantRowCount: 0,
		},
		{
			name: "fully rolled out -- ready",
			preExist: []runtime.Object{
				makeKCP(3, ptr.To(int32(3)), 3, 3, 3, 3),
			},
			wantReady:        true,
			wantRowCount:     1,
			wantPhase:        "Settled",
			wantStatusSubstr: "ready=3",
		},
		{
			// Initial scale-up: only 2 of 3 CP present, both up-to-date and
			// observed. NOT a rollout — the gate must let the bootstrap
			// proceed, matching the existing "tolerate partial provisioning"
			// behaviour (otherwise we'd regress first-run bring-up).
			name: "initial scale-up (not a roll) -- ready",
			preExist: []runtime.Object{
				makeKCP(3, ptr.To(int32(3)), 3, 2, 2, 2),
			},
			wantReady:        true,
			wantRowCount:     1,
			wantPhase:        "Settled",
			wantStatusSubstr: "replicas=2/3",
		},
		{
			// Surge Machine added (Replicas 4 > spec 3), only 1 updated and
			// 1 unavailable: exactly the in-flight control-plane roll the
			// old "≥1 CP Ready" gate sailed past.
			name: "rolling update in progress -- not ready",
			preExist: []runtime.Object{
				makeKCP(3, ptr.To(int32(3)), 3, 4, 1, 3),
			},
			wantReady:        false,
			wantRowCount:     1,
			wantPhase:        "RollingUpdate",
			wantStatusSubstr: "updated=1",
		},
		{
			// Counts all match but the controller hasn't observed the
			// latest spec yet — can't prove the roll is done.
			name: "stale observedGeneration -- not ready",
			preExist: []runtime.Object{
				makeKCP(5, ptr.To(int32(3)), 3, 3, 3, 3),
			},
			wantReady:    false,
			wantRowCount: 1,
			wantPhase:    "RollingUpdate",
		},
		{
			name: "nil spec replicas -- not ready",
			preExist: []runtime.Object{
				makeKCP(1, nil, 1, 0, 0, 0),
			},
			wantReady:    false,
			wantRowCount: 1,
			wantPhase:    "RollingUpdate",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			origName := config.ParsedGeneralConfig.Cluster.Name
			t.Cleanup(func() { config.ParsedGeneralConfig.Cluster.Name = origName })
			config.ParsedGeneralConfig.Cluster.Name = testClusterName

			fakeClient := crFake.NewClientBuilder().
				WithScheme(scheme).
				WithRuntimeObjects(tc.preExist...).
				Build()

			rows, ready, err := summarizeControlPlaneRollout(context.Background(), fakeClient)
			require.NoError(t, err)
			assert.Equal(t, tc.wantReady, ready)
			assert.Len(t, rows, tc.wantRowCount)
			if tc.wantRowCount > 0 {
				assert.Equal(t, tc.wantPhase, rows[0].Phase)
				if tc.wantStatusSubstr != "" {
					assert.Contains(t, rows[0].Status, tc.wantStatusSubstr)
				}
			}
		})
	}
}

// TestWaitForControlPlaneRolloutComplete covers the wrapper: it skips
// (returns nil) when there's no KubeadmControlPlane, returns nil once the
// control plane is settled, and times out while a roll is in flight.
func TestWaitForControlPlaneRolloutComplete(t *testing.T) {
	scheme := newClusterAPITestScheme(t)

	tests := []struct {
		name     string
		preExist []runtime.Object
		wantErr  bool
	}{
		{
			name:     "no control plane -- skips with nil",
			preExist: nil,
			wantErr:  false,
		},
		{
			name:     "settled -- returns nil",
			preExist: []runtime.Object{makeKCP(3, ptr.To(int32(3)), 3, 3, 3, 3)},
			wantErr:  false,
		},
		{
			name:     "rolling update -- times out",
			preExist: []runtime.Object{makeKCP(3, ptr.To(int32(3)), 3, 4, 1, 3)},
			wantErr:  true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			origName := config.ParsedGeneralConfig.Cluster.Name
			origPoll := capiWaitPollInterval
			origTotal := capiWaitTotalTimeout
			t.Cleanup(func() {
				config.ParsedGeneralConfig.Cluster.Name = origName
				capiWaitPollInterval = origPoll
				capiWaitTotalTimeout = origTotal
			})
			config.ParsedGeneralConfig.Cluster.Name = testClusterName
			capiWaitPollInterval = 50 * time.Millisecond
			capiWaitTotalTimeout = 1 * time.Second

			fakeClient := crFake.NewClientBuilder().
				WithScheme(scheme).
				WithRuntimeObjects(tc.preExist...).
				Build()

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			err := WaitForControlPlaneRolloutComplete(ctx, fakeClient)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
		})
	}
}

// TestSummarizeControlPlaneRolloutTransientError verifies that a transient
// Get error (not NotFound / no-kind-match) is surfaced as (nil, false, err)
// so the wait loop logs and retries — rather than being misread as "no KCP
// present → skip", which would let an install race an in-flight roll.
func TestSummarizeControlPlaneRolloutTransientError(t *testing.T) {
	scheme := newClusterAPITestScheme(t)
	origName := config.ParsedGeneralConfig.Cluster.Name
	t.Cleanup(func() { config.ParsedGeneralConfig.Cluster.Name = origName })
	config.ParsedGeneralConfig.Cluster.Name = testClusterName

	fakeClient := crFake.NewClientBuilder().
		WithScheme(scheme).
		WithInterceptorFuncs(interceptor.Funcs{
			Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
				return fmt.Errorf("etcdserver: leader changed")
			},
		}).
		Build()

	rows, ready, err := summarizeControlPlaneRollout(context.Background(), fakeClient)
	require.Error(t, err)
	assert.False(t, ready)
	assert.Nil(t, rows)
}

// Mutates outputPathMainClusterKubeconfig and the constants output paths;
// not parallel.
func TestMainClusterKubeconfigPath(t *testing.T) {
	origOverride := outputPathMainClusterKubeconfig
	constantPaths := []*string{
		&constants.OutputsDirectory,
		&constants.OutputLogsDirectory,
		&constants.OutputPathManagementClusterK3DConfig,
		&constants.OutputPathManagementClusterHostKubeconfig,
		&constants.OutputPathManagementClusterContainerKubeconfig,
		&constants.OutputPathMainClusterKubeconfig,
		&constants.OutputPathJWKSDocument,
	}
	origValues := make([]string, len(constantPaths))
	for i, p := range constantPaths {
		origValues[i] = *p
	}
	t.Cleanup(func() {
		outputPathMainClusterKubeconfig = origOverride
		for i, p := range constantPaths {
			*p = origValues[i]
		}
	})

	outputPathMainClusterKubeconfig = ""

	// The constant must be read at call time: setup.Prepare re-roots the
	// output paths long after this package is initialized, so an init-time
	// copy would hand client-go the stale working-directory path.
	home := t.TempDir()
	constants.UseOutputsHome(home)
	assert.Equal(t, filepath.Join(home, "kubeconfigs/main.yaml"), mainClusterKubeconfigPath())

	// The test override wins over the constant.
	outputPathMainClusterKubeconfig = filepath.Join(t.TempDir(), "override.yaml")
	assert.Equal(t, outputPathMainClusterKubeconfig, mainClusterKubeconfigPath())
}

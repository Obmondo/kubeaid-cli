// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package parser

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Obmondo/kubeaid-cli/pkg/config"
)

func TestValidateKubePrometheusVersion_Errors(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name       string
		kpVersion  string
		k8sVersion string
		wantErrSub string
	}{
		{
			name:       "incompatible KubePrometheus version",
			kpVersion:  "v0.16.0",
			k8sVersion: "v1.35.2",
			wantErrSub: "aren't officially compatible",
		},
		{
			name:       "v1.37 needs KubePrometheus v0.19",
			kpVersion:  "v0.18.0",
			k8sVersion: "v1.37.0",
			wantErrSub: "aren't officially compatible",
		},
		{
			name:       "missing v prefix",
			kpVersion:  "0.16.0",
			k8sVersion: "v1.34.0",
			wantErrSub: "KubePrometheus version must start with 'v'",
		},
		{
			name:       "malformed semver",
			kpVersion:  "vinvalid",
			k8sVersion: "v1.34.0",
			wantErrSub: "failed parsing KubePrometheus semantic version",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateKubePrometheusVersion(ctx, tc.kpVersion, tc.k8sVersion)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErrSub)
		})
	}
}

func TestHydrateKubePrometheusVersion_Errors(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name       string
		k8sVersion string
		wantErrSub string
	}{
		{
			name:       "K8s version outside compatibility matrix",
			k8sVersion: "v1.38.0",
			wantErrSub: "unsupported Kubernetes version",
		},
		{
			name:       "malformed K8s version",
			k8sVersion: "not-a-version",
			wantErrSub: "failed parsing Kubernetes semantic version",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			origGeneral := config.ParsedGeneralConfig
			t.Cleanup(func() { config.ParsedGeneralConfig = origGeneral })

			config.ParsedGeneralConfig = &config.GeneralConfig{
				Cluster:        config.ClusterConfig{K8sVersion: tc.k8sVersion},
				KubePrometheus: &config.KubePrometheusConfig{},
			}

			err := hydrateKubePrometheusVersion(ctx)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErrSub)
		})
	}
}

func TestValidateKubePrometheusVersion_ReturnsCanceledWhenContextDone(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := validateKubePrometheusVersion(ctx, "v0.16.0", "v1.34.0")
	require.ErrorIs(t, err, context.Canceled)
}

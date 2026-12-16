// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Obmondo/kubeaid-cli/pkg/config"
)

// TestAWSDisasterRecoveryValues checks that an AWS cluster with disaster recovery
// renders its backup values under the keys, and in the shapes, KubeAid's Velero and
// sealed-secrets charts read.
func TestAWSDisasterRecoveryValues(t *testing.T) {
	tv := &TemplateValues{
		ClusterConfig: config.ClusterConfig{Name: "demo-cluster"},
		AWSConfig:     &config.AWSConfig{Region: "eu-west-1"},
		AWSAccountID:  "123456789012",
		DisasterRecoveryConfig: &config.DisasterRecoveryConfig{
			VeleroBackupsBucketName:        "demo-velero",
			SealedSecretsBackupsBucketName: "demo-sealed-secrets",
		},
	}

	t.Run("velero bucket comes from cloud.disasterRecovery", func(t *testing.T) {
		values := renderTemplateToMap(t,
			"templates/argocd-apps/values-velero.yaml.tmpl", tv)

		configuration := subMap(t, subMap(t, values, "velero"), "configuration")
		locations, ok := configuration["backupStorageLocation"].([]any)
		require.True(t, ok, "backupStorageLocation must be a list")
		require.Len(t, locations, 1)

		location, ok := locations[0].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "aws", location["provider"])
		assert.Equal(t, "demo-velero", location["bucket"])
	})

	t.Run("velero extraEnvVars is a list of name and value entries", func(t *testing.T) {
		values := renderTemplateToMap(t,
			"templates/argocd-apps/values-velero.yaml.tmpl", tv)

		// The chart's values.schema.json types configuration.extraEnvVars as an array.
		configuration := subMap(t, subMap(t, values, "velero"), "configuration")
		assert.Equal(t,
			[]any{
				map[string]any{"name": "AWS_CLUSTER_NAME", "value": "demo-cluster"},
			},
			configuration["extraEnvVars"])
	})

	t.Run("velero credentials.useSecret is false", func(t *testing.T) {
		values := renderTemplateToMap(t,
			"templates/argocd-apps/values-velero.yaml.tmpl", tv)

		// The pod gets its AWS credentials from kube2iam, not from a key file in a Secret.
		credentials := subMap(t, subMap(t, values, "velero"), "credentials")
		assert.Equal(t, false, credentials["useSecret"])
	})

	t.Run("velero has no plugin initContainers", func(t *testing.T) {
		values := renderTemplateToMap(t,
			"templates/argocd-apps/values-velero.yaml.tmpl", tv)

		// KubeAid's velero chart ships the provider plugins.
		assert.NotContains(t, subMap(t, values, "velero"), "initContainers")
	})

	t.Run("sealed-secrets bucket sits under backup.s3Bucket", func(t *testing.T) {
		values := renderTemplateToMap(t,
			"templates/argocd-apps/values-sealed-secrets.yaml.tmpl", tv)

		backup := subMap(t, values, "backup")
		assert.Equal(t, "aws", backup["provider"])
		assert.Equal(t, "demo-sealed-secrets", backup["s3Bucket"])
		assert.NotContains(t, backup, "backupBucket", "the chart never reads backupBucket")
		assert.Equal(t,
			"arn:aws:iam::123456789012:role/demo-cluster/sealed-secrets-backuper-demo-cluster",
			backup["kube2iamRole"])
	})
}

// TestAzureDisasterRecoveryValues checks the Velero values an Azure cluster with
// disaster recovery renders.
func TestAzureDisasterRecoveryValues(t *testing.T) {
	tv := &TemplateValues{
		ClusterConfig: config.ClusterConfig{Name: "demo-cluster"},
		AzureConfig: &config.AzureConfig{
			SubscriptionID: "00000000-0000-0000-0000-000000000000",
			StorageAccount: "demostorage",
		},
		VeleroUAMIClientID: "11111111-1111-1111-1111-111111111111",
		DisasterRecoveryConfig: &config.DisasterRecoveryConfig{
			VeleroBackupsBucketName: "demo-velero",
		},
	}

	t.Run("velero has no plugin initContainers", func(t *testing.T) {
		values := renderTemplateToMap(t,
			"templates/argocd-apps/values-velero.yaml.tmpl", tv)

		// KubeAid's velero chart ships the provider plugins.
		assert.NotContains(t, subMap(t, values, "velero"), "initContainers")
	})
}

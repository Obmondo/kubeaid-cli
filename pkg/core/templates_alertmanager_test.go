// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"os"
	"path"
	"path/filepath"
	"testing"

	sealedsecrets "github.com/bitnami-labs/sealed-secrets/pkg/apis/sealedsecrets/v1alpha1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/yaml"

	"github.com/Obmondo/kubeaid-cli/pkg/config"
	"github.com/Obmondo/kubeaid-cli/pkg/constants"
	"github.com/Obmondo/kubeaid-cli/pkg/globals"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/templates"
)

// alertmanagerMainPath is where the file lives in the cluster's kubeaid-config
// directory: KubeAid's secrets App syncs it from there, and existing clusters
// already have it there.
const alertmanagerMainPath = "sealed-secrets/monitoring/alertmanager-main.yaml"

// handEditedAlertmanagerMain is a plain alertmanager-main an operator has
// edited: an extra null route for dev namespaces.
const handEditedAlertmanagerMain = `apiVersion: bitnami.com/v1alpha1
kind: SealedSecret
metadata:
  name: alertmanager-main
  namespace: monitoring
spec:
  encryptedData: {}
  template:
    metadata:
      name: alertmanager-main
      namespace: monitoring
    data:
      alertmanager.yaml: |
        route:
          receiver: default
          routes:
            - receiver: 'null'
              matchers:
                - 'namespace =~ "dev-.*"'
        receivers:
          - name: 'null'
          - name: default
`

// sealedAlertmanagerMain is an alertmanager-main an older kubeaid-cli sealed,
// cache header included. The hash and the ciphertext are dummies.
const sealedAlertmanagerMain = `# kubeaid-sha256: 0000000000000000000000000000000000000000000000000000000000000000
---
apiVersion: bitnami.com/v1alpha1
kind: SealedSecret
metadata:
  name: alertmanager-main
  namespace: monitoring
spec:
  encryptedData:
    alertmanager.yaml: AgBdummyciphertext==
  template:
    metadata:
      labels:
        kubeaid.io/managed-by: kubeaid
      name: alertmanager-main
      namespace: monitoring
    type: Opaque
`

// obmondoIntegration returns an obmondo block that turns the Obmondo
// integration on.
func obmondoIntegration() *config.ObmondoConfig {
	return &config.ObmondoConfig{
		Monitoring: true,
		CertPath:   "/etc/demo/client.crt",
		KeyPath:    "/etc/demo/client.key",
	}
}

func renderAlertmanagerMain(t *testing.T) []byte {
	t.Helper()

	return templates.ParseAndExecuteTemplate(
		context.Background(), &KubeaidConfigFileTemplates,
		path.Join("templates/", constants.AlertmanagerMainTemplateName), &TemplateValues{},
	)
}

// TestAlertmanagerMainTemplate checks the rendered alertmanager-main: a
// SealedSecret with nothing encrypted, so routes can be edited in git without
// resealing. Unsealed the way the sealed-secrets controller does it, it must
// give the Secret Alertmanager reads, with the config untouched by the
// controller's templating and still pushing to Obmondo with the sealed client
// cert.
func TestAlertmanagerMainTemplate(t *testing.T) {
	rendered := renderAlertmanagerMain(t)
	assertNoBlankEdgeLines(t, string(rendered))

	var sealedSecret sealedsecrets.SealedSecret
	require.NoError(t, yaml.Unmarshal(rendered, &sealedSecret),
		"rendered output must be valid YAML:\n%s", rendered)

	assert.Equal(t, "bitnami.com/v1alpha1", sealedSecret.APIVersion)
	assert.Equal(t, "SealedSecret", sealedSecret.Kind)
	assert.Empty(t, sealedSecret.Spec.EncryptedData, "the config holds no secret, so nothing is sealed")

	secret, err := sealedSecret.Unseal(scheme.Codecs, nil)
	require.NoError(t, err)

	assert.Equal(t, "alertmanager-main", secret.Name)
	assert.Equal(t, "monitoring", secret.Namespace)
	assert.Equal(t, "kubeaid", secret.Labels["kubeaid.io/managed-by"])
	assert.Equal(t, "Opaque", string(secret.Type))

	alertmanagerYAML, ok := secret.Data["alertmanager.yaml"]
	require.True(t, ok, "the Secret must carry alertmanager.yaml")
	assert.Equal(t, sealedSecret.Spec.Template.Data["alertmanager.yaml"], string(alertmanagerYAML),
		"the controller's templating must leave the config unchanged")

	var alertmanagerConfig struct {
		Route struct {
			Receiver string `json:"receiver"`
		} `json:"route"`
		Receivers []struct {
			Name           string `json:"name"`
			WebhookConfigs []struct {
				URL        string `json:"url"`
				HTTPConfig struct {
					TLSConfig struct {
						CertFile string `json:"cert_file"`
						KeyFile  string `json:"key_file"`
					} `json:"tls_config"`
				} `json:"http_config"`
			} `json:"webhook_configs"`
		} `json:"receivers"`
	}
	require.NoError(t, yaml.Unmarshal(alertmanagerYAML, &alertmanagerConfig))
	assert.Equal(t, "obmondo", alertmanagerConfig.Route.Receiver)

	obmondoReceiverFound := false
	for _, receiver := range alertmanagerConfig.Receivers {
		if receiver.Name != "obmondo" {
			continue
		}
		obmondoReceiverFound = true

		require.Len(t, receiver.WebhookConfigs, 1)
		webhook := receiver.WebhookConfigs[0]
		assert.Equal(t, "https://alerts.obmondo.com/hooks/alertmanager", webhook.URL)
		assert.Equal(t, "/etc/alertmanager/secrets/obmondo-clientcert/tls.crt", webhook.HTTPConfig.TLSConfig.CertFile)
		assert.Equal(t, "/etc/alertmanager/secrets/obmondo-clientcert/tls.key", webhook.HTTPConfig.TLSConfig.KeyFile)
	}
	assert.True(t, obmondoReceiverFound, "the obmondo receiver must be configured")
}

// TestAlertmanagerMainNotSealed pins what kubeaid-cli seals for an Obmondo
// customer: the client cert, in both namespaces, but not alertmanager-main,
// which it writes once in plain text.
func TestAlertmanagerMainNotSealed(t *testing.T) {
	withFreshGeneralConfig(t, func() {
		origCloudProvider := globals.CloudProviderName
		globals.CloudProviderName = constants.CloudProviderLocal
		t.Cleanup(func() { globals.CloudProviderName = origCloudProvider })

		config.ParsedGeneralConfig.Obmondo = obmondoIntegration()

		secretTemplateNames := getEmbeddedSecretTemplateNames()
		assert.Subset(t, secretTemplateNames, constants.ObmondoClientCertSecretTemplateNames,
			"the Obmondo client cert stays sealed")
		assert.NotContains(t, secretTemplateNames, constants.AlertmanagerMainTemplateName,
			"alertmanager-main is written once in plain text, never sealed")
	})
}

// TestCreateAlertmanagerMainFileIfMissing pins the write-once contract: the
// file is written only for an Obmondo customer whose cluster has none yet. An
// existing file belongs to the operator and stays byte-identical, plain or
// sealed.
func TestCreateAlertmanagerMainFileIfMissing(t *testing.T) {
	rendered := string(renderAlertmanagerMain(t))

	cases := []struct {
		name     string
		obmondo  bool   // Obmondo integration on
		existing string // file content before the run; "" means no file
		want     string // file content after the run; "" means no file
	}{
		{
			name: "Obmondo integration off: nothing is written",
		},
		{
			name:    "no file yet: it is written from the template",
			obmondo: true,
			want:    rendered,
		},
		{
			name:     "hand-edited plain file: left byte-identical",
			obmondo:  true,
			existing: handEditedAlertmanagerMain,
			want:     handEditedAlertmanagerMain,
		},
		{
			name:     "file sealed by an older kubeaid-cli: left byte-identical",
			obmondo:  true,
			existing: sealedAlertmanagerMain,
			want:     sealedAlertmanagerMain,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withFreshGeneralConfig(t, func() {
				if tc.obmondo {
					config.ParsedGeneralConfig.Obmondo = obmondoIntegration()
				}

				clusterDir := t.TempDir()
				filePath := filepath.Join(clusterDir, alertmanagerMainPath)
				if tc.existing != "" {
					require.NoError(t, os.MkdirAll(filepath.Dir(filePath), 0o750))
					require.NoError(t, os.WriteFile(filePath, []byte(tc.existing), 0o600))
				}

				createAlertmanagerMainFileIfMissing(context.Background(), &TemplateValues{}, clusterDir)

				got, err := os.ReadFile(filePath)
				if tc.want == "" {
					assert.ErrorIs(t, err, os.ErrNotExist)
					return
				}
				require.NoError(t, err)
				assert.Equal(t, tc.want, string(got))
			})
		})
	}
}

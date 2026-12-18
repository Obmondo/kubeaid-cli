// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	admissionregistrationV1 "k8s.io/api/admissionregistration/v1"
	discoveryV1 "k8s.io/api/discovery/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metaV1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	crFake "sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const (
	testWebhookNamespace = "capi-system"
	testWebhookService   = "capi-webhook-service"
)

var testCABundle = []byte("-----BEGIN CERTIFICATE-----")

func newWebhookTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	require.NoError(t, admissionregistrationV1.AddToScheme(s))
	require.NoError(t, discoveryV1.AddToScheme(s))
	require.NoError(t, apiextensionsv1.AddToScheme(s))
	return s
}

func webhookClientConfig(caBundle []byte) admissionregistrationV1.WebhookClientConfig {
	return admissionregistrationV1.WebhookClientConfig{
		CABundle: caBundle,
		Service: &admissionregistrationV1.ServiceReference{
			Namespace: testWebhookNamespace,
			Name:      testWebhookService,
		},
	}
}

func validatingWebhook(group string, clientConfig admissionregistrationV1.WebhookClientConfig) *admissionregistrationV1.ValidatingWebhookConfiguration {
	return &admissionregistrationV1.ValidatingWebhookConfiguration{
		ObjectMeta: metaV1.ObjectMeta{Name: "validating-" + group},
		Webhooks: []admissionregistrationV1.ValidatingWebhook{{
			Name:         "validation." + group,
			ClientConfig: clientConfig,
			Rules: []admissionregistrationV1.RuleWithOperations{{
				Rule: admissionregistrationV1.Rule{APIGroups: []string{group}},
			}},
		}},
	}
}

func mutatingWebhook(group string, clientConfig admissionregistrationV1.WebhookClientConfig) *admissionregistrationV1.MutatingWebhookConfiguration {
	return &admissionregistrationV1.MutatingWebhookConfiguration{
		ObjectMeta: metaV1.ObjectMeta{Name: "mutating-" + group},
		Webhooks: []admissionregistrationV1.MutatingWebhook{{
			Name:         "default." + group,
			ClientConfig: clientConfig,
			Rules: []admissionregistrationV1.RuleWithOperations{{
				Rule: admissionregistrationV1.Rule{APIGroups: []string{group}},
			}},
		}},
	}
}

func conversionCRD(group string, caBundle []byte) *apiextensionsv1.CustomResourceDefinition {
	return &apiextensionsv1.CustomResourceDefinition{
		ObjectMeta: metaV1.ObjectMeta{Name: "machines." + group},
		Spec: apiextensionsv1.CustomResourceDefinitionSpec{
			Group: group,
			Conversion: &apiextensionsv1.CustomResourceConversion{
				Strategy: apiextensionsv1.WebhookConverter,
				Webhook: &apiextensionsv1.WebhookConversion{
					ClientConfig: &apiextensionsv1.WebhookClientConfig{
						CABundle: caBundle,
						Service: &apiextensionsv1.ServiceReference{
							Namespace: testWebhookNamespace,
							Name:      testWebhookService,
						},
					},
				},
			},
		},
	}
}

func webhookEndpoints(ready *bool) *discoveryV1.EndpointSlice {
	return &discoveryV1.EndpointSlice{
		ObjectMeta: metaV1.ObjectMeta{
			Name:      testWebhookService + "-x7k2p",
			Namespace: testWebhookNamespace,
			Labels:    map[string]string{discoveryV1.LabelServiceName: testWebhookService},
		},
		AddressType: discoveryV1.AddressTypeIPv4,
		Endpoints: []discoveryV1.Endpoint{{
			Addresses:  []string{"10.42.0.12"},
			Conditions: discoveryV1.EndpointConditions{Ready: ready},
		}},
	}
}

func TestClusterAPIWebhookNotReady(t *testing.T) {
	t.Parallel()

	scheme := newWebhookTestScheme(t)
	readyEndpoints := webhookEndpoints(ptr.To(true))

	tests := []struct {
		name       string
		objects    []client.Object
		wantReason string
	}{
		{
			name: "no webhooks",
		},
		{
			name:    "answering",
			objects: []client.Object{validatingWebhook("cluster.x-k8s.io", webhookClientConfig(testCABundle)), readyEndpoints},
		},
		{
			name: "a provider's group",
			objects: []client.Object{
				mutatingWebhook("infrastructure.cluster.x-k8s.io", webhookClientConfig(nil)),
			},
			wantReason: "webhook default.infrastructure.cluster.x-k8s.io has no CA bundle yet",
		},
		{
			name:       "no CA bundle yet",
			objects:    []client.Object{validatingWebhook("cluster.x-k8s.io", webhookClientConfig(nil)), readyEndpoints},
			wantReason: "webhook validation.cluster.x-k8s.io has no CA bundle yet",
		},
		{
			name:       "no endpoints",
			objects:    []client.Object{validatingWebhook("cluster.x-k8s.io", webhookClientConfig(testCABundle))},
			wantReason: "webhook validation.cluster.x-k8s.io: Service capi-system/capi-webhook-service has no ready endpoint",
		},
		{
			name: "endpoint not ready",
			objects: []client.Object{
				validatingWebhook("cluster.x-k8s.io", webhookClientConfig(testCABundle)), webhookEndpoints(ptr.To(false)),
			},
			wantReason: "webhook validation.cluster.x-k8s.io: Service capi-system/capi-webhook-service has no ready endpoint",
		},
		{
			name: "endpoint without a ready condition",
			objects: []client.Object{
				validatingWebhook("cluster.x-k8s.io", webhookClientConfig(testCABundle)), webhookEndpoints(nil),
			},
		},
		{
			name: "conversion webhook without a CA bundle",
			objects: []client.Object{
				conversionCRD("cluster.x-k8s.io", nil), readyEndpoints,
			},
			wantReason: "conversion webhook of CRD machines.cluster.x-k8s.io has no CA bundle yet",
		},
		{
			name: "other groups' webhooks aren't waited for",
			objects: []client.Object{
				validatingWebhook("cert-manager.io", webhookClientConfig(nil)),
				conversionCRD("acme.cert-manager.io", nil),
			},
		},
		{
			name: "URL webhooks aren't waited for",
			objects: []client.Object{
				validatingWebhook("cluster.x-k8s.io", admissionregistrationV1.WebhookClientConfig{URL: ptr.To("https://webhook.acme.com")}),
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			clusterClient := crFake.NewClientBuilder().WithScheme(scheme).WithObjects(tc.objects...).Build()
			reason, err := clusterAPIWebhookNotReady(context.Background(), clusterClient)
			require.NoError(t, err)
			assert.Equal(t, tc.wantReason, reason)
		})
	}
}

func TestWaitForClusterAPIWebhooks(t *testing.T) {
	// Mutates createKubernetesClientFn and clusterAPIWebhookPollInterval — sequential only.
	origInterval := clusterAPIWebhookPollInterval
	t.Cleanup(func() { clusterAPIWebhookPollInterval = origInterval })
	clusterAPIWebhookPollInterval = time.Millisecond

	scheme := newWebhookTestScheme(t)
	kubeconfigPath := writeKubeconfig(t, t.TempDir(), "main.yaml")

	t.Run("answering", func(t *testing.T) {
		stubClients(t, map[string]client.Client{
			kubeconfigPath: crFake.NewClientBuilder().WithScheme(scheme).WithObjects(
				validatingWebhook("cluster.x-k8s.io", webhookClientConfig(testCABundle)), webhookEndpoints(ptr.To(true)),
			).Build(),
		})

		require.NoError(t, WaitForClusterAPIWebhooks(context.Background(), kubeconfigPath, time.Second))
	})

	t.Run("times out saying why", func(t *testing.T) {
		stubClients(t, map[string]client.Client{
			kubeconfigPath: crFake.NewClientBuilder().WithScheme(scheme).WithObjects(
				validatingWebhook("cluster.x-k8s.io", webhookClientConfig(nil)),
			).Build(),
		})

		err := WaitForClusterAPIWebhooks(context.Background(), kubeconfigPath, 20*time.Millisecond)
		require.EqualError(t, err, "after 20ms, webhook validation.cluster.x-k8s.io has no CA bundle yet")
	})

	t.Run("waits for the API server to answer", func(t *testing.T) {
		orig := createKubernetesClientFn
		t.Cleanup(func() { createKubernetesClientFn = orig })

		answering := crFake.NewClientBuilder().WithScheme(scheme).WithObjects(
			validatingWebhook("cluster.x-k8s.io", webhookClientConfig(testCABundle)), webhookEndpoints(ptr.To(true)),
		).Build()
		attempts := 0
		createKubernetesClientFn = func(context.Context, string) (client.Client, error) {
			attempts++
			if attempts < 3 {
				return nil, errors.New("connection refused")
			}
			return answering, nil
		}

		require.NoError(t, WaitForClusterAPIWebhooks(context.Background(), kubeconfigPath, time.Second))
		assert.Equal(t, 3, attempts)
	})

	t.Run("times out saying the API server doesn't answer", func(t *testing.T) {
		stubClients(t, map[string]client.Client{})

		err := WaitForClusterAPIWebhooks(context.Background(), kubeconfigPath, 20*time.Millisecond)
		require.EqualError(t, err, "after 20ms, connection refused")
	})

	t.Run("cancelled", func(t *testing.T) {
		stubClients(t, map[string]client.Client{})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		err := WaitForClusterAPIWebhooks(ctx, kubeconfigPath, time.Second)
		require.ErrorIs(t, err, context.Canceled)
	})
}

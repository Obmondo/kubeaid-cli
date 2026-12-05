// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import (
	"context"
	"fmt"
	"strings"
	"time"

	admissionregistrationV1 "k8s.io/api/admissionregistration/v1"
	discoveryV1 "k8s.io/api/discovery/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const clusterAPIGroupSuffix = "cluster.x-k8s.io"

var clusterAPIWebhookPollInterval = 10 * time.Second

// A webhook the API server calls for Cluster API objects.
type webhookTarget struct {
	name     string
	caBundle []byte
	service  types.NamespacedName
}

// WaitForClusterAPIWebhooks waits until every Cluster API webhook in the cluster the kubeconfig
// points to can answer: it has a CA bundle, and its Service has a ready endpoint. 'clusterctl move'
// sends every object it creates through them, and stops at the first one that doesn't answer,
// leaving the Cluster paused.
func WaitForClusterAPIWebhooks(ctx context.Context, kubeconfigPath string, timeout time.Duration) error {
	var clusterClient client.Client
	notReady := ""
	pollErr := wait.PollUntilContextTimeout(ctx, clusterAPIWebhookPollInterval, timeout, true,
		func(ctx context.Context) (bool, error) {
			// Created in the loop: the API server may not answer yet either.
			if clusterClient == nil {
				created, err := createKubernetesClientFn(ctx, kubeconfigPath)
				if err != nil {
					notReady = err.Error()
					return false, nil
				}
				clusterClient = created
			}

			reason, err := clusterAPIWebhookNotReady(ctx, clusterClient)
			if err != nil {
				notReady = err.Error()
				return false, nil
			}

			notReady = reason
			return reason == "", nil
		},
	)
	switch {
	case pollErr == nil:
		return nil

	// Cancelled, such as by Ctrl+C.
	case ctx.Err() != nil:
		return ctx.Err()

	// Timed out before checking even once.
	case notReady == "":
		return pollErr
	}
	return fmt.Errorf("after %s, %s", timeout, notReady)
}

// Returns why a Cluster API webhook can't answer yet, or "" when they all can.
func clusterAPIWebhookNotReady(ctx context.Context, clusterClient client.Client) (string, error) {
	targets, err := clusterAPIWebhookTargets(ctx, clusterClient)
	if err != nil {
		return "", err
	}

	readyServices := map[types.NamespacedName]bool{}
	for _, target := range targets {
		if len(target.caBundle) == 0 {
			return target.name + " has no CA bundle yet", nil
		}

		ready, checked := readyServices[target.service]
		if !checked {
			ready, err = serviceHasReadyEndpoint(ctx, clusterClient, target.service)
			if err != nil {
				return "", err
			}
			readyServices[target.service] = ready
		}
		if !ready {
			return fmt.Sprintf("%s: Service %s has no ready endpoint", target.name, target.service), nil
		}
	}
	return "", nil
}

func clusterAPIWebhookTargets(ctx context.Context, clusterClient client.Client) ([]webhookTarget, error) {
	validating := &admissionregistrationV1.ValidatingWebhookConfigurationList{}
	if err := clusterClient.List(ctx, validating); err != nil {
		return nil, fmt.Errorf("listing validating webhook configurations: %w", err)
	}

	mutating := &admissionregistrationV1.MutatingWebhookConfigurationList{}
	if err := clusterClient.List(ctx, mutating); err != nil {
		return nil, fmt.Errorf("listing mutating webhook configurations: %w", err)
	}

	crds := &apiextensionsv1.CustomResourceDefinitionList{}
	if err := clusterClient.List(ctx, crds); err != nil {
		return nil, fmt.Errorf("listing CRDs: %w", err)
	}

	targets := []webhookTarget{}
	for _, configuration := range validating.Items {
		for _, webhook := range configuration.Webhooks {
			targets = appendAdmissionWebhook(targets, webhook.Name, webhook.ClientConfig, webhook.Rules)
		}
	}
	for _, configuration := range mutating.Items {
		for _, webhook := range configuration.Webhooks {
			targets = appendAdmissionWebhook(targets, webhook.Name, webhook.ClientConfig, webhook.Rules)
		}
	}
	for _, crd := range crds.Items {
		targets = appendConversionWebhook(targets, crd)
	}
	return targets, nil
}

func appendAdmissionWebhook(targets []webhookTarget,
	name string,
	clientConfig admissionregistrationV1.WebhookClientConfig,
	rules []admissionregistrationV1.RuleWithOperations,
) []webhookTarget {
	if clientConfig.Service == nil || !rulesCoverClusterAPI(rules) {
		return targets
	}

	return append(targets, webhookTarget{
		name:     "webhook " + name,
		caBundle: clientConfig.CABundle,
		service: types.NamespacedName{
			Namespace: clientConfig.Service.Namespace,
			Name:      clientConfig.Service.Name,
		},
	})
}

func appendConversionWebhook(targets []webhookTarget, crd apiextensionsv1.CustomResourceDefinition) []webhookTarget {
	conversion := crd.Spec.Conversion
	if !isClusterAPIGroup(crd.Spec.Group) ||
		conversion == nil || conversion.Strategy != apiextensionsv1.WebhookConverter ||
		conversion.Webhook == nil || conversion.Webhook.ClientConfig == nil ||
		conversion.Webhook.ClientConfig.Service == nil {
		return targets
	}

	clientConfig := conversion.Webhook.ClientConfig
	return append(targets, webhookTarget{
		name:     "conversion webhook of CRD " + crd.Name,
		caBundle: clientConfig.CABundle,
		service: types.NamespacedName{
			Namespace: clientConfig.Service.Namespace,
			Name:      clientConfig.Service.Name,
		},
	})
}

func rulesCoverClusterAPI(rules []admissionregistrationV1.RuleWithOperations) bool {
	for _, rule := range rules {
		for _, group := range rule.APIGroups {
			if isClusterAPIGroup(group) {
				return true
			}
		}
	}
	return false
}

func isClusterAPIGroup(group string) bool {
	return group == clusterAPIGroupSuffix || strings.HasSuffix(group, "."+clusterAPIGroupSuffix)
}

func serviceHasReadyEndpoint(ctx context.Context, clusterClient client.Client, service types.NamespacedName) (bool, error) {
	endpointSlices := &discoveryV1.EndpointSliceList{}
	err := clusterClient.List(ctx, endpointSlices,
		client.InNamespace(service.Namespace),
		client.MatchingLabels{discoveryV1.LabelServiceName: service.Name},
	)
	if err != nil {
		return false, fmt.Errorf("listing EndpointSlices of Service %s: %w", service, err)
	}

	for _, endpointSlice := range endpointSlices.Items {
		for _, endpoint := range endpointSlice.Endpoints {
			// A missing ready condition means ready.
			if endpoint.Conditions.Ready == nil || *endpoint.Conditions.Ready {
				return true, nil
			}
		}
	}
	return false, nil
}

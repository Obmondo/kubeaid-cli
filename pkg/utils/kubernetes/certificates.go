// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"time"

	k8sAPIErrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/Obmondo/kubeaid-cli/pkg/utils/progress"
)

// certManagerCertificateGVK is the GroupVersionKind of cert-manager's
// Certificate CRD. We read it through the unstructured client so
// kubeaid-cli doesn't have to vendor the cert-manager API module — a
// `kubectl get certificate`-equivalent is all the bootstrap needs.
var certManagerCertificateGVK = schema.GroupVersionKind{
	Group:   "cert-manager.io",
	Version: "v1",
	Kind:    "Certificate",
}

// Poll cadence + cap for WaitForCertificatesReady. ACME HTTP-01
// issuance (present challenge → Let's Encrypt validation → finalize)
// usually finishes within a minute or two; 10 minutes is a generous
// safety net for slow DNS propagation or cert-manager's retry backoff.
// Package-level vars so tests can shrink them.
var (
	waitForCertificatesReadyTimeout      = 10 * time.Minute
	waitForCertificatesReadyPollInterval = 10 * time.Second
)

// WaitForCertificatesReady blocks until every Certificate in certs
// reports Ready=True, ctx is cancelled, or waitForCertificatesReadyTimeout
// passes. An empty certs slice is a no-op.
//
// On a VPN cluster the netbird / keycloak workloads are unusable until
// Traefik serves a real TLS cert for their FQDNs — netbird-management,
// for instance, crashloops on the OIDC discovery fetch while Traefik
// falls back to its self-signed default. Gating the bootstrap here
// turns that cryptic downstream x509 crashloop into a clear
// "cert <name> is not Ready: <reason>" failure that points the operator
// straight at cert-manager's Order / Challenge.
//
// cert-manager retries failed issuance with backoff, so a transient
// failure resolves on its own — the loop keeps polling and only gives
// up at the timeout, printing the last-seen reasons and a cert-manager
// describe hint to stderr (see printCertificateFailureHint).
// Certificates are read via the unstructured client (GVK
// cert-manager.io/v1 Certificate); a Certificate that doesn't exist yet
// counts as not-ready, since cert-manager's ingress-shim creates it
// once the Ingress is synced.
func WaitForCertificatesReady(
	ctx context.Context,
	kubeClient client.Client,
	certs []types.NamespacedName,
) error {
	if len(certs) == 0 {
		return nil
	}

	ctx, cancel := context.WithTimeout(ctx, waitForCertificatesReadyTimeout)
	defer cancel()

	for {
		var notReady []string
		for _, certKey := range certs {
			if ready, detail := isCertificateReady(ctx, kubeClient, certKey); !ready {
				notReady = append(notReady,
					fmt.Sprintf("%s/%s (%s)", certKey.Namespace, certKey.Name, detail),
				)
			}
		}

		if len(notReady) == 0 {
			slog.InfoContext(ctx, "All TLS Certificates are Ready")
			return nil
		}

		slog.InfoContext(ctx, "Waiting for TLS Certificates to be issued by cert-manager",
			slog.Any("not_ready", notReady),
		)

		select {
		case <-ctx.Done():
			// Pause the bar's spinner so its 100ms auto-render can't
			// \r-scribble over the multi-line hint, then surface the
			// per-cert reasons + the describe command on stderr. The
			// returned error stays terse — the actionable detail is in
			// the hint printed just above it. Mirrors how
			// WaitForDNSResolution hands off to printStaleCacheHint.
			bar := progress.FromCtx(ctx)
			bar.Pause()
			printCertificateFailureHint(os.Stderr, notReady)
			bar.Resume()

			return fmt.Errorf(
				"TLS Certificate issuance timed out after %s",
				waitForCertificatesReadyTimeout,
			)
		case <-time.After(waitForCertificatesReadyPollInterval):
		}
	}
}

// printCertificateFailureHint writes a short troubleshooting note to w
// when the Certificate wait times out. cert-manager records why an
// issuance failed across a chain of resources (Certificate →
// CertificateRequest → Order → Challenge); the hint lists the
// Certificates still not Ready with their last-seen reason and points
// the operator at the one describe command that walks the whole chain.
//
// Mirrors WaitForDNSResolution's printStaleCacheHint — the detail goes
// to stderr here so the returned error can stay a terse one-liner.
func printCertificateFailureHint(w io.Writer, notReady []string) {
	_, _ = fmt.Fprintf(w, "\n"+
		"TLS Certificates still not issued by cert-manager after %s:\n\n"+
		"  ✗ %s\n\n"+
		"Possible causes:\n"+
		"  1. The ACME HTTP-01 challenge can't reach the Ingress. Test the path —\n"+
		"     a 404 means it's reachable; an empty reply or timeout is the bug:\n"+
		"       curl -v http://<FQDN>/.well-known/acme-challenge/test\n"+
		"  2. Let's Encrypt rate-limited the domain after repeated failed attempts.\n"+
		"\n"+
		"Inspect the cert-manager chain to find why issuance failed:\n"+
		"  kubectl describe certificate,certificaterequest,order,challenge -A\n"+
		"\n"+
		"Fix the issue, then re-run `kubeaid-cli cluster bootstrap`.\n"+
		"\n",
		waitForCertificatesReadyTimeout,
		strings.Join(notReady, "\n  ✗ "),
	)
}

// isCertificateReady reports whether the named cert-manager Certificate
// has a Ready condition with status "True". The second return value is
// a short human-readable detail for the not-ready case.
//
// On failure it prefers the Issuing condition's reason/message over
// Ready's: a stuck Certificate carries Ready=False with the unhelpful
// reason "DoesNotExist" (the Secret just isn't there yet), while the
// Issuing=False/reason=Failed condition is where cert-manager records
// *why* the last attempt failed.
func isCertificateReady(
	ctx context.Context,
	kubeClient client.Client,
	certKey types.NamespacedName,
) (bool, string) {
	cert := &unstructured.Unstructured{}
	cert.SetGroupVersionKind(certManagerCertificateGVK)

	if err := kubeClient.Get(ctx, certKey, cert); err != nil {
		if k8sAPIErrors.IsNotFound(err) {
			return false, "not created yet"
		}
		return false, fmt.Sprintf("read error: %v", err)
	}
	return CertificateReadiness(cert)
}

// CertificateReadiness reports whether a cert-manager Certificate is Ready,
// and why not, from the object alone.
func CertificateReadiness(cert *unstructured.Unstructured) (bool, string) {
	conditions, found, err := unstructured.NestedSlice(cert.Object, "status", "conditions")
	if err != nil || !found {
		return false, "no status conditions yet"
	}

	var readyCond, issuingCond map[string]any
	for _, c := range conditions {
		condition, ok := c.(map[string]any)
		if !ok {
			continue
		}
		switch condition["type"] {
		case "Ready":
			readyCond = condition
		case "Issuing":
			issuingCond = condition
		}
	}

	if readyCond != nil && readyCond["status"] == "True" {
		return true, ""
	}

	// Not Ready. If the last issuance attempt failed, that condition
	// holds the real reason — surface it (with the attempt count so a
	// genuinely-stuck cert is distinguishable from a slow first try).
	if issuingCond != nil &&
		issuingCond["status"] == "False" && issuingCond["reason"] == "Failed" {
		detail := conditionDetail(issuingCond)
		if attempts, ok, _ := unstructured.NestedInt64(
			cert.Object, "status", "failedIssuanceAttempts",
		); ok && attempts > 0 {
			detail = fmt.Sprintf("%s [failedIssuanceAttempts=%d]", detail, attempts)
		}
		return false, detail
	}

	// Still issuing / no failure recorded yet — the Ready message
	// ("DoesNotExist", "Issuing certificate as Secret does not exist")
	// is the best we have.
	if readyCond != nil {
		return false, conditionDetail(readyCond)
	}
	return false, "no Ready condition yet"
}

// conditionDetail formats a Kubernetes-style condition's reason +
// message into a single human-readable line.
func conditionDetail(condition map[string]any) string {
	reason, _ := condition["reason"].(string)
	message, _ := condition["message"].(string)
	switch {
	case reason != "" && message != "":
		return reason + ": " + message
	case message != "":
		return message
	case reason != "":
		return reason
	default:
		return "Ready!=True"
	}
}

// ListCertificates lists cert-manager Certificates in every namespace. It
// returns none, without an error, when cert-manager isn't installed.
func ListCertificates(ctx context.Context, kubeClient client.Client) ([]unstructured.Unstructured, error) {
	return listUnstructured(ctx, kubeClient, certManagerCertificateGVK)
}

// listUnstructured lists every object of gvk, or none when its CRD isn't installed.
func listUnstructured(
	ctx context.Context,
	kubeClient client.Client,
	gvk schema.GroupVersionKind,
) ([]unstructured.Unstructured, error) {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(gvk.GroupVersion().WithKind(gvk.Kind + "List"))
	if err := kubeClient.List(ctx, list); err != nil {
		if meta.IsNoMatchError(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("listing %s: %w", gvk.Kind, err)
	}
	return list.Items, nil
}

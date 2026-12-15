// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	coreV1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metaV1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	crFake "sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func statusNode(name string, ready bool, roles ...string) *coreV1.Node {
	status := coreV1.ConditionFalse
	if ready {
		status = coreV1.ConditionTrue
	}
	labels := map[string]string{"kubernetes.io/hostname": name}
	for _, role := range roles {
		labels[nodeRoleLabelPrefix+role] = ""
	}
	return &coreV1.Node{
		ObjectMeta: metaV1.ObjectMeta{Name: name, Labels: labels},
		Status: coreV1.NodeStatus{
			Conditions: []coreV1.NodeCondition{{Type: coreV1.NodeReady, Status: status}},
			NodeInfo:   coreV1.NodeSystemInfo{KubeletVersion: "v1.35.2"},
		},
	}
}

func statusApp(name, syncStatus, health string) unstructured.Unstructured {
	app := unstructured.Unstructured{Object: map[string]any{}}
	app.SetNamespace("argocd")
	app.SetName(name)
	status := map[string]any{}
	if syncStatus != "" {
		status["sync"] = map[string]any{"status": syncStatus}
	}
	if health != "" {
		status["health"] = map[string]any{"status": health}
	}
	app.Object["status"] = status
	return app
}

func statusCert(namespace, name string, ready bool, notAfter string) unstructured.Unstructured {
	cert := unstructured.Unstructured{Object: map[string]any{}}
	cert.SetNamespace(namespace)
	cert.SetName(name)
	readyStatus, reason := "False", "DoesNotExist"
	if ready {
		readyStatus, reason = "True", "Ready"
	}
	status := map[string]any{
		"conditions": []any{map[string]any{"type": "Ready", "status": readyStatus, "reason": reason}},
	}
	if notAfter != "" {
		status["notAfter"] = notAfter
	}
	cert.Object["status"] = status
	return cert
}

// statusClient serves nodes from the fake tracker, and apps and certificates
// by kind. A nil slice means that CRD isn't installed.
func statusClient(t *testing.T, nodes []client.Object, apps, certs []unstructured.Unstructured) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, coreV1.AddToScheme(scheme))

	serve := func(list *unstructured.UnstructuredList, group string, items []unstructured.Unstructured) error {
		if items == nil {
			return &meta.NoKindMatchError{GroupKind: schema.GroupKind{Group: group, Kind: list.GetKind()}}
		}
		list.Items = items
		return nil
	}
	return crFake.NewClientBuilder().WithScheme(scheme).WithObjects(nodes...).WithInterceptorFuncs(interceptor.Funcs{
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			u, ok := list.(*unstructured.UnstructuredList)
			if !ok {
				return c.List(ctx, list, opts...)
			}
			switch u.GetKind() {
			case "ApplicationList":
				return serve(u, "argoproj.io", apps)
			case "CertificateList":
				return serve(u, "cert-manager.io", certs)
			}
			return errors.New("unexpected list " + u.GetKind())
		},
	}).Build()
}

func TestCollectClusterStatus(t *testing.T) {
	clusterClient := statusClient(t,
		[]client.Object{
			statusNode("worker-1", false, "worker"),
			statusNode("cp-1", true, "control-plane"),
		},
		[]unstructured.Unstructured{
			statusApp("traefik", "Synced", "Healthy"),
			statusApp("cert-manager", "OutOfSync", "Healthy"),
			statusApp("argocd", "Synced", "Healthy"),
			statusApp("new-app", "", ""),
		},
		[]unstructured.Unstructured{
			statusCert("traefik", "wildcard", true, "2027-01-30T10:00:00Z"),
			statusCert("keycloakx", "keycloak-tls", false, ""),
		},
	)

	report, err := collectClusterStatus(t.Context(), clusterClient, "/home/me/.config/kubeaid-cli/demo/kubeconfigs/main.yaml")
	require.NoError(t, err)

	assert.Equal(t, "/home/me/.config/kubeaid-cli/demo/kubeconfigs/main.yaml", report.Kubeconfig)
	assert.Equal(t, []NodeStatus{
		{Name: "cp-1", Ready: true, Roles: []string{"control-plane"}, Version: "v1.35.2"},
		{Name: "worker-1", Ready: false, Roles: []string{"worker"}, Version: "v1.35.2"},
	}, report.Nodes)

	assert.Equal(t, []AppStatus{
		{Namespace: "argocd", Name: "cert-manager", Sync: "OutOfSync", Health: "Healthy"},
		{Namespace: "argocd", Name: "new-app", Sync: "Unknown", Health: "Unknown"},
		{Namespace: "argocd", Name: "argocd", Sync: "Synced", Health: "Healthy"},
		{Namespace: "argocd", Name: "traefik", Sync: "Synced", Health: "Healthy"},
	}, report.Apps, "apps that need a look come first")

	require.Len(t, report.Certificates, 2)
	assert.Equal(t, "keycloak-tls", report.Certificates[0].Name, "certificates that aren't Ready come first")
	assert.False(t, report.Certificates[0].Ready)
	assert.Equal(t, "DoesNotExist", report.Certificates[0].Detail)
	assert.Nil(t, report.Certificates[0].NotAfter)
	assert.True(t, report.Certificates[1].Ready)
	require.NotNil(t, report.Certificates[1].NotAfter)
	assert.Equal(t, time.Date(2027, 1, 30, 10, 0, 0, 0, time.UTC), *report.Certificates[1].NotAfter)
}

func TestCollectClusterStatus_WithoutArgoCDOrCertManager(t *testing.T) {
	clusterClient := statusClient(t, []client.Object{statusNode("k3d-server-0", true, "control-plane", "master")}, nil, nil)

	report, err := collectClusterStatus(t.Context(), clusterClient, "/tmp/kubeconfig")
	require.NoError(t, err)
	assert.Equal(t, []string{"control-plane", "master"}, report.Nodes[0].Roles)
	assert.Empty(t, report.Apps)
	assert.Empty(t, report.Certificates)

	// JSON keeps empty lists as [], not null.
	out, err := json.Marshal(report)
	require.NoError(t, err)
	assert.Contains(t, string(out), `"argocdApps":[]`)
	assert.Contains(t, string(out), `"certificates":[]`)
}

func TestRenderClusterStatus(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	notAfter := time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC)

	out := renderClusterStatus(ClusterStatusReport{
		Kubeconfig: "/home/me/main.yaml",
		Nodes: []NodeStatus{
			{Name: "cp-1", Ready: true, Roles: []string{"control-plane"}, Version: "v1.35.2"},
			{Name: "worker-1", Ready: false, Roles: []string{}, Version: "v1.35.2"},
		},
		Apps: []AppStatus{
			{Name: "cert-manager", Sync: "OutOfSync", Health: "Degraded"},
			{Name: "traefik", Sync: "Synced", Health: "Healthy"},
		},
		Certificates: []CertificateStatus{
			{Namespace: "keycloakx", Name: "keycloak-tls", Detail: "Failed: ACME challenge failed"},
			{Namespace: "traefik", Name: "wildcard", Ready: true, NotAfter: &notAfter},
		},
	}, now, false)

	assert.Contains(t, out, "Kubeconfig: /home/me/main.yaml\n")
	assert.Contains(t, out, "Nodes: 1 of 2 Ready\n")
	assert.Regexp(t, `cp-1\s+Ready\s+control-plane\s+v1\.35\.2`, out)
	assert.Regexp(t, `worker-1\s+NotReady\s+<none>\s+v1\.35\.2`, out)
	assert.Contains(t, out, "ArgoCD apps: 1 of 2 Synced and Healthy\n")
	assert.Regexp(t, `cert-manager\s+OutOfSync\s+Degraded`, out)
	assert.Contains(t, out, "Certificates: 1 of 2 Ready\n")
	assert.Regexp(t, `keycloakx\s+keycloak-tls\s+False\s+-\s+Failed: ACME challenge failed`, out)
	assert.Regexp(t, `traefik\s+wildcard\s+True\s+2027-03-01 \(in 80d\)`, out)
}

func TestRenderClusterStatus_Empty(t *testing.T) {
	out := renderClusterStatus(ClusterStatusReport{Kubeconfig: "/k"}, time.Now(), false)
	assert.Contains(t, out, "Nodes: 0 of 0 Ready")
	assert.Contains(t, out, "ArgoCD apps: none found")
	assert.Contains(t, out, "Certificates: none found")
}

func TestRenderClusterStatus_FlagsCertificatesPastRenewal(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	soon := now.Add(5 * 24 * time.Hour)
	later := now.Add(60 * 24 * time.Hour)

	out := renderClusterStatus(ClusterStatusReport{
		Kubeconfig: "/k",
		Certificates: []CertificateStatus{
			{Namespace: "traefik", Name: "soon", Ready: true, NotAfter: &soon, RenewalOverdue: true},
			{Namespace: "traefik", Name: "later", Ready: true, NotAfter: &later},
		},
	}, now, false)

	assert.Contains(t, out, "Certificates: 2 of 2 Ready, 1 past their renewal time\n")
	assert.Regexp(t, `soon\s+True\s+2026-12-15 \(in 5d\)\s+not renewed on time: check cert-manager's logs`, out)
	assert.Regexp(t, `later\s+True\s+2027-02-08 \(in 60d\)\n`, out)
}

func TestRenderClusterStatus_ColourKeepsColumnsAligned(t *testing.T) {
	report := ClusterStatusReport{
		Kubeconfig: "/k",
		Nodes: []NodeStatus{
			{Name: "cp-1", Ready: true, Version: "v1.35.2"},
			{Name: "worker-1", Ready: false, Version: "v1.35.2"},
		},
		Apps: []AppStatus{
			{Name: "cert-manager", Sync: "OutOfSync", Health: "Degraded"},
			{Name: "traefik", Sync: "Synced", Health: "Progressing"},
		},
	}
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	plain := renderClusterStatus(report, now, false)
	coloured := renderClusterStatus(report, now, true)

	assert.Contains(t, coloured, "\033[31mNotReady\033[0m")
	assert.Contains(t, coloured, "\033[31mOutOfSync\033[0m")
	assert.Contains(t, coloured, "\033[31mDegraded\033[0m")
	assert.Contains(t, coloured, "\033[33mProgressing\033[0m")
	// Without the escape codes, it's the plain table, column for column.
	assert.Equal(t, plain, regexp.MustCompile("\033\\[[0-9]+m").ReplaceAllString(coloured, ""))
}

func TestCertificateStatuses_PastRenewalComesFirst(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	cert := func(name, notAfter, renewalTime string) unstructured.Unstructured {
		return unstructured.Unstructured{Object: map[string]any{
			"metadata": map[string]any{"name": name, "namespace": "ns"},
			"status": map[string]any{
				"notAfter":    notAfter,
				"renewalTime": renewalTime,
				"conditions":  []any{map[string]any{"type": "Ready", "status": "True"}},
			},
		}}
	}

	statuses := certificateStatuses([]unstructured.Unstructured{
		// A one-day certificate, renewed on schedule: expires soon, but fine.
		cert("a-short-lived", "2026-12-11T06:00:00Z", "2026-12-10T22:00:00Z"),
		// Renewal was due two days ago and it hasn't happened: stuck.
		cert("b-stuck", "2026-12-20T00:00:00Z", "2026-12-08T00:00:00Z"),
		// Renewal time passed half an hour ago: cert-manager may still be on it.
		cert("c-just-due", "2027-01-20T00:00:00Z", "2026-12-10T11:30:00Z"),
	}, now)

	require.Len(t, statuses, 3)
	assert.Equal(t, "b-stuck", statuses[0].Name, "the stuck one is listed first")
	assert.True(t, statuses[0].RenewalOverdue)
	assert.False(t, statuses[1].RenewalOverdue)
	assert.False(t, statuses[2].RenewalOverdue)
}

func TestFormatExpiry(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) *time.Time { t := now.Add(d); return &t }

	assert.Equal(t, "-", formatExpiry(nil, now))
	assert.Equal(t, "2026-12-09 (expired)", formatExpiry(at(-24*time.Hour), now))
	assert.Equal(t, "2026-12-10 (today)", formatExpiry(at(time.Hour), now))
	assert.Equal(t, "2027-01-09 (in 30d)", formatExpiry(at(30*24*time.Hour), now))
}

// Apps come from every namespace, so the table names it: two apps can share a name.
func TestRenderClusterStatus_AppsShowTheirNamespace(t *testing.T) {
	statuses := appStatuses([]unstructured.Unstructured{
		argoCDApp("team-b", "web", "Synced", "Healthy"),
		argoCDApp("argocd", "web", "Synced", "Healthy"),
	})
	require.Len(t, statuses, 2)
	assert.Equal(t, "argocd", statuses[0].Namespace, "sorted by namespace, then name")

	out := renderClusterStatus(ClusterStatusReport{Kubeconfig: "/k", Apps: statuses}, time.Now(), false)
	assert.Regexp(t, `NAMESPACE\s+NAME\s+SYNC\s+HEALTH`, out)
	assert.Regexp(t, `argocd\s+web\s+Synced\s+Healthy`, out)
	assert.Regexp(t, `team-b\s+web\s+Synced\s+Healthy`, out)
}

func argoCDApp(namespace, name, sync, health string) unstructured.Unstructured {
	app := unstructured.Unstructured{Object: map[string]any{
		"status": map[string]any{
			"sync":   map[string]any{"status": sync},
			"health": map[string]any{"status": health},
		},
	}}
	app.SetNamespace(namespace)
	app.SetName(name)
	return app
}

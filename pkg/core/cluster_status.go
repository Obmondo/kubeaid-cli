// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	coreV1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/Obmondo/kubeaid-cli/pkg/utils/assert"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/kubernetes"
)

// ClusterStatusReport is what `cluster status` shows, and its -o json output.
type ClusterStatusReport struct {
	Kubeconfig   string              `json:"kubeconfig"`
	Nodes        []NodeStatus        `json:"nodes"`
	Apps         []AppStatus         `json:"argocdApps"`
	Certificates []CertificateStatus `json:"certificates"`
}

type NodeStatus struct {
	Name    string   `json:"name"`
	Ready   bool     `json:"ready"`
	Roles   []string `json:"roles"`
	Version string   `json:"version"`
}

type AppStatus struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Sync      string `json:"sync"`
	Health    string `json:"health"`
}

// OK is true for an app that's Synced and Healthy.
func (a AppStatus) OK() bool {
	return a.Sync == "Synced" && a.Health == "Healthy"
}

type CertificateStatus struct {
	Namespace string     `json:"namespace"`
	Name      string     `json:"name"`
	Ready     bool       `json:"ready"`
	NotAfter  *time.Time `json:"notAfter,omitempty"`
	// Detail says why it isn't Ready.
	Detail string `json:"detail,omitempty"`
}

// ClusterStatus prints the cluster's nodes, ArgoCD apps and certificates, read
// with kubeconfigPath. Like backup status, it exits non-zero only when the
// cluster can't be read, not when something in it is unhealthy.
func ClusterStatus(ctx context.Context, kubeconfigPath, outputFormat string) {
	missingMessage := "Can't read the kubeconfig passed with --kubeconfig"
	if kubeconfigPath == "" {
		kubeconfigPath = generalKubeconfigPath()
		missingMessage = "No kubeconfig for this cluster: bootstrap it first, or pass --kubeconfig"
	}
	kubeconfigPath = absolutePath(kubeconfigPath)

	_, err := os.Stat(kubeconfigPath)
	assert.AssertErrNil(ctx, err, missingMessage)

	clusterClient, err := kubernetes.CreateKubernetesClient(ctx, kubeconfigPath)
	assert.AssertErrNil(ctx, err, "Couldn't reach the cluster with "+kubeconfigPath)

	report, err := collectClusterStatus(ctx, clusterClient, kubeconfigPath)
	assert.AssertErrNil(ctx, err, "Failed reading the cluster's status")

	if outputFormat == outputFormatJSON {
		encoder := json.NewEncoder(os.Stdout) //nolint:forbidigo // machine-readable output, not a log line
		encoder.SetIndent("", "  ")
		assert.AssertErrNil(ctx, encoder.Encode(report), "Failed writing cluster status JSON to stdout")
		return
	}
	fmt.Print(renderClusterStatus(report, time.Now())) //nolint:forbidigo // operator-facing terminal output
}

func collectClusterStatus(ctx context.Context, clusterClient client.Client, kubeconfigPath string) (ClusterStatusReport, error) {
	report := ClusterStatusReport{Kubeconfig: kubeconfigPath}

	nodes := &coreV1.NodeList{}
	if err := clusterClient.List(ctx, nodes); err != nil {
		return report, fmt.Errorf("listing nodes: %w", err)
	}
	report.Nodes = nodeStatuses(nodes.Items)

	apps, err := kubernetes.ListArgoCDApplications(ctx, clusterClient)
	if err != nil {
		return report, err
	}
	report.Apps = appStatuses(apps)

	certificates, err := kubernetes.ListCertificates(ctx, clusterClient)
	if err != nil {
		return report, err
	}
	report.Certificates = certificateStatuses(certificates)

	return report, nil
}

const nodeRoleLabelPrefix = "node-role.kubernetes.io/"

const columnName = "NAME"

func nodeStatuses(nodes []coreV1.Node) []NodeStatus {
	statuses := make([]NodeStatus, 0, len(nodes))
	for _, node := range nodes {
		status := NodeStatus{Name: node.Name, Version: node.Status.NodeInfo.KubeletVersion, Roles: []string{}}
		for _, condition := range node.Status.Conditions {
			if condition.Type == coreV1.NodeReady {
				status.Ready = condition.Status == coreV1.ConditionTrue
			}
		}
		for label := range node.Labels {
			if role, ok := strings.CutPrefix(label, nodeRoleLabelPrefix); ok && role != "" {
				status.Roles = append(status.Roles, role)
			}
		}
		sort.Strings(status.Roles)
		statuses = append(statuses, status)
	}
	sort.Slice(statuses, func(i, j int) bool { return statuses[i].Name < statuses[j].Name })
	return statuses
}

func appStatuses(apps []unstructured.Unstructured) []AppStatus {
	statuses := make([]AppStatus, 0, len(apps))
	for _, app := range apps {
		syncStatus, _, _ := unstructured.NestedString(app.Object, "status", "sync", "status")
		health, _, _ := unstructured.NestedString(app.Object, "status", "health", "status")
		statuses = append(statuses, AppStatus{
			Namespace: app.GetNamespace(),
			Name:      app.GetName(),
			Sync:      orUnknown(syncStatus),
			Health:    orUnknown(health),
		})
	}
	// The ones that need a look first.
	sort.Slice(statuses, func(i, j int) bool {
		if statuses[i].OK() != statuses[j].OK() {
			return !statuses[i].OK()
		}
		return statuses[i].Name < statuses[j].Name
	})
	return statuses
}

func certificateStatuses(certificates []unstructured.Unstructured) []CertificateStatus {
	statuses := make([]CertificateStatus, 0, len(certificates))
	for i := range certificates {
		cert := &certificates[i]
		ready, detail := kubernetes.CertificateReadiness(cert)
		status := CertificateStatus{Namespace: cert.GetNamespace(), Name: cert.GetName(), Ready: ready, Detail: detail}
		if notAfter, found, _ := unstructured.NestedString(cert.Object, "status", "notAfter"); found {
			if parsed, err := time.Parse(time.RFC3339, notAfter); err == nil {
				status.NotAfter = &parsed
			}
		}
		statuses = append(statuses, status)
	}
	sort.Slice(statuses, func(i, j int) bool {
		if statuses[i].Ready != statuses[j].Ready {
			return !statuses[i].Ready
		}
		return statuses[i].Namespace+"/"+statuses[i].Name < statuses[j].Namespace+"/"+statuses[j].Name
	})
	return statuses
}

func orUnknown(value string) string {
	if value == "" {
		return "Unknown"
	}
	return value
}

func renderClusterStatus(report ClusterStatusReport, now time.Time) string {
	var w strings.Builder

	fmt.Fprintf(&w, "Kubeconfig: %s\n", report.Kubeconfig)

	ready := 0
	for _, node := range report.Nodes {
		if node.Ready {
			ready++
		}
	}
	fmt.Fprintf(&w, "\nNodes: %d of %d Ready\n", ready, len(report.Nodes))
	writeTable(&w, []string{columnName, "STATUS", "ROLES", "VERSION"}, len(report.Nodes), func(i int) []string {
		node := report.Nodes[i]
		status := "NotReady"
		if node.Ready {
			status = "Ready"
		}
		roles := strings.Join(node.Roles, ",")
		if roles == "" {
			roles = "<none>"
		}
		return []string{node.Name, status, roles, node.Version}
	})

	if len(report.Apps) == 0 {
		fmt.Fprintln(&w, "\nArgoCD apps: none found, ArgoCD isn't installed or has no apps")
	} else {
		ok := 0
		for _, app := range report.Apps {
			if app.OK() {
				ok++
			}
		}
		fmt.Fprintf(&w, "\nArgoCD apps: %d of %d Synced and Healthy\n", ok, len(report.Apps))
		writeTable(&w, []string{columnName, "SYNC", "HEALTH"}, len(report.Apps), func(i int) []string {
			app := report.Apps[i]
			return []string{app.Name, app.Sync, app.Health}
		})
	}

	if len(report.Certificates) == 0 {
		fmt.Fprintln(&w, "\nCertificates: none found")
		return w.String()
	}
	readyCerts := 0
	for _, cert := range report.Certificates {
		if cert.Ready {
			readyCerts++
		}
	}
	fmt.Fprintf(&w, "\nCertificates: %d of %d Ready\n", readyCerts, len(report.Certificates))
	writeTable(&w, []string{"NAMESPACE", columnName, "READY", "EXPIRES", "DETAIL"}, len(report.Certificates),
		func(i int) []string {
			cert := report.Certificates[i]
			readyText := "False"
			if cert.Ready {
				readyText = "True"
			}
			return []string{cert.Namespace, cert.Name, readyText, formatExpiry(cert.NotAfter, now), cert.Detail}
		})

	return w.String()
}

func writeTable(w *strings.Builder, header []string, rows int, row func(int) []string) {
	if rows == 0 {
		return
	}
	table := tabwriter.NewWriter(w, tabwriterMinWidth, tabwriterTabWidth, tabwriterPadding, ' ', 0)
	_, _ = fmt.Fprintln(table, "  "+strings.Join(header, "\t"))
	for i := range rows {
		_, _ = fmt.Fprintln(table, "  "+strings.TrimRight(strings.Join(row(i), "\t"), "\t"))
	}
	_ = table.Flush()
}

// formatExpiry says when a certificate expires, like "2027-03-01 (in 81d)".
func formatExpiry(notAfter *time.Time, now time.Time) string {
	if notAfter == nil {
		return "-"
	}
	date := notAfter.UTC().Format(time.DateOnly)
	left := notAfter.Sub(now)
	if left < 0 {
		return date + " (expired)"
	}
	days := int(left.Hours() / 24)
	if days == 0 {
		return date + " (today)"
	}
	return fmt.Sprintf("%s (in %dd)", date, days)
}

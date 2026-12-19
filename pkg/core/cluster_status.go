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

	"golang.org/x/term"
	coreV1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/Obmondo/clusteraid/pkg/config"
	"github.com/Obmondo/clusteraid/pkg/utils/assert"
	"github.com/Obmondo/clusteraid/pkg/utils/kubernetes"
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
	return a.Sync == synced && a.Health == healthy
}

type CertificateStatus struct {
	Namespace string     `json:"namespace"`
	Name      string     `json:"name"`
	Ready     bool       `json:"ready"`
	NotAfter  *time.Time `json:"notAfter,omitempty"`
	// RenewalOverdue is a Ready certificate past cert-manager's own renewal time
	// (status.renewalTime) by renewalGrace: cert-manager should have renewed it,
	// so it's stuck. A short-lived certificate renewed on schedule isn't.
	RenewalOverdue bool `json:"renewalOverdue,omitempty"`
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

	unreachable := "Couldn't reach the cluster with " + kubeconfigPath
	if config.LocalK0sEnabled() {
		unreachable += ". Is k0s running? 'sudo systemctl status k0scontroller' says"
	}
	clusterClient, err := kubernetes.CreateKubernetesClient(ctx, kubeconfigPath)
	assert.AssertErrNil(ctx, err, unreachable)

	report, err := collectClusterStatus(ctx, clusterClient, kubeconfigPath)
	assert.AssertErrNil(ctx, err, "Failed reading the cluster's status")

	if outputFormat == outputFormatJSON {
		encoder := json.NewEncoder(os.Stdout) //nolint:forbidigo // machine-readable output, not a log line
		encoder.SetIndent("", "  ")
		assert.AssertErrNil(ctx, encoder.Encode(report), "Failed writing cluster status JSON to stdout")
		return
	}
	// Colour only on a terminal, so a piped table has no escape codes in it.
	colour := term.IsTerminal(int(os.Stdout.Fd())) && os.Getenv("NO_COLOR") == "" //nolint:gosec,forbidigo // fd fits an int
	fmt.Print(renderClusterStatus(report, time.Now(), colour))                    //nolint:forbidigo // operator-facing terminal output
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
	report.Certificates = certificateStatuses(certificates, time.Now())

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
	// The ones that need a look first, then by namespace and name, as certificates are.
	sort.Slice(statuses, func(i, j int) bool {
		if statuses[i].OK() != statuses[j].OK() {
			return !statuses[i].OK()
		}
		return statuses[i].Namespace+"/"+statuses[i].Name < statuses[j].Namespace+"/"+statuses[j].Name
	})
	return statuses
}

// renewalGrace is how long past its renewal time a certificate may go unrenewed:
// cert-manager renews within minutes, and retries a failed order for a while.
const renewalGrace = time.Hour

func certificateStatuses(certificates []unstructured.Unstructured, now time.Time) []CertificateStatus {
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
		if renewal, found, _ := unstructured.NestedString(cert.Object, "status", "renewalTime"); found && ready {
			if parsed, err := time.Parse(time.RFC3339, renewal); err == nil {
				status.RenewalOverdue = now.After(parsed.Add(renewalGrace))
			}
		}
		statuses = append(statuses, status)
	}
	sort.Slice(statuses, func(i, j int) bool {
		if statuses[i].Ready != statuses[j].Ready {
			return !statuses[i].Ready
		}
		if statuses[i].RenewalOverdue != statuses[j].RenewalOverdue {
			return statuses[i].RenewalOverdue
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

// Cell colours. Every one is the same length, so a column whose cells all carry
// one stays aligned in tabwriter, which counts the escape codes as text.
const (
	cellPlain  = "39" // the terminal's own colour
	cellBad    = "31"
	cellWarn   = "33"
	certTrue   = "True"
	certFalse  = "False"
	healthy    = "Healthy"
	synced     = "Synced"
	inProgress = "Progressing"
)

// statusPainter colours table cells, or leaves them be without a terminal.
type statusPainter bool

func (p statusPainter) paint(colour, text string) string {
	if !p {
		return text
	}
	return "\033[" + colour + "m" + text + "\033[0m"
}

// painted is text in red when bad, else plain.
func (p statusPainter) painted(text string, bad bool) string {
	if bad {
		return p.paint(cellBad, text)
	}
	return p.paint(cellPlain, text)
}

func renderClusterStatus(report ClusterStatusReport, now time.Time, colour bool) string {
	var w strings.Builder
	p := statusPainter(colour)

	fmt.Fprintf(&w, "Kubeconfig: %s\n", report.Kubeconfig)

	ready := 0
	for _, node := range report.Nodes {
		if node.Ready {
			ready++
		}
	}
	fmt.Fprintf(&w, "\nNodes: %d of %d Ready\n", ready, len(report.Nodes))
	writeTable(&w, []string{columnName, p.paint(cellPlain, "STATUS"), "ROLES", "VERSION"}, len(report.Nodes), func(i int) []string {
		node := report.Nodes[i]
		status := "NotReady"
		if node.Ready {
			status = "Ready"
		}
		roles := strings.Join(node.Roles, ",")
		if roles == "" {
			roles = "<none>"
		}
		return []string{node.Name, p.painted(status, !node.Ready), roles, node.Version}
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
		// Apps come from every namespace, so two can share a name.
		header := []string{"NAMESPACE", columnName, p.paint(cellPlain, "SYNC"), p.paint(cellPlain, "HEALTH")}
		writeTable(&w, header, len(report.Apps), func(i int) []string {
			app := report.Apps[i]
			health := p.painted(app.Health, app.Health != healthy)
			if app.Health == inProgress {
				health = p.paint(cellWarn, app.Health)
			}
			return []string{app.Namespace, app.Name, p.painted(app.Sync, app.Sync != synced), health}
		})
	}

	if len(report.Certificates) == 0 {
		fmt.Fprintln(&w, "\nCertificates: none found")
		return w.String()
	}
	readyCerts, overdue := 0, 0
	for _, cert := range report.Certificates {
		if cert.Ready {
			readyCerts++
		}
		if cert.RenewalOverdue {
			overdue++
		}
	}
	summary := fmt.Sprintf("Certificates: %d of %d Ready", readyCerts, len(report.Certificates))
	if overdue > 0 {
		summary += fmt.Sprintf(", %d past their renewal time", overdue)
	}
	fmt.Fprintln(&w, "\n"+summary)
	header := []string{"NAMESPACE", columnName, p.paint(cellPlain, "READY"), p.paint(cellPlain, "EXPIRES"), "DETAIL"}
	writeTable(&w, header, len(report.Certificates),
		func(i int) []string {
			cert := report.Certificates[i]
			readyText := certFalse
			if cert.Ready {
				readyText = certTrue
			}
			expires := formatExpiry(cert.NotAfter, now)
			detail := cert.Detail
			switch {
			case cert.NotAfter != nil && cert.NotAfter.Before(now):
				expires = p.paint(cellBad, expires)
			case cert.RenewalOverdue:
				expires = p.paint(cellWarn, expires)
				if detail == "" {
					detail = "not renewed on time: check cert-manager's logs"
				}
			default:
				expires = p.paint(cellPlain, expires)
			}
			return []string{cert.Namespace, cert.Name, p.painted(readyText, !cert.Ready), expires, detail}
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

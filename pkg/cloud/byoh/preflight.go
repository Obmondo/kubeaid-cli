// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package byoh

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"text/template"

	"github.com/Obmondo/kubeaid-cli/pkg/config"
)

//go:embed templates/preflight.sh.tmpl
var preflightScriptTemplate string

var preflightScript = template.Must(template.New("preflight.sh").Parse(preflightScriptTemplate))

// preflightParams fills templates/preflight.sh.tmpl.
type preflightParams struct {
	OSVersion string
	Arch      string
	// NodeIP is the host's privateAddress, if any.
	NodeIP string
	// URLs the host must reach : the cluster running Cluster API (for the agent) and, when BYOH
	// installs Kubernetes, the bundle registry.
	APIServer        string
	BundleRegistry   string
	ControlPlaneVIP  string
	CheckVIPIsUnused bool
}

// CheckHosts verifies every host before anything is created on it, the way the KubeOne provider
// checks its servers : SSH works, the OS and architecture match general.yaml, cgroup v2 is in use,
// host names are valid and unique, the host reaches the cluster its agent will talk to and the
// bundle registry, and (before the cluster exists) nothing answers on the control-plane virtual
// IP. Every problem on every host is reported at once.
func (b *BYOH) CheckHosts(ctx context.Context, apiServer string, checkVIPIsUnused bool) error {
	byohConfig := config.ParsedGeneralConfig.Cloud.BYOH
	if byohConfig == nil {
		return errors.New("cloud.byoh is not set in general.yaml")
	}

	bundleRegistry := ""
	if byohConfig.InstallsKubernetes() {
		bundleRegistry = registryURL(byohConfig.BundleRegistry)
	}

	// problem -> the hosts reporting it, so a shared problem (like the virtual IP being taken)
	// shows once.
	reportedBy := map[string][]string{}
	var problems []string
	hostNames := map[string]string{} // normalized host name -> address
	for _, h := range hosts(byohConfig) {
		hostProblems, hostName := b.checkHost(ctx, h, preflightParams{
			OSVersion:        byohConfig.OS.Version,
			Arch:             byohConfig.OS.Arch,
			NodeIP:           h.privateAddress,
			APIServer:        apiServer,
			BundleRegistry:   bundleRegistry,
			ControlPlaneVIP:  byohConfig.ControlPlane.Endpoint.Host,
			CheckVIPIsUnused: checkVIPIsUnused,
		})
		for _, p := range hostProblems {
			reportedBy[p] = append(reportedBy[p], h.address)
		}
		if hostName == "" {
			continue
		}
		if other, ok := hostNames[hostName]; ok {
			problems = append(problems, fmt.Sprintf(
				"%s and %s both have the host name %q : BYOH names ByoHosts and Nodes after it, so it must be unique",
				other, h.address, hostName))
		}
		hostNames[hostName] = h.address
	}

	for problem, addresses := range reportedBy {
		problems = append(problems, fmt.Sprintf("%s : %s", strings.Join(addresses, ", "), problem))
	}

	if len(problems) > 0 {
		sort.Strings(problems)
		return fmt.Errorf("the BYOH hosts aren't ready:\n  %s", strings.Join(problems, "\n  "))
	}
	return nil
}

// checkHost returns the host's problems and its normalized host name (empty when unknown).
func (b *BYOH) checkHost(ctx context.Context, h host, params preflightParams) ([]string, string) {
	sess, err := b.dial(ctx, h)
	if err != nil {
		return []string{err.Error()}, ""
	}
	defer sess.Close()

	var problems []string
	hostName := ""
	rawHostName, err := sess.run("hostname")
	switch {
	case err != nil:
		problems = append(problems, "reading the host name: "+err.Error())
	default:
		if hostName, err = normalizeHostName(rawHostName); err != nil {
			problems = append(problems, err.Error())
		}
	}

	var script strings.Builder
	if err := preflightScript.Execute(&script, params); err != nil {
		return append(problems, "rendering the checks: "+err.Error()), hostName
	}
	// The script prints one "PROBLEM: ..." line per failed check and always exits 0.
	output, err := sess.runScript(script.String())
	if err != nil {
		return append(problems, "running the checks: "+err.Error()+"\n"+output), hostName
	}
	for _, line := range strings.Split(output, "\n") {
		if p, ok := strings.CutPrefix(strings.TrimSpace(line), "PROBLEM: "); ok {
			problems = append(problems, p)
		}
	}
	return problems, hostName
}

// registryURL is the /v2/ endpoint of the registry part of an image repository like
// quay.io/platform9.
func registryURL(repository string) string {
	registry, _, _ := strings.Cut(repository, "/")
	return (&url.URL{Scheme: "https", Host: registry, Path: "/v2/"}).String()
}

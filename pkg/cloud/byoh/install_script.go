// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package byoh

import (
	"bytes"
	_ "embed"
	"encoding/base64"
	"fmt"
	"text/template"

	"github.com/Obmondo/kubeaid-cli/pkg/constants"
)

//go:embed templates/install-agent.sh.tmpl
var installAgentScriptTemplate string

// dpkgLockTimeoutSeconds is how long apt waits for the dpkg lock on a host. unattended-upgrades
// holds it for minutes after a host boots, and a big upgrade can take a while.
const dpkgLockTimeoutSeconds = 600

var installAgentScript = template.Must(template.New("install-agent.sh").Parse(installAgentScriptTemplate))

// installAgentParams fills templates/install-agent.sh.tmpl.
type installAgentParams struct {
	OSVersion string
	Arch      string

	Namespace string
	// Labels for the ByoHost, as comma-separated key=value pairs.
	Labels string
	// NodeIP pins kubelet's --node-ip. Empty leaves kubelet's default.
	NodeIP                    string
	APIServer                 string
	BootstrapKubeconfigBase64 string

	AgentBundle   string
	ImgpkgVersion string
	ImgpkgSHA256  string

	DpkgLockTimeoutSeconds int
}

func newInstallAgentParams(
	osVersion, arch, namespace string, h host, apiServer, agentBundle string, bootstrapKubeconfig []byte,
) installAgentParams {
	return installAgentParams{
		OSVersion:                 osVersion,
		Arch:                      arch,
		Namespace:                 namespace,
		Labels:                    fmt.Sprintf("%s=%s", constants.BYOHPoolLabel, h.pool),
		NodeIP:                    h.privateAddress,
		APIServer:                 apiServer,
		BootstrapKubeconfigBase64: base64.StdEncoding.EncodeToString(bootstrapKubeconfig),
		AgentBundle:               agentBundle,
		ImgpkgVersion:             constants.BYOHImgpkgVersion,
		ImgpkgSHA256:              constants.BYOHImgpkgSHA256,
		DpkgLockTimeoutSeconds:    dpkgLockTimeoutSeconds,
	}
}

func renderInstallAgentScript(params installAgentParams) (string, error) {
	var script bytes.Buffer
	if err := installAgentScript.Execute(&script, params); err != nil {
		return "", fmt.Errorf("rendering the BYOH agent install script: %w", err)
	}
	return script.String(), nil
}

// maxScriptOutput is how much of a script's output is kept for error messages: the tail is
// where apt and dpkg put the reason they failed.
const maxScriptOutput = 16 << 10

// limitedBuffer keeps the last `limit` bytes written to it.
type limitedBuffer struct {
	buf   []byte
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.limit {
		b.buf = b.buf[len(b.buf)-b.limit:]
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	return string(b.buf)
}

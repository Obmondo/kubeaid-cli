// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Obmondo/kubeaid-cli/pkg/config"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/templates"
)

// TestKubeAidAgentValuesTemplate pins the rendered values-kubeaid-agent.yaml: keys only. The
// template's explanation is a template comment, so it must leave no # line, no blank line and no
// joined lines behind.
func TestKubeAidAgentValuesTemplate(t *testing.T) {
	const expected = `---
appConfig:
  kubeaidConfig:
    clusterName: demo-cluster
kubeaid-security-exporter:
  enabled: %t
`

	for _, vulnerabilityScanning := range []bool{true, false} {
		t.Run(fmt.Sprintf("vulnerabilityScanning=%t", vulnerabilityScanning), func(t *testing.T) {
			tv := &TemplateValues{
				ClusterConfig: config.ClusterConfig{
					Name:     "demo-cluster",
					Security: config.SecurityConfig{VulnerabilityScanning: vulnerabilityScanning},
				},
			}

			rendered := templates.ParseAndExecuteTemplate(context.Background(), &KubeaidConfigFileTemplates,
				"templates/argocd-apps/values-kubeaid-agent.yaml.tmpl", tv)
			assert.Equal(t, fmt.Sprintf(expected, vulnerabilityScanning), string(rendered))
		})
	}
}

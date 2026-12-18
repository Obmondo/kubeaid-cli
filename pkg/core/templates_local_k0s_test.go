// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Obmondo/clusteraid/pkg/config"
	"github.com/Obmondo/clusteraid/pkg/constants"
	"github.com/Obmondo/clusteraid/pkg/globals"
)

// K3s brings a StorageClass, k0s doesn't : a Local k0s cluster gets the LocalPV provisioner's, as
// the default one.
func TestLocalK0sTemplates(t *testing.T) {
	// Mutates globals — sequential only.
	origConfig, origProvider := config.ParsedGeneralConfig, globals.CloudProviderName
	t.Cleanup(func() { config.ParsedGeneralConfig, globals.CloudProviderName = origConfig, origProvider })
	globals.CloudProviderName = constants.CloudProviderLocal

	config.ParsedGeneralConfig = &config.GeneralConfig{}
	config.ParsedGeneralConfig.Cloud.Local = &config.LocalConfig{Distribution: constants.LocalDistributionK3d}
	assert.NotContains(t, appendCloudProviderNonSecretTemplateNames(nil), constants.LocalPVProvisionerTemplateNames[0])

	config.ParsedGeneralConfig.Cloud.Local.Distribution = constants.LocalDistributionK0s
	assert.Subset(t, appendCloudProviderNonSecretTemplateNames(nil), constants.LocalPVProvisionerTemplateNames)

	const values = "templates/argocd-apps/values-localpv-provisioner.yaml.tmpl"
	assert.Contains(t, renderEmbeddedTemplate(t, values, TemplateValues{LocalK0s: true}), "isDefaultClass: true")
	assert.Equal(t, "---\n", renderEmbeddedTemplate(t, values, TemplateValues{}), "BYOH and bare metal keep the chart's default")
}

// Local has no Cilium or Cluster API, but keeps the security Apps general.yaml turns on.
func TestLocalTemplatesKeepTheSecurityApps(t *testing.T) {
	// Mutates globals — sequential only.
	origConfig, origProvider := config.ParsedGeneralConfig, globals.CloudProviderName
	t.Cleanup(func() { config.ParsedGeneralConfig, globals.CloudProviderName = origConfig, origProvider })
	globals.CloudProviderName = constants.CloudProviderLocal
	config.ParsedGeneralConfig = &config.GeneralConfig{}
	config.ParsedGeneralConfig.Cluster.Security = config.SecurityConfig{VulnerabilityScanning: true, RuntimeDetection: true}

	for _, distribution := range []string{constants.LocalDistributionK3d, constants.LocalDistributionK0s} {
		config.ParsedGeneralConfig.Cloud.Local = &config.LocalConfig{Distribution: distribution}
		names := getEmbeddedNonSecretTemplateNames()
		assert.Subset(t, names, constants.VulnerabilityScanningTemplateNames, distribution)
		assert.Subset(t, names, constants.RuntimeDetectionTemplateNames, distribution)
		for _, name := range constants.CommonCloudSpecificNonSecretTemplateNames {
			assert.NotContains(t, names, name, distribution)
		}
	}
}

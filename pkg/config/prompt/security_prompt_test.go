// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package prompt

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Obmondo/kubeaid-cli/pkg/constants"
)

func TestCollectSecurityIfNeeded_LocalIsNotAsked(t *testing.T) {
	restore := runSecurityFormFn
	t.Cleanup(func() { runSecurityFormFn = restore })
	runSecurityFormFn = func(*PromptedConfig) error { return errors.New("Local must not be asked") }

	s := &promptSession{cfg: &PromptedConfig{CloudProvider: constants.CloudProviderLocal}, state: &promptState{}}
	require.NoError(t, s.collectSecurityIfNeeded())
	assert.False(t, *s.cfg.VulnerabilityScanning, "off on a laptop")
	assert.False(t, *s.cfg.RuntimeDetection)
	assert.True(t, s.state.Security)

	on := true
	s = &promptSession{
		cfg:   &PromptedConfig{CloudProvider: constants.CloudProviderLocal, VulnerabilityScanning: &on},
		state: &promptState{},
	}
	require.NoError(t, s.collectSecurityIfNeeded())
	assert.True(t, *s.cfg.VulnerabilityScanning, "what general.yaml turned on stays on")
}

func TestCollectBasicsIfNeeded_NewProviderStartsFromItsSecurityDefaults(t *testing.T) {
	restore := runBasicsFormFn
	t.Cleanup(func() { runBasicsFormFn = restore })

	on := true
	pick := func(provider string) *promptSession {
		runBasicsFormFn = func(cfg *PromptedConfig, _ bool) error {
			cfg.CloudProvider = provider
			return nil
		}
		return &promptSession{
			cfg: &PromptedConfig{
				CloudProvider: constants.CloudProviderHetzner, ClusterName: "demo",
				VulnerabilityScanning: &on, RuntimeDetection: &on,
			},
			state: &promptState{},
		}
	}

	// After "Looks good? No", Hetzner with both on becomes Local, which isn't asked.
	s := pick(constants.CloudProviderLocal)
	require.NoError(t, s.collectBasicsIfNeeded())
	assert.Nil(t, s.cfg.VulnerabilityScanning)
	assert.Nil(t, s.cfg.RuntimeDetection)

	s = pick(constants.CloudProviderHetzner)
	require.NoError(t, s.collectBasicsIfNeeded())
	assert.True(t, *s.cfg.VulnerabilityScanning, "the same provider keeps its answers")
}

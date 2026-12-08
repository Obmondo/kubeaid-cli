// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package validate

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Obmondo/kubeaid-cli/pkg/config"
)

// k3d puts lanAddress in the kubeconfig URL without brackets, so IPv6 breaks it.
func TestLocalLANAddressValidation(t *testing.T) {
	validator, err := newValidator()
	require.NoError(t, err)
	validate := func(lanAddress string) error {
		return validator.Struct(config.CloudConfig{Local: &config.LocalConfig{LANAddress: lanAddress}})
	}

	for _, lanAddress := range []string{"", "192.168.1.251", "kubeaid", "kubeaid.lan"} {
		assert.NoError(t, validate(lanAddress), lanAddress)
	}
	for _, lanAddress := range []string{
		"fd00::12", "192.168.1.251:6443", "https://kubeaid.lan", "kube aid",
		"192.168.1.300", "192.168.1", "1.2.3.4.5",
		"127.0.0.1", "127.0.1.1", "0.0.0.0", "localhost",
	} {
		assert.Error(t, validate(lanAddress), lanAddress)
	}
}

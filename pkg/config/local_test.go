// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package config_test

import (
	"testing"

	validatorV10 "github.com/go-playground/validator/v10"
	"github.com/stretchr/testify/assert"

	"github.com/Obmondo/kubeaid-cli/pkg/config"
)

// k3d puts lanAddress in the kubeconfig URL without brackets, so IPv6 breaks it.
func TestLocalLANAddressValidation(t *testing.T) {
	validator := validatorV10.New(validatorV10.WithRequiredStructEnabled())
	validate := func(lanAddress string) error {
		return validator.Struct(config.CloudConfig{Local: &config.LocalConfig{LANAddress: lanAddress}})
	}

	for _, lanAddress := range []string{"", "192.168.1.251", "kubeaid.lan"} {
		assert.NoError(t, validate(lanAddress), lanAddress)
	}
	for _, lanAddress := range []string{"fd00::12", "192.168.1.251:6443", "https://kubeaid.lan", "kube aid"} {
		assert.Error(t, validate(lanAddress), lanAddress)
	}
}

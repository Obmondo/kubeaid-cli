// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

// Package configvalidate runs the struct-tag validation declared on
// pkg/config's schema.
//
// Kept out of pkg/config so that package stays at its own dependency
// weight: a caller that only needs the types pays nothing for
// go-playground/validator, and one that wants validation opts into ~20
// extra packages by importing this.
//
// Split out of pkg/config/parser so it can be reached without that
// package's parsing machinery — obmondo-api-go renders this config
// server-side and must be able to reject bad output before serving it,
// which previously meant importing a ~1180-package graph.
package validate

import (
	"fmt"
	"net"
	"strings"

	validatorV10 "github.com/go-playground/validator/v10"
	goNonStandardValidators "github.com/go-playground/validator/v10/non-standard/validators"

	"github.com/Obmondo/kubeaid-cli/pkg/config"
)

// StructTags validates generalConfig and secretsConfig against the
// validate: tags declared on them.
//
// This is schema validation only — it does not apply defaults, parse URLs,
// read SSH keys or reach the network, all of which pkg/config/parser does
// around it. Callers holding a freshly unmarshalled config should apply
// defaults first, or fields carrying both a default and notblank will fail.
func StructTags(generalConfig *config.GeneralConfig, secretsConfig *config.SecretsConfig) error {
	validator, err := newValidator()
	if err != nil {
		return err
	}
	if err := validator.Struct(generalConfig); err != nil {
		return fmt.Errorf("struct validation failed for general config: %w", err)
	}
	if err := validator.Struct(secretsConfig); err != nil {
		return fmt.Errorf("struct validation failed for secrets config: %w", err)
	}
	return nil
}

// newValidator knows the custom tags used in pkg/config.
func newValidator() (*validatorV10.Validate, error) {
	validator := validatorV10.New(validatorV10.WithRequiredStructEnabled())
	if err := validator.RegisterValidation("notblank", goNonStandardValidators.NotBlank); err != nil {
		return nil, fmt.Errorf("failed registering notblank validator: %w", err)
	}
	if err := validator.RegisterValidation("lan_address", func(field validatorV10.FieldLevel) bool {
		return LANAddress(field.Field().String()) == nil
	}); err != nil {
		return nil, fmt.Errorf("failed registering lan_address validator: %w", err)
	}
	return validator, nil
}

// LANAddress rejects 192.168.1.300 and the like, which hostname_rfc1123 would accept.
func LANAddress(address string) error {
	if ip := net.ParseIP(address); strings.EqualFold(address, "localhost") || ip != nil && (ip.IsLoopback() || ip.IsUnspecified()) {
		return fmt.Errorf("%q only works on this machine: give the address other machines reach it on, or leave lanAddress empty", address)
	}
	if strings.Trim(address, "0123456789.") == "" {
		if ip := net.ParseIP(address); ip == nil || ip.To4() == nil {
			return fmt.Errorf("%q isn't a valid IPv4 address", address)
		}
		return nil
	}
	if err := validatorV10.New().Var(address, "hostname_rfc1123"); err != nil {
		return fmt.Errorf("%q isn't an IPv4 address or a hostname", address)
	}
	return nil
}

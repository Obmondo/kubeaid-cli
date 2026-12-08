// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Obmondo/kubeaid-cli/pkg/constants"
	"github.com/Obmondo/kubeaid-cli/pkg/globals"
)

// Recover restores from the disaster-recovery backups kubeaid-cli sets up only on AWS and
// Azure. Every other provider stops with a report naming it, before anything is downloaded or
// bootstrapped; AWS and Azure get past that, to the check for the backups' config.
func TestRecoverClusterStopsWithoutDisasterRecoveryBackups(t *testing.T) {
	testCases := []struct {
		provider   string
		wantReport string
	}{
		{provider: constants.CloudProviderHetzner, wantReport: "hetzner"},
		{provider: constants.CloudProviderBareMetal, wantReport: "bare-metal"},
		{provider: constants.CloudProviderLocal, wantReport: "local"},
		{provider: constants.CloudProviderAWS, wantReport: "disasterRecovery"},
		{provider: constants.CloudProviderAzure, wantReport: "disasterRecovery"},
	}
	for _, tc := range testCases {
		t.Run(tc.provider, func(t *testing.T) {
			messages := setUpPivotTest(t)
			origProvider := globals.CloudProviderName
			t.Cleanup(func() { globals.CloudProviderName = origProvider })
			globals.CloudProviderName = tc.provider

			report := runStopping(t, messages, func() {
				RecoverCluster(context.Background(), "mgmt-acme", false)
			})

			assert.Contains(t, report, tc.wantReport)
		})
	}
}

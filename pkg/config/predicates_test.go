// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Obmondo/clusteraid/pkg/constants"
)

// A leftover cloud.local block doesn't make another provider's cluster k0s: the parser picks the
// other provider, so bootstrap and delete must not take the k0s path.
func TestLocalK0sEnabledOnlyForLocal(t *testing.T) {
	orig := ParsedGeneralConfig
	t.Cleanup(func() { ParsedGeneralConfig = orig })

	ParsedGeneralConfig = &GeneralConfig{}
	ParsedGeneralConfig.Cloud.Local = &LocalConfig{Distribution: constants.LocalDistributionK0s}
	assert.True(t, LocalK0sEnabled())

	ParsedGeneralConfig.Cloud.AWS = &AWSConfig{}
	assert.False(t, LocalK0sEnabled(), "the AWS block wins")
}

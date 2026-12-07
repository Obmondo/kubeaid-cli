// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"testing"

	"github.com/creasty/defaults"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A node group without labels or taints in general.yaml used to fail to load : the labels default
// was a list for a map field.
func TestNodeGroupDefaultsWithoutLabelsOrTaints(t *testing.T) {
	nodeGroup := &NodeGroup{Name: "workers"}
	require.NoError(t, defaults.Set(nodeGroup))

	assert.NotNil(t, nodeGroup.Labels)
	assert.Empty(t, nodeGroup.Labels)
	assert.Empty(t, nodeGroup.Taints)
}

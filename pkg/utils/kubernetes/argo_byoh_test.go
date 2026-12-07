// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Obmondo/kubeaid-cli/pkg/constants"
	"github.com/Obmondo/kubeaid-cli/pkg/globals"
)

// A BYOH cluster that wasn't moved keeps Cluster API on the management cluster, so the sync-all
// pass on the main cluster must leave the Cluster API Apps alone. Once moved, or for any other
// provider, they're synced as before.
func TestSkipOnMainCluster(t *testing.T) {
	original := globals.CloudProviderName
	t.Cleanup(func() { globals.CloudProviderName = original })
	ctx := context.Background()

	// No main cluster kubeconfig here, so clusterctl move counts as not executed.
	globals.CloudProviderName = constants.CloudProviderBYOH
	assert.True(t, skipOnMainCluster(ctx, constants.ArgoCDAppCapiCluster))
	assert.True(t, skipOnMainCluster(ctx, constants.ArgoCDAppClusterAPIOperator))
	assert.False(t, skipOnMainCluster(ctx, "cilium"))

	globals.CloudProviderName = constants.CloudProviderHetzner
	assert.False(t, skipOnMainCluster(ctx, constants.ArgoCDAppCapiCluster))
	assert.False(t, skipOnMainCluster(ctx, constants.ArgoCDAppClusterAPIOperator))
}

// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

// Package byoh implements the experimental Platform9 BYOH (Cluster API Provider Bring Your Own
// Host) cloud provider. The hosts already exist: kubeaid-cli installs the BYOH agent on each of
// them over SSH, and Cluster API takes it from there.
package byoh

import (
	"context"
	"errors"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/Obmondo/kubeaid-cli/pkg/cloud"
)

var errNoBYOHConfig = errors.New("cloud.byoh is not set in general.yaml")

// ErrUnsupported is returned by the CloudProvider methods BYOH has no use for : hosts have no VM
// type, and disaster recovery isn't implemented for BYOH.
var ErrUnsupported = errors.New("not supported for the BYOH cloud provider")

type BYOH struct {
	dial dialFunc // Replaced in tests.
}

var _ cloud.CloudProvider = (*BYOH)(nil)

func NewBYOHCloudProvider() cloud.CloudProvider {
	return &BYOH{dial: dialSSH}
}

func (*BYOH) GetVMSpecs(context.Context, string) (*cloud.VMSpec, error) {
	return nil, ErrUnsupported
}

func (*BYOH) SetupDisasterRecovery(context.Context) error {
	return ErrUnsupported
}

// UpdateCapiClusterValuesFile has nothing to do : a BYOH host has no machine image to swap, and
// the Kubernetes version bump (the only change `cluster upgrade` makes) is provider independent.
func (*BYOH) UpdateCapiClusterValuesFile(context.Context, string, any) error {
	return nil
}

// UpdateMachineTemplate has nothing to do : ByoMachineTemplates carry no image or version. The
// Kubernetes version lives on the KubeadmControlPlane and MachineDeployments, and BYOH installs the
// matching bundle on each host it replaces.
func (*BYOH) UpdateMachineTemplate(context.Context, client.Client, string, any) error {
	return nil
}

// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package byoh

import (
	"errors"
	"fmt"
	"strings"

	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/Obmondo/kubeaid-cli/pkg/config"
	"github.com/Obmondo/kubeaid-cli/pkg/constants"
)

// Target is the cluster that runs Cluster API for the workload cluster, as the BYOH agents see
// it : the K3D management cluster before clusterctl move, the workload cluster itself after.
type Target struct {
	// Client for the target cluster.
	Client client.Client
	// RestConfig of the target cluster, for its CA certificate.
	RestConfig *rest.Config
	// Namespace the workload cluster's Cluster API objects live in.
	Namespace string
	// APIServer is the URL the hosts reach the target cluster's Kubernetes API on.
	APIServer string
}

func (t Target) validate() error {
	switch {
	case t.Client == nil:
		return errors.New("no client for the cluster running Cluster API")
	case t.RestConfig == nil || len(t.RestConfig.CAData) == 0:
		return errors.New("the kubeconfig of the cluster running Cluster API has no inline CA certificate")
	case t.APIServer == "":
		return errors.New("no API server address for the hosts to reach the cluster running Cluster API")
	}
	return nil
}

// ManagementAPIServer is where the hosts reach the K3D management cluster : this machine, at the
// port K3D publishes the API on.
func ManagementAPIServer(byohConfig *config.BYOHConfig) string {
	return fmt.Sprintf("https://%s:%d",
		byohConfig.ManagementCluster.APIServerHost, byohConfig.ManagementCluster.APIServerPort)
}

// WorkloadAPIServer is where the hosts reach the workload cluster : the kube-vip virtual IP.
func WorkloadAPIServer(byohConfig *config.BYOHConfig) string {
	return fmt.Sprintf("https://%s:%d",
		byohConfig.ControlPlane.Endpoint.Host, byohConfig.ControlPlane.Endpoint.Port)
}

// AgentBundle is the agent package the hosts get : general.yaml's override, or the version the
// BYOH controller is pinned to.
func AgentBundle(byohConfig *config.BYOHConfig) string {
	if byohConfig.AgentBundle != "" {
		return byohConfig.AgentBundle
	}
	return fmt.Sprintf("%s:%s@%s",
		constants.BYOHAgentBundleRepo, constants.BYOHVersion, constants.BYOHAgentBundleDigest)
}

// AgentVersion is the agent version the hosts must run : the tag of AgentBundle.
func AgentVersion(byohConfig *config.BYOHConfig) string {
	bundle, _, _ := strings.Cut(AgentBundle(byohConfig), "@")
	for i := len(bundle) - 1; i >= 0; i-- {
		switch bundle[i] {
		case ':':
			return bundle[i+1:]
		case '/':
			return ""
		}
	}
	return ""
}

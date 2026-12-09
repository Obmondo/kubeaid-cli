# BYOH bare metal

`cloud.byoh` builds a cluster on Ubuntu hosts you already have, with Cluster API and Platform9's
[Cluster API Provider BYOH](https://github.com/platform9/cluster-api-provider-bringyourownhost). It
covers what the [KubeOne bare-metal provider](./bare-metal-provisioning.md) does (bootstrap,
upgrade, adding and removing hosts, kubelet tuning, host checks) on Cluster API, and like the other
Cluster API providers the cluster ends up managing itself.

> **Experimental.** BYOH pins a Platform9 `main` build, not a tagged release, and its config may
> still change. Don't use it for production clusters yet.

## How it works

1. **Host checks.** `kubeaid-cli cluster bootstrap` first SSHes into every host as root and checks
   the Ubuntu release and architecture, cgroup v2, unique host names, `privateAddress`, that the
   hosts reach the bundle registry, and that nothing answers on the control-plane virtual IP. Every
   problem on every host is reported at once.
2. **Management cluster.** It creates the K3D management cluster and publishes its Kubernetes API on
   `managementCluster.apiServerHost:apiServerPort` (default port `6550`) for the hosts : only on that
   address when it's one of this machine's, on every address otherwise (a DNS name, or NAT). ArgoCD
   installs the BYOH controller (KubeAid's `capi-cluster` chart vendors it, in `byoh-system`) and
   the cluster's Cluster API objects.
3. **Onboarding.** For every host, kubeaid-cli creates a `BootstrapKubeconfig` for the host's name
   and installs Platform9's agent package with it. The agent registers the host as a `ByoHost`
   labelled `kubeaid.io/byoh-pool: <pool>` : `control-plane`, or the node group's name. Hosts whose
   agent already talks to this cluster are skipped, and ones talking to another cluster with no node
   running are rehomed, even when that cluster is gone and the agent keeps exiting. A host that runs a Kubernetes node without the agent (another cluster's, or a
   typo in `general.yaml`) is refused before anything is installed on it.
4. **Provisioning.** Cluster API claims hosts from each pool. BYOH installs Kubernetes on them from
   Platform9's bundles and runs kubeadm; kube-vip holds the control-plane endpoint as a virtual IP;
   the first control-plane host installs Cilium.
5. **Pivot.** kubeaid-cli brings every agent to the controller's version, runs `clusterctl move`, then
   rehomes every agent to the new cluster (`byohctl rehome`, on its virtual IP) : each host keeps its
   name and node, nothing is reinstalled. From then on the cluster manages itself, and the K3D
   management cluster can be deleted (`kubeaid-cli cluster delete management`).

`--skip-clusterctl-move` keeps Cluster API on the K3D management cluster instead. The hosts' agents
then keep talking to it, so this machine has to stay up and reachable from the hosts.

## Requirements

- Ubuntu 22.04, 24.04 or 26.04 hosts, amd64, with cgroup v2, reachable over SSH as root from this
  machine. For 26.04, Platform9 hasn't published Kubernetes bundles yet; until it does, point
  `cloud.byoh.bundleRegistry` at a registry with bundles you built.
- Unique host names : BYOH names ByoHosts, Nodes and the host's certificate identity after them.
- The hosts reach this machine on the management API port, and the internet (apt, quay.io, GitHub).
- A free IP on the hosts' subnet, outside any DHCP range, for the control-plane virtual IP.
- `cluster.k8sVersion` must be a version Platform9 publishes a bundle for, for your Ubuntu release
  (see [Kubernetes version support](../reference/kubernetes-version-support.md)).

## Example

```yaml
cloud:
  byoh:
    ssh:
      port: 22
      useSSHAgent: true
    managementCluster:
      apiServerHost: 10.97.0.1     # this machine, as the hosts see it
    os:
      version: "24.04"
    kubelet:                       # optional, like cloud.bare-metal.kubelet
      maxPods: 150
      systemReserved: {cpu: 100m, memory: 512Mi}
    controlPlane:
      endpoint:
        host: 10.97.0.250          # kube-vip virtual IP
        port: 6443
      replicas: 1                  # optional : the second host is a spare (see Upgrades)
      hosts:
        - address: 10.97.0.11
        - address: 10.97.0.12
    nodeGroups:
      - name: workers
        labels:
          node-role.kubernetes.io/workers: ""
        hosts:
          - address: 203.0.113.21          # SSH address
            privateAddress: 10.97.0.21     # node IP, for hosts with several networks
```

Every field is described in the [config reference](../reference/config-reference.md).

## Day 2

### Upgrades

Bump `cluster.k8sVersion` in `general.yaml` (to a version with a Platform9 bundle) and run
`kubeaid-cli cluster upgrade`. It brings the agents to the controller's version, pushes the new
version to `values-capi-cluster.yaml` (through the PR workflow unless `--skip-pr-workflow`) and rolls
it out. BYOH replaces each node, one host at a time : it resets the host and installs the new
version's bundle on it.

The control plane is upgraded first; the node groups follow one at a time once it's done (a kubelet
mustn't be newer than its API server), and `cluster upgrade` waits for each.

The control plane runs etcd, so it needs an odd number of nodes (1, 3, 5) : `replicas` defaults to
the number of hosts, so set it when you add a spare host. A control plane of 3 or more nodes is
replaced in place. A smaller one is replaced by adding the new
node first, so it needs a spare host : list one more host under `controlPlane.hosts` than
`controlPlane.replicas`. `cluster upgrade` refuses to start without one.

A node group is replaced in place, one host at a time, unless it has a spare host too (more `hosts`
than `replicas`) : then each new node is added before an old one goes. In place, the workloads on the
node being replaced are rescheduled on the group's other nodes; a group of one node is down until
its replacement joins, ArgoCD included if it runs there. Cluster API and the BYOH controller run on
the control plane, so the rollout always finishes.

### Adding and removing hosts, kubelet tuning

Edit `general.yaml` and run `kubeaid-cli cluster sync`. It shows the hosts it will add and remove and
asks once (`--yes` skips the question), then :

- onboards the new hosts and raises the replica counts (by default one node per host);
- for a removed host, deletes exactly its node (Cluster API would otherwise pick any; it marks the
  node once the values PR is merged), waits until BYOH has reset the host, then purges the agent and
  deletes its `ByoHost`. The purge SSHes to the address the agent last reported, with the top-level
  `ssh` settings, and only purges the same host of this cluster (same host name, agent talking to
  this cluster). A host that can't be reached that way (it's dead, or needed its own key or port) is
  still removed from the cluster, with a warning to run `dpkg --purge pf9-byohost-agent` on it by
  hand. One that stays unreachable for about a minute while BYOH should be resetting it is let go
  of unreset : run `kubeadm reset -f` on it too;
- moves a free host to the pool `general.yaml` now lists it in, on its `ByoHost` and in the agent's
  settings (so it stays there when it registers with a new cluster). A host that still runs a node of
  its old pool is refused : remove it, sync, then add it to the new pool;
- deletes the MachineDeployment and templates of a node group taken out of `general.yaml` (ArgoCD
  doesn't prune them : Cluster API owns them), and decommissions its hosts like removed ones;
- applies `kubelet` changes, which replaces every node one host at a time (only the node groups
  whose settings changed; a replica change alone replaces nothing) : the control plane first, then
  one node group at a time, like `cluster upgrade`. It also refuses to push such a change for a
  control plane under 3 nodes without a spare host;
- waits until every rollout has finished before reporting the cluster in sync.

### Deleting the cluster

`kubeaid-cli cluster delete main` moves Cluster API back to the K3D management cluster (create it
first with `kubeaid-cli devenv create` if it's gone) and rehomes the agents to it, then deletes the
cluster. BYOH resets every host and leaves the agent installed, so the hosts can be reused. To take a
host out for good, run `dpkg --purge pf9-byohost-agent` on it.

A host it can't reach, or whose agent it can't rehome, doesn't stop the deletion (hosts without the
agent are skipped too) : its node isn't reset, and `cluster delete` lists it at the end. Run
`kubeadm reset -f` on it once it's reachable.

Not supported for BYOH : `cluster recover` and disaster recovery.

## Troubleshooting

- A host doesn't register : `/var/log/pf9/byoh/byoh-agent.log` on the host. Check that it reaches
  the Kubernetes API its agent talks to.
- A machine stays `Provisioning` : `kubectl -n capi-cluster get byohosts,byomachines` on the cluster
  that runs Cluster API; the BYOH installer and kubeadm logs are in the agent log.
- After the pivot, a ByoMachine has a `MachineRefNotRestored` event : the host's agent didn't record
  its install before the move. See "If a host was moved without the annotations" in BYOH's
  [`docs/byohctl.md`](https://github.com/platform9/cluster-api-provider-bringyourownhost/blob/main/docs/byohctl.md).
- An existing K3D management cluster created before `cloud.byoh` was configured doesn't publish its
  API for the hosts : delete it and bootstrap again.

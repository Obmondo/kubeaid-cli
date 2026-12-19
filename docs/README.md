# ClusterAid documentation

The documentation is grouped by what you are trying to do.

| Folder | Read it when you want to |
|---|---|
| [`setup/`](setup/README.md) | Install the CLI and bring up your first cluster |
| [`operations/`](operations/) | Run a cluster that already exists: add nodes, upgrade, check backups |
| [`reference/`](reference/) | Look up a config key or a supported Kubernetes version |
| [`architecture/`](architecture/) | Understand how the CLI and the clusters it builds are put together |
| [`development/`](development/DEVELOPMENT.md) | Work on the CLI itself: build, release, design specs |

## Setup

- [Setup overview](setup/README.md): the path from install to a running cluster
- [Git and SSH keys](setup/git-ssh-keys.md): the two SSH identities a bootstrap needs, with or without a YubiKey
- [Local K3D cluster](setup/local-k3d.md): try KubeAid on your own machine
- [Local k0s cluster](setup/local-k0s.md): KubeAid on a Linux machine you keep, like a home server
- [Post-bootstrap guide](setup/post-bootstrap.md): what to do right after a VPN cluster comes up
- [Troubleshooting](setup/troubleshooting.md): recovery paths for recurring bootstrap failures

## Operations

- [Add a bare-metal worker](operations/add-bare-metal-worker.md), and the [manual git-only flow](operations/add-bare-metal-worker-manual.md)
- [Upgrade a bare-metal cluster](operations/upgrade-bare-metal.md)
- [Backup status](operations/backup-status.md)
- [Recover from an unfinished clusterctl move](operations/clusterctl-move-recovery.md): when `cluster bootstrap` or `cluster delete main` stops after a move failed partway

## Reference

- [Configuration reference](reference/config-reference.md): every key of `general.yaml` and `secrets.yaml`, generated from the code
- [Kubernetes version support](reference/kubernetes-version-support.md)

## Architecture

- [Architecture](architecture/architecture.md): how the CLI is put together
- [How ClusterAid uses Cluster API](architecture/why-clusteraid-builds-on-cluster-api.md): what ClusterAid owns and what it leaves to Cluster API and `clusterctl`
- [NetBird VPN architecture](architecture/netbird-vpn-architecture.md)
- [Keycloak bootstrap](architecture/keycloak-bootstrap.md)
- [GitHub App login](architecture/github-app-login.md)
- [Hetzner HCloud VPN cluster](architecture/hetzner-hcloud-vpn-cluster.md)
- [Bare-metal provisioning](architecture/bare-metal-provisioning.md)
- [Hetzner bare-metal network surface](architecture/hetzner-bare-metal-network-surface.md)

## Development

- [Development setup](development/DEVELOPMENT.md)
- [Release process](development/release.md)
- [TODO](development/TODO.md)
- [Design specs](development/specs/)
- [Puppet certificate signing](development/puppet-cert-sign.md): Obmondo-internal runbook

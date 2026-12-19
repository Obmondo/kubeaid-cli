<h1 align="center">ClusterAid</h1>

<p align="center">
  <strong>Kubernetes clusters, the GitOps-native way: bootstrap, upgrade, recover, test and delete.</strong><br>
  On AWS, Azure, Hetzner, bare metal, or your own machine.
</p>

<p align="center">
  <a href="https://github.com/Obmondo/clusteraid/actions/workflows/release.yaml"><img src="https://github.com/Obmondo/clusteraid/actions/workflows/release.yaml/badge.svg" alt="Release"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-Apache--2.0-blue.svg" alt="License: Apache-2.0"></a>
  <a href="https://github.com/Obmondo/clusteraid/releases"><img src="https://img.shields.io/github/v/release/Obmondo/clusteraid?sort=semver" alt="Latest Release"></a>
  <a href="https://goreportcard.com/report/github.com/Obmondo/clusteraid"><img src="https://goreportcard.com/badge/github.com/Obmondo/clusteraid" alt="Go Report Card"></a>
  <a href="https://kubeaid.io/docs/clusteraid/architecture"><img src="https://img.shields.io/badge/docs-kubeaid.io-blue" alt="Docs"></a>
</p>

<p align="center">
  <a href="https://github.com/user-attachments/assets/b8f5fe34-6de3-4302-a3a8-958ed89ac78f"><img src="docs/images/clusteraid-local-demo.gif" width="900" alt="clusteraid building a Local cluster: config generate adds the deploy keys with gh, config check passes, cluster bootstrap opens and merges its pull request, and cluster status shows every app Synced and Healthy"></a>
</p>

<p align="center">
  <sub>A Local cluster from start to finish in about 3 minutes, with the waits sped up.
  <a href="https://github.com/user-attachments/assets/b8f5fe34-6de3-4302-a3a8-958ed89ac78f">Watch it as a video</a>, with pause and seek, or
  <a href="docs/setup/local-k3d.md">try it on your machine</a>.</sub>
</p>

ClusterAid operates the full lifecycle of Kubernetes clusters, the GitOps-native way: bootstrap, upgrade,
recover, test and delete, across AWS (self-managed or EKS), Azure (self-managed or AKS), Hetzner, bare metal,
and your own machine. After bootstrap, Argo CD installs what your `kubeaid-config` repository describes.

Every app in the cluster is deployed through GitOps, from a chart repository:
[KubeAid](https://github.com/Obmondo/KubeAid) by default, with Helm charts, monitoring and secure defaults kept
up to date. You don't have to follow every upstream chart change yourself.

## Table of contents

- [Architecture](#architecture)
- [Features](#features)
- [Installation](#installation)
- [Prerequisites](#prerequisites)
- [Quick start](#quick-start)
- [Usage](#usage)
- [Cloud providers](#cloud-providers)
- [Kubernetes version support](#kubernetes-version-support)
- [Configuration](#configuration)
- [Documentation](#documentation)
- [License](#license)

## Architecture

ClusterAid is a single binary, with Helm, K3D, clusterctl, KubeOne and k0sctl built in. It needs Docker to run a local
[K3D](https://k3d.io/) cluster; see [Prerequisites](#prerequisites).

How it creates a cluster depends on where the cluster runs:

- On AWS, Azure and Hetzner it uses Cluster API (CAPA, CAPZ with Crossplane, and CAPH). The CLI starts a
  temporary K3D management cluster, installs Cluster API in it, and creates your cluster. `clusterctl move` then
  moves every Cluster API resource into the new cluster, which manages itself from then on.
  `cluster delete management` removes the K3D cluster.
- On generic bare metal (deprecated), KubeOne installs Kubernetes on your hosts, with no K3D or Cluster API. It
  supports Kubernetes `v1.35` and `v1.36`.
- With the local provider, the K3D cluster is the cluster. With `distribution: k0s` on Linux, k0sctl
  installs k0s on the machine itself instead, with no Docker; see [Local k0s cluster](docs/setup/local-k0s.md).

From there it is GitOps. The CLI renders your `general.yaml` into manifests and commits them to your
`kubeaid-config` repository. They hold only what differs from the chart repository's defaults.
[Argo CD](https://argo-cd.readthedocs.io/) in the cluster installs the apps from there: Cilium, cert-manager,
kube-prometheus, Rook-Ceph, Velero, Sealed Secrets and others.
[`docs/architecture/architecture.md`](docs/architecture/architecture.md) has the details.

## Features

- Bootstrap, upgrade, recover, test and delete clusters.
- `config generate` asks questions and writes `general.yaml` and `secrets.yaml` for any provider.
- AWS, Azure, Hetzner (cloud, bare metal and hybrid) and generic bare metal (deprecated), including managed EKS
  and AKS control planes.
- GitOps native: works with Argo CD, your `kubeaid-config` repository and Sealed Secrets.
- `config check` runs bootstrap's checks (config, Docker, both keys) without creating anything, for a first
  bootstrap and for CI.
- `cluster status` shows the nodes, Argo CD apps, certificates and kubeconfig path of a cluster.
- `backup status` shows the health of CNPG and Velero backups; see
  [`docs/operations/backup-status.md`](docs/operations/backup-status.md).
- `devenv create` starts a local K3D cluster for development.

## Installation

### Shell script (Linux / macOS)

```sh
curl -fsSL https://raw.githubusercontent.com/Obmondo/clusteraid/main/scripts/install.sh | sh
```

It works on `x86_64` and `arm64`, on Linux and macOS. It installs to `/usr/local/bin`, and asks for `sudo` if
it needs it.

### Nix

```sh
nix profile install github:Obmondo/clusteraid
```

### Linux packages

Each [release](https://github.com/Obmondo/clusteraid/releases) also has `.deb`, `.rpm`, `.apk` and Arch Linux
packages.

### From source

You need Go, at the version [`go.mod`](go.mod) names:

```sh
git clone https://github.com/Obmondo/clusteraid.git
cd clusteraid
make build    # writes ./build/clusteraid
```

## Prerequisites

| Tool | What for |
|---|---|
| Docker | Installed and running, on cgroup v2, with about 4 GB of memory for a local cluster. The CLI runs the K3D cluster in it. On bare metal it only builds the monitoring image there, and `--skip-monitoring-setup` skips that |
| kubectl | The commands the CLI prints at the end. The CLI itself doesn't use it |
| cilium-cli | `cluster test` only |

You also need a Git repository for the cluster's configuration, such as a private `kubeaid-config` repository
on GitHub. It can be empty. clusteraid and Argo CD reach it with two deploy keys:

| Key | Used by | Access |
|---|---|---|
| Push key | The CLI, to clone and push the repository | Read and write |
| Argo CD deploy key | Argo CD inside the cluster, to read the repository | Read only |

`config generate` creates both keys. On GitHub it logs in once with a code you enter at github.com/login/device, lets you pick the repository from a
list and adds the keys to it. Elsewhere you add them as deploy keys. Either way bootstrap checks they work before
it creates anything. See [Git and SSH keys](docs/setup/git-ssh-keys.md).

To try it on your own machine first, without a cloud account, follow the
[Local K3D cluster](docs/setup/local-k3d.md) guide.

## Quick start

1. Have a private repository for the cluster's configuration, for example `kubeaid-config`. It can be empty. On
   GitHub, `config generate` can create it with you.

2. Answer the prompt:

   ```sh
   clusteraid config generate
   ```

   It writes `general.yaml` and `secrets.yaml` to `~/.config/clusteraid/<cluster>/configs/` (on macOS,
   `~/Library/Application Support/clusteraid/<cluster>/configs/`). The prompt asks for everything bootstrap
   needs. Edit the files only to change a default.

   > **License notice:** `clusteraid` is Apache-2.0, but the generated
   > configuration defaults `forkURLs.kubeaid` to
   > [`Obmondo/KubeAid`](https://github.com/Obmondo/KubeAid), which is
   > AGPL-3.0. Before bootstrapping, review that repository's license and the
   > licenses of the charts it deploys. To use a different platform source, set
   > `forkURLs.kubeaid.url` and `forkURLs.kubeaid.version` in `general.yaml`
   > to your chosen repository and pinned revision. Your KubeAid and KubeAid
   > Config repositories must be on the same Git server.

3. Not on GitHub: add the two public keys the prompt printed to your repository as deploy keys, the `argocd`
   key with write access off, the `push` key with write access on. [Git and SSH keys](docs/setup/git-ssh-keys.md)
   shows where, and `clusteraid config check` checks the config, Docker and both keys before you bootstrap. On
   GitHub, `config generate` added them already.

4. Bootstrap the cluster:

   ```sh
   clusteraid cluster bootstrap
   ```

   With one saved config, that's all. With several, pass `--cluster-name <cluster>`; the error lists them. For
   a config kept somewhere else, pass `--configs-directory <path>`. The CLI never reads a config from the
   working directory on its own.

   Bootstrap pushes a branch to your `kubeaid-config` repository. On GitHub it opens the pull request and
   merges it. Otherwise, or when GitHub won't merge it (a required review, for example), it waits: open the URL
   it prints, merge the pull request with **Create a merge commit**, then press Enter. The CLI looks for its own
   commit on the default branch, so a squash or rebase merge doesn't count.

5. Use the cluster. Bootstrap ends with the `export KUBECONFIG=...` line for your system. Copy it from there.
   On Linux it looks like this:

   ```sh
   export KUBECONFIG=~/.config/clusteraid/<cluster>/kubeconfigs/main.yaml
   kubectl get nodes
   ```

   For a local cluster the path ends in `kubeconfigs/management/host.yaml` instead. A VPN cluster with a
   managed Keycloak prints its Keycloak and NetBird steps instead; see the
   [post-bootstrap guide](docs/setup/post-bootstrap.md).

   Kubeconfigs, run logs (`<cluster>/logs/`) and the generated K3D config go to the cluster's directory, or to
   the `--configs-directory` you passed. The rendered manifests go to your `kubeaid-config` repository, not to
   disk.

## Usage

```
clusteraid [command] [flags]
```

### Commands

| Command | Description |
|---|---|
| `config generate` | Ask questions and write `general.yaml` and `secrets.yaml` |
| `config check` | Check the config, Docker and both kubeaid-config keys like bootstrap does, without creating anything. Exits non-zero when a check fails |
| `devenv create` | Create the local K3D management cluster |
| `cluster bootstrap` | Bootstrap a new Kubernetes cluster |
| `cluster upgrade` | Upgrade a cluster to the Kubernetes version and machine images in `general.yaml` |
| `cluster recover` | Recover a cluster from a disaster recovery backup |
| `cluster status` | Show the nodes, Argo CD apps (synced and healthy), certificates and kubeconfig path (`-o json` for JSON) |
| `cluster test` | Run Cilium connectivity tests against a cluster (needs `cilium-cli`) |
| `cluster sync` | Bare metal (KubeOne) only: bring a cluster in line with `general.yaml`, without changing the Kubernetes version |
| `cluster delete main` | Delete a cluster created with Cluster API (asks first; `--yes` skips the question) |
| `cluster delete management` | Delete the local K3D cluster (asks first; `--yes` skips the question) |
| `backup status` | Show the health of CNPG and Velero backups |
| `version` | Print the version, commit and build date (also `-v`, `--version`) |

### Global flags

| Flag | Description |
|---|---|
| `--debug` | Enable debug logging |
| `--cluster-name` | Cluster whose config to use, from `~/.config/clusteraid/<name>/configs`. Needed only when several clusters have a saved config |
| `--configs-directory` | Directory with `general.yaml` and `secrets.yaml`. Overrides `--cluster-name` |

## Cloud providers

| Provider | Bootstrap | Upgrade | Recover | Delete |
|---|---|---|---|---|
| AWS | Yes | Yes | Yes | Yes |
| AWS EKS (managed) | Yes | GitOps¹ | No² | Yes |
| Azure | Yes | Yes | Yes | Yes |
| Azure AKS (managed) | Yes | GitOps¹ | No² | Yes |
| Hetzner Cloud | Yes | WIP | WIP | Yes |
| Hetzner Bare Metal | Yes | WIP | WIP | Yes |
| Hetzner Hybrid | Yes | WIP | WIP | Yes |
| Bare Metal (deprecated) | Yes | Yes | No | No |
| Local (K3D) | Yes | No | No | Yes³ |
| Local (k0s) | Yes | Yes | No | Yes |

WIP: in progress, not ready for general use yet.

¹ `cluster upgrade` doesn't upgrade managed control planes. Change `global.kubernetes.version` in your
`kubeaid-config` repository instead, and CAPA or CAPZ upgrades the control plane and rolls the node groups or
agent pools.

² `cluster recover` doesn't support managed control planes yet. Bootstrap again and restore from the Velero
backup by hand.

³ With `cluster delete management`, because for the local provider the K3D cluster is the cluster.

## Kubernetes version support

Every `cluster` command checks the requested Kubernetes version: it must be released, `v1.35` or newer, and in
your provider's supported range. `cluster bootstrap` also refuses a version past end of life. The other
commands only warn, so an existing cluster can still be upgraded off it. `config generate` defaults to the
second-newest minor version. See
[`docs/reference/kubernetes-version-support.md`](docs/reference/kubernetes-version-support.md).

## Configuration

ClusterAid reads two YAML files:

| File | Holds |
|---|---|
| `general.yaml` | Cluster settings, cloud provider settings, Git repository URLs, deploy keys, node groups and so on |
| `secrets.yaml` | Cloud credentials, tokens and other secrets. Never commit or share it |

[`docs/reference/config-reference.md`](docs/reference/config-reference.md) lists every field.

## Dependency licenses

The repository-owned license checker reads the resolved runtime dependencies of
`./cmd/clusteraid` and their license files. It permits Apache-2.0,
BSD-2-Clause, BSD-3-Clause, ISC, MIT, and MPL-2.0. CI runs the same check and
uploads its CSV inventory as an artifact. Run these commands locally:

```sh
make check-licenses
make license-report
```

## Documentation

New here? Start with the [setup overview](docs/setup/README.md), or try KubeAid on your own machine with the
[local K3D guide](docs/setup/local-k3d.md). The [documentation index](docs/README.md) lists every guide,
runbook and reference.

## Development

See [`docs/development/DEVELOPMENT.md`](docs/development/DEVELOPMENT.md) for setup.

### Requirements

- [Nix](https://github.com/DeterminateSystems/nix-installer) and [Direnv](https://direnv.net/)
- Docker

### Building

```sh
# Build the clusteraid binary
make build

# Build the kubeaid-storagectl binary (bare-metal storage helper)
make build-storagectl

# Lint and format
make lint
make format

# Run unit tests with coverage
make test
```

Run `make help` to list every target.

## Contributing

Contributions are welcome. [CONTRIBUTING.md](CONTRIBUTING.md) covers the dev setup, code standards and how to
open a pull request.

## Community and governance

- [Code of Conduct](CODE_OF_CONDUCT.md): we follow the CNCF Community Code of Conduct.
- [Governance](GOVERNANCE.md): how decisions are made and maintainers are added.
- [Maintainers](MAINTAINERS.md): the current maintainers.
- [Adopters](ADOPTERS.md): organizations running ClusterAid. Add yours with a pull request.
- [Security policy](SECURITY.md): how to report a vulnerability privately.

## License

ClusterAid is licensed under the [Apache License, Version 2.0](LICENSE).

The charts it installs come from the chart repository set in `forkURLs.kubeaid.url` in `general.yaml`. That
repository is a separate project under its own license, and clusteraid doesn't include any of it.
`config generate` sets it to [KubeAid](https://github.com/Obmondo/KubeAid) by default, and you can point it at
your own copy instead.

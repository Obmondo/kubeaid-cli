# KubeAid CLI

[![Release](https://github.com/Obmondo/kubeaid-cli/actions/workflows/release.yaml/badge.svg)](https://github.com/Obmondo/kubeaid-cli/actions/workflows/release.yaml)
[![License: Apache-2.0](https://img.shields.io/badge/License-Apache--2.0-blue.svg)](LICENSE)
[![Latest Release](https://img.shields.io/github/v/release/Obmondo/kubeaid-cli?sort=semver)](https://github.com/Obmondo/kubeaid-cli/releases)
[![Go Report Card](https://goreportcard.com/badge/github.com/Obmondo/kubeaid-cli)](https://goreportcard.com/report/github.com/Obmondo/kubeaid-cli)
[![Docs](https://img.shields.io/badge/docs-kubeaid.io-blue)](https://kubeaid.io/docs/kubeaid-cli/architecture)

KubeAid CLI operates the full lifecycle of [KubeAid](https://github.com/Obmondo/KubeAid)-managed Kubernetes clusters — bootstrap, upgrade, recover, test, and delete — across AWS (self-managed or EKS), Azure (self-managed or AKS), Hetzner, and bare metal, the GitOps-native way.

It is the entry point to the KubeAid platform: the CLI consumes the [KubeAid repository](https://github.com/Obmondo/KubeAid) — curated, vendored Helm charts, monitoring, and secure defaults, delivered as regular reviewed updates — so you don't carry the mental overhead of tracking what's broken, deprecated, or current best practice across the Kubernetes ecosystem.

## Table of contents

- [Architecture](#architecture)
- [Installation](#installation)
- [Quick start](#quick-start)
- [Usage](#usage)
- [Cloud providers](#cloud-providers)
- [Configuration](#configuration)
- [Documentation](#documentation)

## Architecture

KubeAid CLI is a **single self-contained binary**. The only local requirement is **Docker**, used to run a local [K3D](https://k3d.io/) cluster.

How it provisions depends on the target:

- **Cluster API clouds** — **AWS** (CAPA, self-managed or a managed EKS control plane), **Azure** (CAPZ + Crossplane, self-managed or a managed AKS control plane), and **Hetzner** (CAPH): it stands up a throwaway **K3D management cluster**, installs Cluster API there, provisions your target cluster, then `clusterctl move` **pivots** every Cluster API resource onto the target so it self-manages and the K3D cluster is discarded.
- **Generic bare metal** (deprecated) — **KubeOne** installs Kubernetes straight onto your hosts, with no K3D or Cluster API. It stays on Kubernetes `v1.35`–`v1.36`.
- **Local** — the K3D cluster is simply the cluster itself.

From there it is **GitOps**. The engine renders your `general.yaml` into manifests and commits them to your own **KubeAid Config** repo that overrides only the genuine differences on top of the upstream [KubeAid](https://github.com/Obmondo/KubeAid) platform defaults; [ArgoCD](https://argo-cd.readthedocs.io/) on the target then reconciles the addon stack — Cilium, cert-manager, kube-prometheus, Rook-Ceph, Velero, Sealed Secrets, and more. For the full breakdown, see [`docs/architecture.md`](docs/architecture.md).

## Features

- **Cluster lifecycle management** — bootstrap, upgrade, recover, test, and delete Kubernetes clusters
- **Backup status reporting** — `backup status` shows CNPG and Velero backup health at a glance, see [`docs/backup-status.md`](docs/backup-status.md)
- **Development environments** — spin up local K3D-based dev clusters
- **Multi-cloud support** — AWS, Azure, Hetzner (cloud, bare-metal, hybrid), and generic bare-metal (deprecated), including managed EKS and AKS control planes
- **GitOps native** — integrates with ArgoCD, KubeAid Config repos, and sealed secrets
- **Config generation** — generate sample configuration files per cloud provider

## Installation

### Shell script (Linux / macOS)

```sh
curl -fsSL https://raw.githubusercontent.com/Obmondo/kubeaid-cli/main/scripts/install.sh | sh
```

Supports `x86_64` and `arm64` on Linux and macOS. Installs to `/usr/local/bin` (may prompt for `sudo`).

### Nix

```sh
nix profile install github:Obmondo/kubeaid-cli
```

### Homebrew (macOS)

```sh
brew install Obmondo/kubeaid-cli/kubeaid-cli
```

### From source

```sh
go install github.com/Obmondo/kubeaid-cli/cmd/kubeaid-cli@latest
```

## Prerequisites

**Docker** — installed and running. The CLI uses it for the local K3D cluster; everything else (Helm, K3D,
clusterctl, KubeOne) is embedded in the binary (`cluster test` also requires `cilium-cli` in `PATH`).

**SSH access to your Git repos** — the CLI pushes to your kubeaid-config repository over SSH. Pick one of two
auth methods in `general.yaml`:

| Method | When | `general.yaml` |
|---|---|---|
| SSH agent | passphrase-protected or YubiKey-backed operator key | `git.useSSHAgent: true` |
| Key file | unencrypted operator key on disk | `git.privateKeyFilePath` |

Exactly one of the two must be set.

### Using a YubiKey

There are two separate SSH identities in a KubeAid bootstrap. Keeping them
separate avoids a common, confusing failure later in Argo CD:

| Identity | Used by | Where it lives |
|---|---|---|
| Operator key | You and the CLI, to clone and push the config repository | Your SSH agent, optionally on a YubiKey |
| Argo CD deploy key | Argo CD inside the cluster, to read the config repository | A normal private-key file |

The YubiKey is only the operator key. Before running the prompt, plug it in,
add its public key under **GitHub profile → Settings → SSH and GPG keys**, and
confirm that the SSH agent can use it:

```sh
ssh-add -l
ssh -T git@github.com
```

`ssh-add -l` lists identities available to the agent. `ssh -T
git@github.com` makes a harmless authentication test. GitHub may ask for a
YubiKey touch each time the CLI clones or pushes. `Permission denied
(publickey)` means GitHub does not recognize the operator key.

Argo CD cannot touch a physical YubiKey from inside the cluster. Generate a
separate normal key, then add its public half under **your config repository →
Settings → Deploy keys → Add deploy key**. Leave **Allow write access** off.
Put the private-key path into
`cluster.argoCD.deployKeys.kubeaidConfig.privateKeyFilePath` when prompted.

For a local K3D demo without a YubiKey, see
[Local K3D Demo Without a YubiKey](docs/local-k3d-demo-without-yubikey.md).

### Local K3D demo with a YubiKey

This creates a local cluster and stores its generated GitOps configuration in
your own GitHub fork. The CLI clones both repositories for you:

- your `kubeaid-config` fork, where it writes generated configuration; and
- the pinned KubeAid platform repository, used to render that configuration.

You do not need to clone either repository before bootstrap.

First, open [`Obmondo/kubeaid-config`](https://github.com/Obmondo/kubeaid-config)
in GitHub and click **Fork**. Choose your account, leave the repository name
as `kubeaid-config`, and create the fork. Then generate a normal deploy key:

```sh
ssh-keygen -t ed25519 \
  -f ~/.ssh/kubeaid-local-demo-argocd \
  -C "kubeaid-local-demo-argocd" \
  -N ""
```

`ssh-keygen` creates two files. `~/.ssh/kubeaid-local-demo-argocd` is the
private key read by the CLI and sealed for Argo CD. Its `.pub` counterpart is
the only file uploaded to GitHub. In your fork, open **Settings → Deploy keys
→ Add deploy key**, name it `kubeaid-local-demo-argocd`, paste the `.pub`
file's contents, and keep **Allow write access** disabled.

Confirm that the YubiKey key is available to your agent and accepted by GitHub:

```sh
ssh-add -l
ssh -T git@github.com
```

Generate the configuration in an isolated demo directory:

```sh
export DEMO_DIR="$HOME/kubeaid-local-demo"
mkdir -p "$DEMO_DIR"

kubeaid-cli config generate \
  --configs-directory "$DEMO_DIR"
```

`export` gives the directory a short name for this terminal. `mkdir -p`
creates it if needed. `config generate` starts the interactive setup and writes
`general.yaml` and `secrets.yaml` there. Bootstrap later puts logs, K3D
configuration, and kubeconfigs in the same directory.

In the interactive prompt, select:

- **Local / K3D** as the provider.
- **SSH agent** as the operator Git authentication method.
- `git@github.com:YOUR_GITHUB_USER/kubeaid-config.git` as the KubeAid Config
  fork URL.
- `~/.ssh/kubeaid-local-demo-argocd` as the ArgoCD deploy-key private-key
  path.

The resulting `general.yaml` has the important split between the physical
operator key and the in-cluster deploy key:

```yaml
git:
  sshUsername: git
  useSSHAgent: true

forkURLs:
  kubeaidConfig:
    url: git@github.com:YOUR_GITHUB_USER/kubeaid-config.git

cluster:
  argoCD:
    deployKeys:
      kubeaidConfig:
        privateKeyFilePath: ~/.ssh/kubeaid-local-demo-argocd
```

Review the generated configuration, then bootstrap:

```sh
kubeaid-cli cluster bootstrap \
  --configs-directory "$DEMO_DIR"
```

Bootstrap clones the config fork, creates the local K3D cluster, installs the
controllers, renders configuration into the clone, and pushes a branch for you
to merge. Argo CD then uses the separate deploy key to read the merged result.

For a local provider, the K3D cluster is both the management and workload
cluster. Use the generated kubeconfig:

```sh
export KUBECONFIG="$DEMO_DIR/kubeconfigs/management/host.yaml"
kubectl get nodes
kubectl get applications -n argocd
```

## Quick start

1. Walk through the interactive prompt to generate `general.yaml` and `secrets.yaml`:

   ```sh
   kubeaid-cli config generate
   ```

2. Review the generated files under `~/.config/kubeaid-cli/<cluster>/configs/` (on macOS the per-user root is
   `~/Library/Application Support/kubeaid-cli/` instead). The prompt covers everything required to bootstrap;
   hand-edit only when you want to override defaults.

3. Bootstrap the cluster:

   ```sh
   kubeaid-cli cluster bootstrap
   ```

   With one saved config, that's it. With several, cluster commands never guess — pass
   `--cluster-name <cluster>` (the refusal lists them). For a config kept elsewhere, pass
   `--configs-directory <path>`; nothing in the working directory is ever picked up implicitly.

4. Talk to the cluster. Bootstrap ends by printing the exact `export KUBECONFIG=...` line for your platform
   and provider — copy it from there:

   ```sh
   # printed at the end of `cluster bootstrap`; on Linux it looks like:
   export KUBECONFIG=~/.config/kubeaid-cli/<cluster>/kubeconfigs/main.yaml
   kubectl get nodes
   ```

   (For a local K3D cluster the k3d cluster is both management and workload cluster, so the printed path is
   `kubeconfigs/management/host.yaml` instead of `main.yaml`.)

   Everything the CLI produces — kubeconfigs, run logs (`<cluster>/logs/`), the generated k3d config —
   lands in the cluster's directory. With an explicit `--configs-directory`, it all lands in that
   directory instead, next to your config files: the location you chose applies to outputs too.
   (Rendered Kubernetes manifests are pushed to your kubeaid-config repository, not stored locally.)

## Usage

```
kubeaid-cli [command] [flags]
```

### Commands

| Command | Description |
|---|---|
| `config generate` | Interactively generate `general.yaml` and `secrets.yaml` via the config prompt |
| `devenv create` | Create a local K3D management cluster |
| `cluster bootstrap` | Bootstrap a new Kubernetes cluster (from local configs or an Obmondo `--token` + `--certname`) |
| `cluster upgrade` | Upgrade an existing cluster to `cluster.k8sVersion` and provider machine images in `general.yaml` (provider is auto-detected from `general.yaml`; takes no `<provider>` argument) |
| `cluster sync` | Converge a Bare Metal (KubeOne) cluster onto `general.yaml` without changing the Kubernetes version |
| `cluster recover` | Recover a cluster from a disaster recovery backup (provider is auto-detected from `general.yaml`; takes no `<provider>` argument) |
| `cluster test` | Run Cilium connectivity tests against a cluster (requires `cilium-cli` in `PATH`) |
| `cluster delete main` | Delete the main provisioned cluster (pass `--yes` / `-y` to skip confirmation) |
| `cluster delete management` | Delete the local K3D management cluster (or a Local K3D cluster; pass `--yes` / `-y` to skip confirmation) |
| `backup status` | Report CNPG and Velero backup health from `backup-exporter` (supports `-o json`; see [`docs/backup-status.md`](docs/backup-status.md)) |
| `version` | Print version, commit, and build date (also `-v` / `--version`) |

### Global flags

| Flag | Description |
|---|---|
| `--debug` | Enable debug logging |
| `--cluster-name` | Cluster whose config to use, from `~/.config/kubeaid-cli/<name>/configs` (on macOS, `~/Library/Application Support/kubeaid-cli/<name>/configs`); needed only when several clusters have a saved config |
| `--configs-directory` | Path to directory containing `general.yaml` and `secrets.yaml` (overrides `--cluster-name`) |

### Bootstrapping from the Obmondo portal (`--token` / `--certname`)

If you configured your cluster in the Obmondo portal instead of running `config generate`, `cluster bootstrap`
accepts the portal's short-lived bootstrap token and certname:

| Flag | Env var | Description |
|---|---|---|
| `--token` | `KUBEAID_CLI_TOKEN` | Fetch `general.yaml`, `secrets.yaml`, mTLS credentials, and portal-minted SSH keys from Obmondo (requires `--certname`) |
| `--certname` | `KUBEAID_CLI_CERTNAME` | Cluster certname (`<cluster>.<customer-id>`) issued with the token; when passed without `--token`, reuses the configuration already downloaded on disk for that certname |
| `--obmondo-api-url` | — | Override the Obmondo API base URL (defaults to `https://api.obmondo.com/api`) |

Prefer setting `KUBEAID_CLI_TOKEN` and `KUBEAID_CLI_CERTNAME` in the environment so the token does not appear in
process listings:

```sh
export KUBEAID_CLI_TOKEN='<bootstrap-token>'
export KUBEAID_CLI_CERTNAME='<cluster>.<customer-id>'
kubeaid-cli cluster bootstrap

# Subsequent run reusing the already-downloaded config on disk (no token needed):
kubeaid-cli cluster bootstrap --certname '<cluster>.<customer-id>'
```

## Cloud providers

| Provider | Bootstrap | Upgrade | Recover | Delete |
|---|---|---|---|---|
| AWS | Yes | Yes | Yes | Yes |
| AWS EKS (managed) | Yes | GitOps¹ | —² | Yes |
| Azure | Yes | Yes | Yes | Yes |
| Azure AKS (managed) | Yes | GitOps¹ | —² | Yes |
| Hetzner Cloud | Yes | WIP | WIP | Yes |
| Hetzner Bare Metal | Yes | WIP | WIP | Yes |
| Hetzner Hybrid | Yes | WIP | WIP | Yes |
| Bare Metal (deprecated) | Yes | Yes | — | Yes |
| Local (K3D) | Yes | — | — | Yes³ |

`WIP` — work in progress; landing soon, not yet generally available.

¹ Managed control planes aren't upgraded via `cluster upgrade`: bump `global.kubernetes.version` in your
kubeaid-config repo instead — CAPA/CAPZ then upgrades the control plane and rolls the node groups / agent pools.

² `cluster recover` isn't wired for managed control planes yet — re-bootstrap and restore from the Velero backup
manually.

³ Local K3D is deleted via `cluster delete management` (`cluster delete main` does not apply to Local K3D).

## Kubernetes version support

Every `cluster` command validates the requested Kubernetes version: released, `v1.35` or newer, and within
your provider's supported range. `cluster bootstrap` also refuses one past end-of-life; the other commands
only warn, so an existing cluster can still be upgraded out of it. `config generate` defaults to the
second-newest minor (latest − 1). See
[`docs/kubernetes-version-support.md`](docs/kubernetes-version-support.md).

## Configuration

KubeAid CLI uses two YAML config files:

- **`general.yaml`** — cluster settings, cloud provider config, ArgoCD deploy keys, Git repo URLs, node groups, etc.
- **`secrets.yaml`** — cloud credentials, tokens, and other sensitive values.

See [`docs/config-reference.md`](docs/config-reference.md) for the full configuration reference.

## Documentation

**Day-to-day operator guides**

- [Post-bootstrap checklist](docs/post-bootstrap.md) — what to do right after a cluster comes up
- [Backup status](docs/backup-status.md) — check CNPG and Velero backup health via backup-exporter
- [Add a bare-metal worker](docs/add-bare-metal-worker.md) — grow a Hetzner bare-metal worker pool (see also the [manual git-only flow](docs/add-bare-metal-worker-manual.md))
- [Upgrade a bare-metal cluster](docs/upgrade-bare-metal.md) — bump the Kubernetes version of a bare-metal (KubeOne) cluster
- [Troubleshooting](docs/troubleshooting.md) — recovery paths for recurring bootstrap failures (Hetzner, Sealed Secrets, ArgoCD)

**Identity and SSO**

- [Keycloak bootstrap](docs/keycloak-bootstrap.md) — the managed Keycloak a VPN cluster bootstraps

**Architecture and background**

- [Architecture](docs/architecture.md) — how the CLI is put together
- [NetBird VPN architecture](docs/netbird-vpn-architecture.md) — the NetBird mesh around the clusters
- [Hetzner HCloud VPN cluster](docs/hetzner-hcloud-vpn-cluster.md) — the HCloud VPN-cluster topology
- [Bare-metal provisioning](docs/bare-metal-provisioning.md) — how a Hetzner bare-metal node gets provisioned end to end
- [Hetzner bare-metal network surface](docs/hetzner-bare-metal-network-surface.md) — the Cilium host-firewall policy locking down each node's public NIC

## Development

See [`docs/DEVELOPMENT.md`](docs/DEVELOPMENT.md) for setup instructions.

### Requirements

- [Nix](https://github.com/DeterminateSystems/nix-installer) and [Direnv](https://direnv.net/)
- Docker

### Building

```sh
# Build the kubeaid-cli binary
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

Contributions are welcome — see [CONTRIBUTING.md](CONTRIBUTING.md) for dev
setup, code standards, and how to open a pull request.

## Community and governance

- [Code of Conduct](CODE_OF_CONDUCT.md) — we follow the CNCF Community Code of Conduct.
- [Governance](GOVERNANCE.md) — how decisions are made and how maintainers are added.
- [Maintainers](MAINTAINERS.md) — current maintainers of the project.
- [Adopters](ADOPTERS.md) — organizations running KubeAid CLI; add yours with a PR.
- [Security policy](SECURITY.md) — how to report vulnerabilities privately.

## License

[Apache License, Version 2.0](LICENSE)

**kubeaid-cli itself is Apache 2.0.** The [KubeAid](https://github.com/Obmondo/KubeAid) chart repository it defaults to is licensed AGPLv3, and since the two are easy to conflate, here's the actual delineation:

- **kubeaid-cli** is the tool you run. It has no opinions of its own about charts or licenses — every command just bootstraps a cluster (via Cluster API or KubeOne) and renders whatever chart repo you've pointed it at in `general.yaml`, then hands off to ArgoCD. It carries no AGPL code.
- **KubeAid** is 125+ preconfigured charts plus Obmondo's own tooling on top (a jsonnet build system, shared operators, network policies, Keycloak SSO wiring, operational docs). It's an integration, not a hard dependency: point the chart-source field at your own repo, under whatever license you want, and every CLI command behaves exactly the same. There's no hardcoded fallback to Obmondo's repo baked into the CLI. KubeAid just saves you the trouble of hand-configuring 125+ charts from scratch.

**In plain terms, here's what you're actually free to do:**

You can use kubeaid-cli, as-is, commercially or otherwise, with any chart source you like, with no AGPL obligations whatsoever — because the CLI itself never carries AGPL code. Beyond that, in every situation below except the last one, you're in the clear too:

- **Bring your own chart repo.** Point the chart-source field in `general.yaml` at your own repo, under whatever license you want. You're not running Obmondo's code at all, so AGPL never enters the picture.
- **Run KubeAid's charts unmodified.** Just using AGPL-licensed software — installing it, running it, even in production — doesn't trigger any obligation. No source-sharing requirement kicks in.
- **The one case that does trigger it:** if you modify KubeAid's own authored parts (the jsonnet build system, wrapper charts, bundled operators) *and* run that modified version as a live network service, AGPLv3's network-use clause requires you to make your modified source available to users of that service.
- **Vendored charts keep their own license.** Anything KubeAid merely pulls in from elsewhere (e.g. upstream community charts) stays under whatever license it originally shipped with — AGPL only covers the code Obmondo itself wrote.

**Why AGPL, specifically:** some of the charts KubeAid vendors are themselves GPL — [`k8s-event-logger`](https://github.com/nathanielks/k8s-event-logger) is one, plain GPLv3. Once a GPL component is in the mix, the combined project can't be licensed more permissively than GPL. So AGPL isn't an arbitrary choice sitting next to kubeaid-cli's Apache 2.0 — it's the license the vendored dependencies require.

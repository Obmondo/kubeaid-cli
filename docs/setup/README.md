# Setup

Everything you need to go from nothing to a running KubeAid cluster.

If you only want to see KubeAid work, follow the
[local K3D guide](local-k3d.md). It needs Docker and a GitHub account, and it
creates nothing in any cloud.

## The path

Every bootstrap, local or cloud, has the same five steps.

1. **Install the CLI.** See [Installation](../../README.md#installation).
   Check it with `kubeaid-cli version`.
2. **Prepare Git access.** The CLI pushes generated configuration to your
   own `kubeaid-config` repository, and Argo CD in the cluster reads it back.
   These are two separate SSH keys. See [Git and SSH keys](git-ssh-keys.md).
3. **Generate the configuration.** `kubeaid-cli config generate` asks a
   series of questions and writes `general.yaml` and `secrets.yaml`.
4. **Bootstrap.** `kubeaid-cli cluster bootstrap` creates the cluster,
   pushes a branch to your config repository, waits for you to merge it, and
   lets Argo CD install the platform.
5. **Use the cluster.** The CLI prints the `export KUBECONFIG=...` line at
   the end of the run.

## Where files land

| You run | Config, logs and kubeconfigs land in |
|---|---|
| `kubeaid-cli config generate` | `~/.config/kubeaid-cli/<cluster>/` (macOS: `~/Library/Application Support/kubeaid-cli/<cluster>/`) |
| `kubeaid-cli config generate --configs-directory <dir>` | `<dir>` |

Whichever form you use for `config generate`, use the same form for every
later command. A config written with `--configs-directory <dir>` is only
found when `cluster bootstrap` is given `--configs-directory <dir>` too.

Each run writes a log file under `logs/` in that location. The terminal shows
progress and errors only; warnings and the full detail are in the log file.

## Guides

| Target | Guide |
|---|---|
| Local K3D | [local-k3d.md](local-k3d.md) |
| AWS, Azure, Hetzner, bare metal | No step-by-step guide yet. `config generate` covers the required values; see the [configuration reference](../reference/config-reference.md) for every key |

After a cluster is up:

- [Post-bootstrap guide](post-bootstrap.md) for VPN clusters with a managed Keycloak
- [Troubleshooting](troubleshooting.md) when a bootstrap fails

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
   `kubeaid-cli config check` then checks the config, Docker and both keys
   without creating anything.
4. **Bootstrap.** `kubeaid-cli cluster bootstrap` pushes a branch to your
   config repository and waits for you to merge it. With `gh`, `glab` or
   `tea` logged in it opens the pull request, and can merge it for you.
   Otherwise, with a push key file it notices the merge by itself; with your
   SSH agent you press Enter once it's merged. It may ask again later in the run. It builds the
   cluster from the merged configuration, on a cloud through a temporary K3D
   cluster and on bare metal with KubeOne, and Argo CD installs the
   platform. For the `local` provider the K3D cluster is the cluster.
5. **Use the cluster.** The CLI prints the `export KUBECONFIG=...` line at
   the end of the run. A VPN cluster with a managed Keycloak prints its
   Keycloak and NetBird next steps instead; see the
   [post-bootstrap guide](post-bootstrap.md).

## Where files land

| You run | Config files land in | Logs, kubeconfigs and the K3D config land in |
|---|---|---|
| `kubeaid-cli config generate` | `~/.config/kubeaid-cli/<cluster>/configs/` | `~/.config/kubeaid-cli/<cluster>/` |
| `kubeaid-cli config generate --configs-directory <dir>` | `<dir>` | `<dir>` |

On macOS `~/Library/Application Support/kubeaid-cli/` replaces
`~/.config/kubeaid-cli/`. On Linux `$XDG_CONFIG_HOME/kubeaid-cli/` does, when
`XDG_CONFIG_HOME` is set.

`secrets.yaml` holds cloud credentials and tokens. Never commit it to a Git
repository or share it.

Whichever form you use for `config generate`, use the same form for every
later command. A config written with `--configs-directory <dir>` is only
found when the command is given `--configs-directory <dir>` too. Without
`--configs-directory` or `--cluster-name`, a command uses the only cluster
with a saved config if there is exactly one, and stops otherwise.

Each run writes a log file under `logs/`, in the directory from the table's
last column. The terminal shows progress, errors and a few warnings; the full
detail is in the log file.

## Guides

| Target | Guide |
|---|---|
| Local K3D | [local-k3d.md](local-k3d.md) |
| AWS, Azure, Hetzner, bare metal | No step-by-step guide yet. `config generate` covers the required values; see the [configuration reference](../reference/config-reference.md) for every key |

After a cluster is up:

- [Post-bootstrap guide](post-bootstrap.md) for VPN clusters with a managed Keycloak
- [Troubleshooting](troubleshooting.md) when a bootstrap fails

# Local K3D cluster

This guide bootstraps a KubeAid cluster on your own machine. The cluster is a
[K3D](https://k3d.io/) cluster running in Docker, and its GitOps configuration
is stored in your own private `kubeaid-config` repository on GitHub. Nothing
is created in any cloud.

With the `local` provider there is only one cluster: the K3D cluster the CLI
normally uses as a temporary management cluster is the cluster you end up
with.

<p align="center">
  <a href="https://github.com/user-attachments/assets/b8f5fe34-6de3-4302-a3a8-958ed89ac78f"><img src="../images/kubeaid-cli-local-demo.gif" width="900" alt="This guide from start to finish: config generate adds the deploy keys with gh, config check passes, cluster bootstrap opens and merges its pull request, and cluster status shows every app Synced and Healthy"></a>
</p>

<p align="center"><sub>This guide from start to finish, with the waits sped up.
<a href="https://github.com/user-attachments/assets/b8f5fe34-6de3-4302-a3a8-958ed89ac78f">Watch it as a video</a>, with pause and seek.</sub></p>

## Before you start

- Docker is installed and running, uses cgroup v2, and has about 4 GB of
  memory for the cluster.
- `kubectl` is installed. The CLI doesn't need it, but
  [step 5](#5-use-the-cluster) does.
- KubeAid CLI is installed (see [Installation](../../README.md#installation)):

  ```sh
  kubeaid-cli version
  ```

- You have a GitHub account.

## 1. Create the config repository

Create a new **private** repository on GitHub, for example `kubeaid-config`.
It can be empty. The CLI pushes the cluster's configuration into it, under
`k8s/<cluster>/`, and Argo CD reads it from there.

Keep it private: the configuration includes the cluster's sealed secrets.

You do not need to clone anything. At bootstrap the CLI clones your repository
and the pinned KubeAid platform repository into its own workspace.

## 2. Generate the configuration

Use an explicit directory so the configuration, logs, kubeconfig and K3D
config of the demo stay together:

```sh
export DEMO_DIR="$HOME/kubeaid-local-demo"

kubeaid-cli config generate --configs-directory "$DEMO_DIR"
```

Before the first question, `config generate` checks Docker and `kubectl`, and
warns about anything missing. With the `local` provider it stops right after
the provider question if Docker can't be used.

The prompt asks these questions, in this order:

| Question | Answer for this guide |
|---|---|
| Cloud provider | `local (K3s in Docker, on this machine)` |
| Cluster name | Any name, for example `kubeaid-demo` |
| Kubernetes version | Keep the default, marked **recommended**. See [Which K3s image the cluster runs](#which-k3s-image-the-cluster-runs) |
| Who should reach the cluster's API? | **Only this machine**. See [Reach the cluster from your LAN](#reach-the-cluster-from-your-lan) |
| Enable risk exposure monitoring? | No: it scans every image, which takes CPU for a while |
| Enable runtime detection? | No |
| Your kubeaid-config repo (SSH URL) | `git@github.com:YOUR_GITHUB_USER/kubeaid-config.git` |
| ArgoCD deploy key | **Create a new key** |
| Push key | **Create a new key** |
| Save the new ArgoCD deploy key as | Keep the default, `~/.ssh/kubeaid-demo-argocd` |
| Save the new push key as | Keep the default, `~/.ssh/kubeaid-demo-push` |
| Looks good? | Yes |

The `local` provider doesn't ask about a NetBird mesh or Obmondo support, and
leaves both out. To join a mesh, set `cluster.netbird` in `general.yaml` before
you bootstrap. Running `config generate` again then asks about the mesh, with
your settings filled in.

After the last answer, the prompt writes `general.yaml` and `secrets.yaml` to
`$DEMO_DIR`, then lists the next steps. The first is adding the two public keys,
covered in [step 3](#3-add-the-deploy-keys).

For the `local` provider `secrets.yaml` stays empty with these answers. The
part of `general.yaml` worth checking is the Git setup (the rest of the file
left out):

```yaml
git:
  sshUsername: git
  useSSHAgent: false
  privateKeyFilePath: /home/you/.ssh/kubeaid-demo-push

forkURLs:
  kubeaidConfig:
    url: git@github.com:YOUR_GITHUB_USER/kubeaid-config.git

cluster:
  argoCD:
    deployKeys:
      kubeaidConfig:
        privateKeyFilePath: /home/you/.ssh/kubeaid-demo-argocd
```

### Which K3s image the cluster runs

The `local` provider runs [K3s](https://k3s.io/). kubeaid-cli carries one
`rancher/k3s` image for each Kubernetes minor version it supports, and the
Kubernetes version question lists those. The default is the newest minor
version but one. Bootstrap runs the built-in image for the minor version in
`cluster.k8sVersion`, without looking anything up.

If `cluster.k8sVersion` names another patch of that minor version, the cluster
runs the built-in patch, and bootstrap says so when it creates the cluster. If
the minor version isn't built in, bootstrap stops before it creates the
cluster and lists the versions this kubeaid-cli runs. A cluster that already
exists is reused as it is. Newer images come with newer kubeaid-cli releases.

## 3. Add the deploy keys

On GitHub, open your `kubeaid-config` repository, go to **Settings** →
**Deploy keys** → **Add deploy key**, and add each key the CLI printed:

| Title | Key | Allow write access |
|---|---|---|
| `kubeaid-demo-argocd` | The line from `~/.ssh/kubeaid-demo-argocd.pub` | Off |
| `kubeaid-demo-push` | The line from `~/.ssh/kubeaid-demo-push.pub` | On |

With [`gh`](https://cli.github.com/), [`glab`](https://gitlab.com/gitlab-org/cli)
or [`tea`](https://gitea.com/gitea/tea) logged in to the repository's host,
`config generate` offers to add both for you at the end; skip this step if you
said yes and it printed `✓ Added` for each. If the printout scrolled away, print the keys again:

```sh
cat ~/.ssh/kubeaid-demo-argocd.pub ~/.ssh/kubeaid-demo-push.pub
```

Argo CD reads the repository with the first key. The CLI pushes with the
second. Bootstrap checks both before it creates the cluster. It stops with the
key to add if one is missing or the push key can't push, and warns if the Argo
CD key can push. To run those checks now, without creating anything:

```sh
kubeaid-cli config check --configs-directory "$DEMO_DIR"
```

See [Git and SSH keys](git-ssh-keys.md) for the details.

## 4. Bootstrap

```sh
kubeaid-cli cluster bootstrap --configs-directory "$DEMO_DIR"
```

Pass `--configs-directory` here, and to every later command, as the "Next steps"
list printed by `config generate` does. Without it the CLI looks for
configs saved under `~/.config/kubeaid-cli/` (macOS:
`~/Library/Application Support/kubeaid-cli/`) instead. With none it stops,
and with several it lists them and stops. With exactly one it uses that
cluster instead of yours, printing
`Using cluster "<name>" — the only one with a saved config`.

What happens:

1. The CLI clones your config repository and creates the K3D cluster.
2. It installs Sealed Secrets, renders the cluster's configuration into the
   clone, and pushes it to a new branch named `kubeaid-<cluster>-<timestamp>`.
3. With `gh`, `glab` or `tea` logged in to the repository's host, it opens the
   pull request itself and asks **Merge it here with gh** (it merges with a
   merge commit and carries on) or **I'll merge it on GitHub** (it checks every
   10 seconds and carries on once it's merged). Without one, it prints a box
   with the compare URL and waits: open it, create the pull request and merge
   it. With the push key file, the CLI checks every 10 seconds and carries on
   once the change is on the default branch. With your SSH agent, press ENTER
   in the terminal once you've merged; the CLI checks then, and asks again if
   the change isn't there. Merge commits, **Squash and merge** and **Rebase and
   merge** all count.
4. It installs Argo CD, which reads the merged configuration with the deploy
   key and syncs the applications.

Two flags are useful for a demo:

| Flag | Effect |
|---|---|
| `--skip-pr-workflow` | Push straight to the default branch of your config repository, with no pull request and no pause |
| `--skip-monitoring-setup` | Leave out kube-prometheus. Saves a container image build, disk space and memory |

Bootstrap starts by printing where the config, outputs and log of the run
are. Then it shows each step as `[1/3]` to `[3/3]`, with what it's waiting for
and for how long. When it finishes, it checks that the cluster answers and
prints the next steps. The full log of the run is in `$DEMO_DIR/logs/`.

## 5. Use the cluster

```sh
export KUBECONFIG="$DEMO_DIR/kubeconfigs/management/host.yaml"

kubectl get nodes -o wide
kubectl get pods -A
kubectl get applications -n argocd
```

The kubeconfig is under `kubeconfigs/management/` because the K3D cluster is
both the management cluster and the workload cluster.

To open the Argo CD dashboard:

```sh
kubectl -n argocd get secret argocd-initial-admin-secret \
  -o jsonpath='{.data.password}' | base64 -d

kubectl -n argocd port-forward svc/argocd-server 8080:443
```

Then open <https://localhost:8080> and log in as `admin`. The browser warns
about Argo CD's self-signed certificate; continue past it.

### Reach the cluster from your LAN

By default the cluster's API listens on `127.0.0.1`, so only this machine
reaches it. To use it from other machines on your LAN, answer **This machine
and others on the LAN** and give the address they reach this machine on. The
prompt fills in this machine's IP. That writes:

```yaml
cloud:
  local:
    lanAddress: 192.168.1.251
```

The API then listens on every interface of this machine, not only on that
address, so anything that reaches this machine on the API port reaches it.
The address goes in the API certificate and in
`kubeconfigs/management/lan.yaml`; give other machines a copy of that file.
`host.yaml` keeps pointing at `127.0.0.1` for use on this machine. Give a
hostname or a fixed IPv4 address; IPv6 isn't supported. If the address
changes, the kubeconfig and the certificate stop matching.

The address is set when the cluster is created. An existing cluster keeps
its address, and the closing panel says so. To change it, delete the cluster
and bootstrap again.

`kubeaid-cli cluster test` does not apply to a local cluster: it runs Cilium
connectivity tests against a provisioned main cluster.

## 6. Clean up

```sh
kubeaid-cli cluster delete management --configs-directory "$DEMO_DIR"
```

`kubeaid-cli` asks before it deletes the K3D cluster, then asks again before
it deletes the K3D cluster's kubeconfigs and config. Add `--yes` to delete
both without asking.

`$DEMO_DIR` keeps `general.yaml`, `secrets.yaml`, the logs and the repository
clones under `workspace/` until you remove it. The branch and files the
bootstrap pushed to your config repository stay there too; delete the
repository, or the `k8s/<cluster>` directory in it, when you are done.

The two deploy keys also stay. Delete them under **Settings** → **Deploy
keys**, and remove the files:

```sh
rm ~/.ssh/kubeaid-demo-argocd ~/.ssh/kubeaid-demo-argocd.pub \
  ~/.ssh/kubeaid-demo-push ~/.ssh/kubeaid-demo-push.pub
```

## If something goes wrong

| Symptom | Cause and fix |
|---|---|
| `no config source` | `cluster bootstrap` was run without `--configs-directory "$DEMO_DIR"`. With exactly one other saved config there is no error: the CLI uses that cluster instead. See [4. Bootstrap](#4-bootstrap) |
| `useSSHAgent=true but SSH_AUTH_SOCK is unset` | The config pushes with your SSH agent, and bootstrap is running without one. Start the agent, or set `git.useSSHAgent: false` and `git.privateKeyFilePath` to a push key in `general.yaml` |
| `ArgoCD's deploy key can't read …` | The `argocd` key isn't on the repository. See [3. Add the deploy keys](#3-add-the-deploy-keys) |
| `kubeaid-cli can't push to …` | The `push` key isn't on the repository, or has **Allow write access** off. GitHub can't change that on an existing key: delete it and add it again with the box ticked |
| `this kubeaid-cli runs Kubernetes … on Local` | The minor version in `cluster.k8sVersion` isn't built into this kubeaid-cli. Set it to one of the listed versions, or update kubeaid-cli. See [Which K3s image the cluster runs](#which-k3s-image-the-cluster-runs) |
| `✗ Commit … isn't on "<branch>" yet` after you merged, or the CLI keeps waiting after the merge | Someone changed the same files on the default branch after the merge, so the CLI can't tell its change is there. Press Ctrl+C and run bootstrap again |
| `The pull request was closed without merging` | Reopen and merge it, or run bootstrap again to open a new one |
| `ssh: unable to authenticate` while cloning or pushing | GitHub doesn't accept the push key. See [Git and SSH keys](git-ssh-keys.md) |

More recovery paths are in [Troubleshooting](troubleshooting.md).

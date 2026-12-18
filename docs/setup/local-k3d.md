# Local K3D cluster

This guide bootstraps a KubeAid cluster on your own machine. The cluster is a
[K3D](https://k3d.io/) cluster running in Docker, and its GitOps configuration
is stored in your own private `kubeaid-config` repository on GitHub. Nothing
is created in any cloud.

With the `local` provider there is only one cluster: the K3D cluster the CLI
normally uses as a temporary management cluster is the cluster you end up
with.

<p align="center">
  <a href="https://github.com/user-attachments/assets/b8f5fe34-6de3-4302-a3a8-958ed89ac78f"><img src="../images/clusteraid-local-demo.gif" width="900" alt="This guide from start to finish: config generate adds the deploy keys with gh, config check passes, cluster bootstrap opens and merges its pull request, and cluster status shows every app Synced and Healthy"></a>
</p>

<p align="center"><sub>This guide from start to finish, with the waits sped up.
<a href="https://github.com/user-attachments/assets/b8f5fe34-6de3-4302-a3a8-958ed89ac78f">Watch it as a video</a>, with pause and seek.</sub></p>

## Before you start

- Docker is installed and running, uses cgroup v2, and has about 4 GB of
  memory for the cluster.
- `kubectl` is installed. The CLI doesn't need it, but
  [step 5](#5-use-the-cluster) does.
- ClusterAid is installed (see [Installation](../../README.md#installation)):

  ```sh
  clusteraid version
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

clusteraid config generate --configs-directory "$DEMO_DIR"
```

Before the first question, `config generate` checks Docker and `kubectl`, and
warns about anything missing. With the `local` provider it stops right after
the provider question if Docker can't be used.

The prompt asks these questions, in this order:

| Question | Answer for this guide |
|---|---|
| K8s version profile | Keep the default, **Balanced**. See [Which K3s image the cluster runs](#which-k3s-image-the-cluster-runs) |
| Cloud provider | `local-k3d (K3s in Docker, on this machine)` |
| Cluster name | Any name, for example `kubeaid-demo` |
| Who should reach the cluster's API? | **Only this machine**. See [Reach the cluster from your LAN](#reach-the-cluster-from-your-lan) |
| Git host for kubeaid-config: | **GitHub**. The first time, enter the code it shows at github.com/login/device |
| kubeaid-config repo: | Your `kubeaid-config` repository, or **Create a new private repo…** |
| Deploy keys | **Create new keys and add them for me** |
| Looks good? | Yes |

A build of your own has no GitHub App, so it asks for the SSH URL
(`git@github.com:YOUR_GITHUB_USER/kubeaid-config.git`) and for each key
instead: pick **Create a new key** for both and keep the default paths,
`~/.ssh/kubeaid-demo-argocd` and `~/.ssh/kubeaid-demo-push`.

The `local` provider doesn't ask about a NetBird mesh, the security apps or
Obmondo support, and leaves them out. To join a mesh, set `cluster.netbird` in
`general.yaml` before you bootstrap. To run the security apps, set
`cluster.security.vulnerabilityScanning` or `cluster.security.runtimeDetection`
to `true`. Running `config generate` again then asks about the mesh, with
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

The `local` provider runs [K3s](https://k3s.io/), and the cluster runs the
Kubernetes version in `cluster.k8sVersion`, as the `rancher/k3s` image of that
version. clusteraid carries the image tag of every patch K3s has released, so
it never looks one up, and runs the newest tag of a patch K3s re-released, like
`v1.35.0-k3s3`.

The first question, the K8s version profile, is the same for every provider and
offers the newest upstream patches. Upstream ships a patch, or a new minor
version, a few days before K3s does, and K3s skips one now and then, like
`v1.34.0`. When K3s has no image for the version you picked, `config generate`
says so after you pick `local-k3d`, and writes the newest version K3s has before
it instead:

```text
  Local runs Kubernetes v1.36.7: K3s has no image for v1.36.8 yet.
```

If `cluster.k8sVersion` is edited to a patch K3s has no image for, the cluster
runs the newest built-in patch of that minor version, and bootstrap says so when
it creates the cluster. If the minor version isn't built in, bootstrap stops
before it creates the cluster and lists the versions this clusteraid runs. A
cluster that already exists is reused as it is. Newer images come with newer
clusteraid releases.

## 3. Add the deploy keys

With a release build of clusteraid, skip this step: `config generate` added
both keys after the review, and its closing screen lists them. See
[GitHub App login](../architecture/github-app-login.md).

With a build of your own, open your `kubeaid-config` repository on GitHub,
go to **Settings** → **Deploy keys** → **Add deploy key**, and add each key
the CLI printed:

| Title | Key | Allow write access |
|---|---|---|
| `kubeaid-demo-argocd` | The line from `~/.ssh/kubeaid-demo-argocd.pub` | Off |
| `kubeaid-demo-push` | The line from `~/.ssh/kubeaid-demo-push.pub` | On |

If the printout scrolled away, print the keys again:

```sh
cat ~/.ssh/kubeaid-demo-argocd.pub ~/.ssh/kubeaid-demo-push.pub
```

Argo CD reads the repository with the first key. The CLI pushes with the
second. Bootstrap checks both before it creates the cluster. It stops with the
key to add if one is missing or the push key can't push, and warns if the Argo
CD key can push. To run those checks now, without creating anything:

```sh
clusteraid config check --configs-directory "$DEMO_DIR"
```

See [Git and SSH keys](git-ssh-keys.md) for the details.

## 4. Bootstrap

```sh
clusteraid cluster bootstrap --configs-directory "$DEMO_DIR"
```

Pass `--configs-directory` here, and to every later command, as the "Next steps"
list printed by `config generate` does. Without it the CLI looks for
configs saved under `~/.config/clusteraid/` (macOS:
`~/Library/Application Support/clusteraid/`) instead. With none it stops,
and with several it lists them and stops. With exactly one it uses that
cluster instead of yours, printing
`Using cluster "<name>" — the only one with a saved config`.

What happens:

1. The CLI clones your config repository and creates the K3D cluster.
2. It installs Sealed Secrets, renders the cluster's configuration into the
   clone, and pushes it to a new branch named `kubeaid-<cluster>-<timestamp>`.
3. It opens the pull request on GitHub and merges it. When it can't, for
   example with a build of your own or when the branch needs a review, it
   prints a box with the link and waits. Open the link, merge the pull request
   with **Create a merge commit**, then press ENTER in the terminal. The CLI
   checks that its commit is on the default branch and asks again if it is
   not. **Squash and merge** and **Rebase and merge** put new commits on the
   default branch instead, so the check never passes.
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

`clusteraid cluster test` does not apply to a local cluster: it runs Cilium
connectivity tests against a provisioned main cluster.

## 6. Clean up

```sh
clusteraid cluster delete management --configs-directory "$DEMO_DIR"
```

`clusteraid` asks before it deletes the K3D cluster, then asks again before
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
| `clusteraid can't push to …` | The `push` key isn't on the repository, or has **Allow write access** off. GitHub can't change that on an existing key: delete it and add it again with the box ticked |
| `this clusteraid runs Kubernetes … on Local` | The minor version in `cluster.k8sVersion` isn't built into this clusteraid. Set it to one of the listed versions, or update clusteraid. See [Which K3s image the cluster runs](#which-k3s-image-the-cluster-runs) |
| `✗ Commit … isn't on "<branch>" yet` after you merged | The pull request was merged with **Squash and merge** or **Rebase and merge**, so the CLI's commit never reaches the default branch. Merge with **Create a merge commit** |
| `ssh: unable to authenticate` while cloning or pushing | GitHub doesn't accept the push key. See [Git and SSH keys](git-ssh-keys.md) |

More recovery paths are in [Troubleshooting](troubleshooting.md).

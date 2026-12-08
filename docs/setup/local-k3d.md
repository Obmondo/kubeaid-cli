# Local K3D cluster

This guide bootstraps a KubeAid cluster on your own machine. The cluster is a
[K3D](https://k3d.io/) cluster running in Docker, and its GitOps configuration
is stored in your own fork of `kubeaid-config` on GitHub. Nothing is created
in any cloud.

With the `local` provider there is only one cluster: the K3D cluster the CLI
normally uses as a temporary management cluster is the cluster you end up
with.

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

## 1. Fork the config repository

1. Open [Obmondo/kubeaid-config](https://github.com/Obmondo/kubeaid-config).
2. Click **Fork**.
3. Choose your account, keep the name `kubeaid-config`, and create the fork.

You do not need to clone anything. At bootstrap the CLI clones your fork and
the pinned KubeAid platform repository into its own workspace.

## 2. Prepare the SSH keys

A bootstrap uses two SSH identities: an operator key the CLI uses to push to
your fork, and a read-only deploy key Argo CD uses inside the cluster.
[Git and SSH keys](git-ssh-keys.md) explains both. For this guide:

**Deploy key (always needed).** Create it and add the public half to your
fork under **Settings → Deploy keys → Add deploy key**, with **Allow write
access** off:

```sh
ssh-keygen -t ed25519 \
  -f ~/.ssh/kubeaid-demo-argocd \
  -C "kubeaid-local-demo-argocd" \
  -N ""

cat ~/.ssh/kubeaid-demo-argocd.pub
```

**Operator key.** Pick one of the two options.

- *You already push to GitHub through an SSH agent or a YubiKey.* Nothing to
  create. Confirm it works:

  ```sh
  ssh-add -l
  ssh -T git@github.com
  ```

- *You want a plain key file.* Create one, add the public half under
  **GitHub profile → Settings → SSH and GPG keys → New SSH key**, and turn the
  agent off for this terminal so the CLI asks for the file:

  ```sh
  ssh-keygen -t ed25519 \
    -f ~/.ssh/kubeaid-demo-operator \
    -C "kubeaid-local-demo-operator" \
    -N ""

  cat ~/.ssh/kubeaid-demo-operator.pub

  unset SSH_AUTH_SOCK
  ```

  Keep using this terminal, with `SSH_AUTH_SOCK` unset, at least until
  `config generate` has written the config. Later commands follow
  `general.yaml`.

## 3. Generate the configuration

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
| K8s version profile | Keep the default, **Balanced**. See [Which K3s image the cluster runs](#which-k3s-image-the-cluster-runs) |
| Cloud provider | `local (K3s in Docker, on this machine)` |
| Cluster name | Any name, for example `kubeaid-demo` |
| Is this cluster joining a NetBird mesh? | No |
| Who should reach the cluster's API? | **Only this machine**. See [Reach the cluster from your LAN](#reach-the-cluster-from-your-lan) |
| Enable risk exposure monitoring? | No |
| Enable runtime detection? | No |
| ArgoCD deploy key | `~/.ssh/kubeaid-demo-argocd` |
| KubeAid Config fork URL | `git@github.com:YOUR_GITHUB_USER/kubeaid-config.git`. The field is pre-filled with the upstream repository; replace it with your fork |
| Your SSH private key | Only asked when no SSH agent was found: `~/.ssh/kubeaid-demo-operator`. The field is pre-filled with `~/.ssh/id_ed25519` or `~/.ssh/id_rsa` if you have one; replace it |
| Looks good? | Yes |
| Do you want Obmondo support? | No |

The prompt then writes `general.yaml` and `secrets.yaml` to `$DEMO_DIR`. For
the `local` provider `secrets.yaml` stays empty with these answers. The part
of `general.yaml` worth checking is the Git setup. With an SSH agent these
keys read (the rest of the file left out):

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
        privateKeyFilePath: /home/you/.ssh/kubeaid-demo-argocd
```

With a key file, `git.useSSHAgent` is `false`, and
`git.privateKeyFilePath: /home/you/.ssh/kubeaid-demo-operator` follows it.

### Which K3s image the cluster runs

The `local` provider runs [K3s](https://k3s.io/). kubeaid-cli carries one
`rancher/k3s` image for each Kubernetes minor version it supports. Bootstrap
runs the built-in image for the minor version in `cluster.k8sVersion`, without
looking anything up.

If `cluster.k8sVersion` names another patch of that minor version, the cluster
runs the built-in patch, and bootstrap says so when it creates the cluster. If
the minor version isn't built in, bootstrap stops before it creates the
cluster and lists the versions this kubeaid-cli runs. A cluster that already
exists is reused as it is. Newer images come with newer kubeaid-cli releases.

## 4. Bootstrap

```sh
kubeaid-cli cluster bootstrap --configs-directory "$DEMO_DIR"
```

Pass `--configs-directory` here, and to every later command, as the "Next"
hint printed by `config generate` does. Without it the CLI looks for
configs saved under `~/.config/kubeaid-cli/` (macOS:
`~/Library/Application Support/kubeaid-cli/`) instead. With none it stops,
and with several it lists them and stops. With exactly one it uses that
cluster instead of yours, printing
`Using cluster "<name>" — the only one with a saved config`.

What happens:

1. The CLI clones your fork and creates the K3D cluster.
2. It installs Sealed Secrets, renders the cluster's configuration into the
   clone, and pushes it to a new branch named `kubeaid-<cluster>-<timestamp>`.
3. It prints a box with a GitHub compare URL and waits. Open the URL, create
   the pull request, merge it with **Create a merge commit**, then press
   ENTER in the terminal. The CLI checks that its commit is on the default
   branch and asks again if it is not. **Squash and merge** and **Rebase and
   merge** put new commits on the default branch instead, so the check never
   passes.
4. It installs Argo CD, which reads the merged configuration with the deploy
   key and syncs the applications.

Two flags are useful for a demo:

| Flag | Effect |
|---|---|
| `--skip-pr-workflow` | Push straight to the default branch of your fork, with no pull request and no pause |
| `--skip-monitoring-setup` | Leave out kube-prometheus. Saves a container image build, disk space and memory |

Bootstrap starts by printing where the config, outputs and log of the run
are. Then it shows each step as `[1/2]`, `[2/2]`, with what it's waiting for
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
bootstrap pushed to your fork stay there too; delete the fork, or the
`k8s/<cluster>` directory in it, when you are done.

## If something goes wrong

| Symptom | Cause and fix |
|---|---|
| `no config source` | `cluster bootstrap` was run without `--configs-directory "$DEMO_DIR"`. With exactly one other saved config there is no error: the CLI uses that cluster instead. See [4. Bootstrap](#4-bootstrap) |
| `useSSHAgent=true but SSH_AUTH_SOCK is unset` | The config was generated with an SSH agent present, and bootstrap is running without one. Start the agent. To use a key file instead, run `config generate` again with `SSH_AUTH_SOCK` unset and choose **Start fresh**, or set `git.useSSHAgent: false` and `git.privateKeyFilePath` in `general.yaml` |
| `this kubeaid-cli runs Kubernetes … on Local` | The minor version in `cluster.k8sVersion` isn't built into this kubeaid-cli. Set it to one of the listed versions, or update kubeaid-cli. See [Which K3s image the cluster runs](#which-k3s-image-the-cluster-runs) |
| `✗ Commit … isn't on "<branch>" yet` after you merged | The pull request was merged with **Squash and merge** or **Rebase and merge**, so the CLI's commit never reaches the default branch. Merge with **Create a merge commit** |
| `ssh: unable to authenticate` while cloning or pushing | GitHub doesn't accept the operator key. See [Git and SSH keys](git-ssh-keys.md) |

More recovery paths are in [Troubleshooting](troubleshooting.md).

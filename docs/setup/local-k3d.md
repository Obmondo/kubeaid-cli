# Local K3D cluster

This guide bootstraps a KubeAid cluster on your own machine. The cluster is a
[K3D](https://k3d.io/) cluster running in Docker, and its GitOps configuration
is stored in your own fork of `kubeaid-config` on GitHub. Nothing is created
in any cloud.

With the `local` provider there is only one cluster: the K3D cluster the CLI
normally uses as a temporary management cluster is the cluster you end up
with.

## Before you start

- Docker is installed and running.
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

  Keep using this terminal, with `SSH_AUTH_SOCK` unset, for the rest of the
  guide.

## 3. Generate the configuration

Use an explicit directory so the configuration, logs, kubeconfig and K3D
config of the demo stay together:

```sh
export DEMO_DIR="$HOME/kubeaid-local-demo"

kubeaid-cli config generate --configs-directory "$DEMO_DIR"
```

The prompt asks these questions, in this order:

| Question | Answer for this guide |
|---|---|
| K8s version profile | See [Pick a Kubernetes version K3s has](#pick-a-kubernetes-version-k3s-has) below |
| Cloud provider | `local` |
| Cluster name | Any name, for example `kubeaid-demo` |
| Is this cluster joining a NetBird mesh? | No |
| Enable risk exposure monitoring? | No |
| Enable runtime detection? | No |
| ArgoCD deploy key | `~/.ssh/kubeaid-demo-argocd` |
| KubeAid Config fork URL | `git@github.com:YOUR_GITHUB_USER/kubeaid-config.git`. The field is pre-filled with the upstream repository; replace it with your fork |
| Your SSH private key | Only asked when no SSH agent was found: `~/.ssh/kubeaid-demo-operator` |
| Looks good? | Yes |
| Do you want Obmondo support? | No |

The prompt then writes `general.yaml` and `secrets.yaml` to `$DEMO_DIR`. For
the `local` provider `secrets.yaml` is empty. The part of `general.yaml`
worth checking is the Git section. With an SSH agent it reads:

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

With a key file, `git.useSSHAgent` is replaced by
`git.privateKeyFilePath: /home/you/.ssh/kubeaid-demo-operator`.

### Pick a Kubernetes version K3s has

The `local` provider runs the image `rancher/k3s:<k8sVersion>-k3s1`. K3s
releases trail upstream Kubernetes by some days, so the newest patch release
offered by the prompt may not have a K3s image yet, and the prompt does not
check. After generating the configuration, read the version and test the
image:

```sh
grep k8sVersion "$DEMO_DIR/general.yaml"

docker manifest inspect rancher/k3s:v1.36.6-k3s1 > /dev/null && echo "image exists"
```

Replace `v1.36.6` with the version from your `general.yaml`. If the image
does not exist, set `cluster.k8sVersion` in `general.yaml` to a version
listed on the [K3s releases page](https://github.com/k3s-io/k3s/releases)
(the part before `+k3s1`), and test again.

## 4. Bootstrap

```sh
kubeaid-cli cluster bootstrap --configs-directory "$DEMO_DIR"
```

Pass `--configs-directory` here too. The "Next" hint printed by
`config generate` omits it, and without it the CLI looks under
`~/.config/kubeaid-cli/` and reports that no config exists.

What happens:

1. The CLI clones your fork and creates the K3D cluster.
2. It installs Sealed Secrets, renders the cluster's configuration into the
   clone, and pushes it to a new branch named `kubeaid-<cluster>-<timestamp>`.
3. It prints a box with a GitHub compare URL and waits. Open the URL, create
   the pull request, merge it, then press ENTER in the terminal. The CLI
   checks that the commit is on the default branch and asks again if it is
   not.
4. It installs Argo CD, which reads the merged configuration with the deploy
   key and syncs the applications.

Two flags are useful for a demo:

| Flag | Effect |
|---|---|
| `--skip-pr-workflow` | Push straight to the default branch of your fork, with no pull request and no pause |
| `--skip-monitoring-setup` | Leave out kube-prometheus. Saves a container image build, disk space and memory |

The terminal shows progress and errors. The full log of the run is in
`$DEMO_DIR/logs/`.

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

Then open <https://localhost:8080> and log in as `admin`.

`kubeaid-cli cluster test` does not apply to a local cluster: it runs Cilium
connectivity tests against a provisioned main cluster.

## 6. Clean up

```sh
kubeaid-cli cluster delete management --configs-directory "$DEMO_DIR"
```

`kubeaid-cli` asks before it deletes the K3D cluster, then asks again before
it deletes the K3D cluster's kubeconfigs and config. Add `--yes` to delete
both without asking.

`$DEMO_DIR` keeps the configuration and logs until you remove it. The branch
and files the bootstrap pushed to your fork stay there too; delete the fork,
or the `k8s/<cluster>` directory in it, when you are done.

## If something goes wrong

| Symptom | Cause and fix |
|---|---|
| `no config source: run kubeaid-cli config generate first` | `cluster bootstrap` was run without `--configs-directory "$DEMO_DIR"` |
| `useSSHAgent=true but SSH_AUTH_SOCK is unset` | The config was generated with an SSH agent present and bootstrap is running without one. Start the agent, or regenerate the config with `SSH_AUTH_SOCK` unset to use a key file |
| K3D cluster creation fails pulling `rancher/k3s:...` | No K3s image for that Kubernetes version. See [Pick a Kubernetes version K3s has](#pick-a-kubernetes-version-k3s-has) |
| `Permission denied (publickey)` while cloning or pushing | GitHub does not know the operator key. See [Git and SSH keys](git-ssh-keys.md) |

More recovery paths are in [Troubleshooting](troubleshooting.md).

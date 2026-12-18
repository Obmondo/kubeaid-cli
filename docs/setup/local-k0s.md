# Local k0s cluster

This guide installs a KubeAid cluster straight on a Linux machine, with
[k0s](https://k0sproject.io/). Unlike the [K3D guide](local-k3d.md), the
cluster isn't in Docker: it runs as a service, starts with the machine, sees
its devices (a USB stick plugged in later, a GPU), and upgrades in place.

Pick it for a cluster you keep, like a home server or a Raspberry Pi. Pick
[K3D](local-k3d.md) for a throwaway one, or on macOS.

The CLI installs k0s itself, with [k0sctl](https://github.com/k0sproject/k0sctl)
built in. You don't install `k0s` or `k0sctl`.

## Before you start

- 64-bit Linux on amd64 or arm64. k0s is tested on Ubuntu, Debian, RHEL,
  Rocky, Alpine and Flatcar. On a Raspberry Pi, use 64-bit Raspberry Pi OS or
  Ubuntu. Home Assistant OS can't host it: run Home Assistant on the cluster
  instead.
- 4 GB of memory and 10 GB free under `/var`, for k0s and what KubeAid runs.
- sudo. k0s installs as root, so the CLI asks for your password once. Run
  clusteraid as your own user, not with `sudo clusteraid`: it needs your SSH
  agent and leaves its files in your name.
- Docker, only to build kube-prometheus. With `--skip-monitoring-setup` the
  CLI doesn't need Docker.
- Nothing else on the machine using ports 6443, 9443, 8132, 2380 or 10250,
  like another Kubernetes. The CLI checks before it installs.
- The rest is as for K3D: `kubectl`, clusteraid and a GitHub account. See
  [Before you start](local-k3d.md#before-you-start).

## 1. Create the config repository

Same as for K3D: see [1. Create the config repository](local-k3d.md#1-create-the-config-repository).

## 2. Generate the configuration

```sh
export DEMO_DIR="$HOME/kubeaid-k0s"

clusteraid config generate --configs-directory "$DEMO_DIR"
```

Answer the questions as in the [K3D guide](local-k3d.md#2-generate-the-configuration),
except for these:

| Question | Answer |
|---|---|
| K8s version profile | Keep the default. See [Kubernetes versions](#kubernetes-versions) |
| Cloud provider | `local-k0s (k0s on this Linux machine)` |
| Who gets a kubeconfig for the cluster? | See [Reach the cluster from your LAN](#reach-the-cluster-from-your-lan) |

Unlike K3D, which is for throwaway clusters, k0s is also asked what the cloud
providers are, since it's a cluster you keep: whether it joins a NetBird mesh,
the security Apps (risk exposure monitoring starts on, Tetragon off), and
Obmondo support.

`local-k0s` is offered on Linux only. It writes the `local` provider with
`distribution: k0s`:

```yaml
cloud:
  local:
    distribution: k0s
```

### Kubernetes versions

k0s picks its Kubernetes version the way the cloud providers do: from the same
version profiles, into `cluster.k8sVersion`. k0s releases every Kubernetes
patch as `<version>+k0s.0`, and sometimes rebuilds it as `+k0s.1` for a fix of
its own: bootstrap installs the newest build of that version.

k0s releases each minor version from `.1`. If you pick Bleeding Edge, the
newest minor's `.0`, clusteraid moves it to the `.1` after you pick
`local-k0s`, and says so:

```text
  local-k0s runs Kubernetes v1.37.1: k0s releases each Kubernetes version from .1, not v1.37.0.
```

k0s releases a patch a few days after upstream. `config generate` picks the
newest patch k0s has released. If you set a newer one in `cluster.k8sVersion`
by hand, bootstrap stops before it installs anything:

```text
k0s hasn't released v1.36.9+k0s.0 yet: it releases each Kubernetes patch a few days after upstream. Set cluster.k8sVersion to an earlier patch
```

### Moving a K3D config to k0s

To run an existing K3D config on k0s, delete its K3D cluster first, while the
config still says K3D: `clusteraid cluster delete management`. Then add
`distribution: k0s` under `cloud.local`, set `cluster.k8sVersion` to a patch
k0s has released, and bootstrap again. k0s never uses or touches a K3D cluster.

## 3. Add the deploy keys

Same as for K3D: see [3. Add the deploy keys](local-k3d.md#3-add-the-deploy-keys).

## 4. Bootstrap

```sh
clusteraid cluster bootstrap --configs-directory "$DEMO_DIR"
```

The second step installs k0s. sudo may ask for your password first, on one
line. While k0sctl works, the spinner shows its current phase and how long
it's taken:

```text
● [2/3] Installing k0s on this machine
  ✓ Cloned kubeaid-config repo
  sudo password for you, k0s installs as root:
  ✓ Raised the inotify limits containerd needs, in /etc/sysctl.d/99-clusteraid-k0s.conf
  ⠼ Downloading k0s v1.36.8+k0s.0 for linux-amd64, about 250 MB [1m12s]
```

then:

```text
  ✓ k0s v1.36.8+k0s.0 is installed (2m 20s)
  ✓ The node is Ready (1m 26s)
```

k0sctl downloads the k0s binary for this machine's architecture once, into
`~/.cache/k0sctl`: reinstalls reuse it. The node is Ready once its images are
pulled. The rest is as for K3D: see [4. Bootstrap](local-k3d.md#4-bootstrap).

containerd needs more inotify instances than many desktops leave free. When
the limits are low, clusteraid raises them, now and at boot, in
`/etc/sysctl.d/99-clusteraid-k0s.conf`.

The k0sctl config the CLI installs with is `$DEMO_DIR/k0sctl.yaml`. Running
bootstrap again applies it again, which is how a changed LAN address reaches
the cluster.

## 5. Use the cluster

```sh
export KUBECONFIG="$DEMO_DIR/kubeconfigs/management/host.yaml"

kubectl get nodes -o wide
```

Without `--configs-directory`, the kubeconfig is
`~/.config/clusteraid/<cluster name>/kubeconfigs/management/host.yaml`.
`clusteraid cluster status` prints its path. On this machine,
`sudo k0s kubectl` works without one.

k0sctl is built into clusteraid, so you don't install it. If you want the
`k0sctl` binary anyway, it works with the config clusteraid saved:
`k0sctl apply --config "$DEMO_DIR/k0sctl.yaml"`.

The node is this machine. k0s runs as the `k0scontroller` service, as a
controller and worker in one, with etcd and its data under `/var/lib/k0s`.
Workloads run on it: it has no control-plane taint. Unlike k0s's single-node
mode, k0s can add hosts to it later (clusteraid doesn't do that yet). Volumes come from the
[OpenEBS LocalPV](https://openebs.io/docs/user-guides/local-storage-user-guide/local-pv-hostpath/hostpath-overview)
StorageClass, `openebs-hostpath`, the default one, on this machine's disk
under `/var/openebs/local`.

The Argo CD dashboard is as for K3D: see [5. Use the cluster](local-k3d.md#5-use-the-cluster).

### Reach the cluster from your LAN

The API listens on port 6443 on every interface of this machine, as on any
Kubernetes node. Only clients with a kubeconfig get in. If this machine faces
the internet, close port 6443 in its firewall.

To use the cluster from other machines, answer **This machine and others on
the LAN** and give the address they reach this machine on. The address goes
in the API certificate and in `kubeconfigs/management/lan.yaml`; give other
machines a copy of that file. `host.yaml` keeps pointing at `127.0.0.1`.

To change the address later, change `cloud.local.lanAddress` and run
bootstrap again. k0s restarts with the new certificate.

## 6. Upgrade

Set `cluster.k8sVersion` in `general.yaml`, then:

```sh
clusteraid cluster upgrade --configs-directory "$DEMO_DIR"
```

k0s upgrades in place: k0sctl replaces the binary and restarts k0s. Your
workloads restart with it; their data stays. Like every Kubernetes upgrade, it
goes one minor version at a time, and the CLI stops when `cluster.k8sVersion`
skips one:

```text
cannot skip minor versions : the cluster is at v1.35.12+k0s, so first upgrade to v1.36, and then continue minor by minor towards v1.37.4+k0s.0
```

## 7. Clean up

```sh
clusteraid cluster delete main --configs-directory "$DEMO_DIR"
```

`clusteraid` asks before it removes k0s from this machine, with the cluster's
data under `/var/lib/k0s`, then asks again before it deletes the kubeconfigs
and `k0sctl.yaml`. Add `--yes` to delete without asking. `cluster delete
management`, as for K3D, does the same.

These stay, and the closing panel lists them: volumes under
`/var/openebs/local`, the inotify limits in
`/etc/sysctl.d/99-clusteraid-k0s.conf` and the k0s downloads in
`~/.cache/k0sctl`. k0s recommends a reboot after it's removed.

The config repository, the deploy keys and `$DEMO_DIR` stay, as for K3D: see
[6. Clean up](local-k3d.md#6-clean-up).

## If something goes wrong

| Symptom | Cause and fix |
|---|---|
| `k0s runs on Linux only, and this machine runs darwin` | Use [K3D](local-k3d.md) on macOS |
| `sudo didn't take the password` | Your user can't use sudo, or the password was wrong. Run the CLI as a user who can |
| `sudo needs your password, but there's no terminal to ask on` | Run the CLI in a terminal, or let your user run sudo without a password |
| `port 6443 is taken, probably by another Kubernetes` | Another Kubernetes (k3s, microk8s, kind) runs on this machine. `sudo ss -ltnp sport = :6443` shows which. Stop it, or use [K3D](local-k3d.md) |
| `k0s on this machine wasn't installed by this config` | It's another clusteraid config's cluster, or one installed by hand. Delete it with `clusteraid cluster delete main` and that config's `--configs-directory`, or `sudo k0s reset` |
| `no node registered within 10m` | k0s's kubelet didn't start. `sudo journalctl -u k0scontroller` says why. `too many open files` there means the inotify limits are too low: `sudo sysctl -w fs.inotify.max_user_instances=8192` |
| The node never gets Ready on a Raspberry Pi | The memory cgroup is off. Add `cgroup_enable=memory cgroup_memory=1` to `/boot/firmware/cmdline.txt` and reboot |
| `k0s releases each minor version from .1` | `cluster.k8sVersion` is a `.0` patch. Set it to the `.1` patch the error names, or later |
| `k0s hasn't released … yet` | k0s releases each Kubernetes patch a few days after upstream. Set `cluster.k8sVersion` to an earlier patch, or wait |
| `nodes not Ready within 10m` | k0s is up, but its node isn't. `kubectl describe node` says why, often images that couldn't be pulled |
| k0sctl fails | The terminal shows its last lines, and the full output is in the log under `$DEMO_DIR/logs/`. With systemd, `sudo journalctl -u k0scontroller` has k0s's own log |

The rest is as for K3D: see [If something goes wrong](local-k3d.md#if-something-goes-wrong).

# Kubernetes version support

Every `cluster` command validates the Kubernetes version in `general.yaml`. It must:

- **start with `v`** — for example `v1.36.2`;
- be a **released** version, found in the [endoflife.date](https://endoflife.date/kubernetes) data baked
  into the binary (refresh it with `make fetch-k8s-eol`);
- be **`v1.35` or newer**, and **within the range supported for your provider**:

| KubeAid CLI | AWS · Azure · Hetzner (Cluster API) | Bare metal (KubeOne, deprecated) |
|---|---|---|
| `v0.34.x` | `v1.35` – `v1.37` | `v1.35` – `v1.36` |
| `v0.31.11` – `v0.33.x` | `v1.32` – `v1.36` | `v1.34` – `v1.36` |

**New clusters.** `config generate` asks for a Kubernetes version profile first, the same for every provider,
and preselects the second-newest minor (latest − 1): `v1.36` while `v1.37` is the newest. It offers the newest
upstream patches. A `local` cluster runs on K3s, which ships a few days after upstream: when K3s has no image for
the version picked, `config generate` writes the newest version K3s has before it, and says so. `cluster bootstrap`
accepts anything from `v1.35` up, except a version past its end-of-life date: `v1.35` reaches it on 2027-02-28.

**End-of-life versions.** The other commands (`upgrade`, `sync`, `recover`, `delete`, `test` and
`devenv create`) only warn, so a cluster that has fallen behind can still be recovered, deleted, or upgraded
one minor at a time. Before `v0.34.0`, every command refused an end-of-life version.

- **Cluster API clouds** — the Cluster API version your KubeAid release pins must support the Kubernetes
  version too. Use KubeAid `39.0.1` or newer: it pins Cluster API `v1.13.8`, which covers `v1.35` – `v1.37`.
  KubeAid `39.0.0` pins Cluster API `v1.11`, which stops at `v1.34` and can't bootstrap `v1.36` or newer.
- **Bare metal** — deprecated. Frozen at `v1.35` – `v1.36`: **KubeOne v1.14**, which won't be upgraded,
  stops at `v1.36`.
- **BYOH** — exactly the patch versions Platform9 publishes a Kubernetes bundle for, per
  Ubuntu release (`quay.io/platform9/byoh-bundle-ubuntu_<os>_x86-64_k8s:<version>`). In December 2026,
  within the `v1.35`+ range kubeaid-cli accepts: 22.04 `v1.35.6`, `v1.36.5`; 24.04 `v1.35.6`, `v1.35.11`,
  `v1.36.5`, `v1.36.7`; 26.04 `v1.35.11`, `v1.36.7`. Config validation asks the registry and lists the
  versions it has, unless `cloud.byoh.installKubernetes` is `false`.
- **KubePrometheus** — the newest release compatible with the Kubernetes version, unless
  `kubePrometheus.version` pins one. For `v1.35` – `v1.37` that's `v0.19.0`, which needs KubeAid `33.0.1`
  or newer: on an older KubeAid, pin `v0.18.0` (`v1.35` and `v1.36` only).
- **cgroup v2** — required on every node: kubelet `v1.35` and newer won't start on cgroup v1.

> **Maintainers:** update the table each release when the supported range, KubeOne version, or a pinned
> component changes.

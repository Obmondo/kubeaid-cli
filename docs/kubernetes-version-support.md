# Kubernetes version support

Every `cluster` command validates the Kubernetes version in `general.yaml`. It must:

- **start with `v`** — for example `v1.36.2`;
- be a **released** version, found in the [endoflife.date](https://endoflife.date/kubernetes) data baked
  into the binary (refresh it with `make fetch-k8s-eol`);
- be **within the range supported for your provider**:

| KubeAid CLI | AWS · Azure · Hetzner (Cluster API) | Bare metal (KubeOne, deprecated) |
|---|---|---|
| `v0.34.x` | `v1.32` – `v1.37` | `v1.34` – `v1.36` |
| `v0.31.11` – `v0.33.x` | `v1.32` – `v1.36` | `v1.34` – `v1.36` |

**End-of-life versions.** `cluster bootstrap` refuses a version past its end-of-life date, so a new cluster
starts on a supported one: as of December 2026 that's `v1.35` – `v1.37`. The other commands (`upgrade`,
`sync`, `recover`, `delete`, `test` and `devenv create`) only warn. A cluster that has fallen behind can
still be recovered, deleted, or upgraded one minor at a time out of end-of-life. Before `v0.34.0`, every
command refused an end-of-life version.

- **Cluster API clouds** — the Cluster API version your KubeAid release pins must support the Kubernetes
  version too. KubeAid `39.0.1` pins Cluster API `v1.13.8`, which covers `v1.37`. KubeAid `39.0.0` pins
  Cluster API `v1.11`, which stops at `v1.34` and can't bootstrap `v1.36` or newer.
- **EKS** — `v1.33` or newer, since workers bootstrap with nodeadm on Amazon Linux 2023.
- **Bare metal** — deprecated. Frozen at `v1.34` – `v1.36` by **KubeOne v1.14**, which won't be upgraded.
  `v1.34` is past end-of-life, so new bare-metal clusters start at `v1.35`.
- **KubePrometheus** — the newest release compatible with the Kubernetes version, unless
  `kubePrometheus.version` pins one. Its compatibility matrix is what sets the `v1.32` floor above. For
  `v1.35` – `v1.37` that's `v0.19.0`, which needs KubeAid `33.0.1` or newer: on an older KubeAid, pin
  `v0.18.0` (`v1.35` and `v1.36` only).
- **cgroup v1** — dropped in `v1.35`. On bare metal, `cluster upgrade` won't take a host still on cgroup v1
  past `v1.34`.

> **Maintainers:** update the table each release when the supported range, KubeOne version, or a pinned
> component changes.

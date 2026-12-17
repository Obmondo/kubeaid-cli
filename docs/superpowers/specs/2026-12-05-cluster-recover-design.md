# `clusteraid cluster recover`: design

Status: the steps (sections 0–10 and the other kinds) were locked on 2026-12-05, and so were database restores (through the PR) and the backups bootstrap turns on. The remaining questions were answered on 2026-12-07. On 2026-12-15 etcd snapshot backups moved to a peer (TODO below), and the four decisions from the design review were answered. Nothing is built yet; the bugs the review found were all fixed and merged by 2026-12-16. On 2026-12-17 the drill safeguards and a KubeAid version check were added. The CLI is now ClusterAid (command `clusteraid`; it was kubeaid-cli), and this doc uses the new names. All names and addresses below are examples.

## Why

No KubeAid cluster has been fully recovered from its backups yet. `cluster recover` works only on AWS and Azure today: it rebuilds the cluster and restores the newest Velero backup through the API. On Hetzner and bare metal it panics on the missing `disasterRecovery` config. Recovery has to work on every provider where we run the control plane. It has to restore each database the way that database is backed up. And git has to stay the only record of what runs. Today's backups have gaps too: the CLI never turns on the sealed-secrets key backup, so a cluster has one only if someone turned it on by hand.

## Goals

- The CLI checks the cluster. Then the operator (the person running the CLI) picks one of four kinds:
  - **Disaster recovery**: the whole cluster is gone. Rebuild it, then restore volumes and databases.
  - **Control plane lost**: etcd has no quorum, but workers and disks are fine. Restore etcd from its snapshot.
  - **Restore in place**: the cluster is running. Restore the databases the operator picks.
  - **Drill**: build a throwaway copy from the backups while the live cluster keeps running.
- Backups live in any S3 store, in two buckets with their own keys.
- The restore type is picked per database: point in time, dump or empty.
- Network and storage must be Healthy before anything is restored.
- Every change to the cluster goes through kubeaid-config: one commit starts the restore, and a second goes back to normal.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../../images/cluster-recover-flow-dark.svg">
  <img alt="Design, nothing built yet: clusteraid cluster recover, a disaster recovery end to end. On the operator's machine, clusteraid reads general.yaml and secrets.yaml, checks the cluster, and the operator picks a kind. The CLI reads the SealedSecrets in kubeaid-config in git, downloads the daily key backups from the demo-sealed-secrets bucket, and lists restore points in the demo-backups bucket: velero for volume data, cnpg revision folders for point-in-time Postgres backups, and cnpg logical_backups for dumps. It pushes commit 1, the recovery settings, as a pull request the operator merges. It starts a k3d management cluster where Cluster API builds the cluster, puts the sealed-secrets keys in before the controller starts, and runs clusterctl move. In the rebuilt demo-cluster, Argo CD pulls kubeaid-config and is the only thing that creates what runs, in six waves that each wait for Healthy: network, secrets, storage, volumes with the Velero restore, databases restored by CloudNativePG from barman or from a dump, and the rest. Velero and CloudNativePG read the backups bucket. The CLI's only direct writes to the cluster are the keys, and deleting the databases and volumes the operator picked. Commit 2 then goes back to normal and the CLI reports." src="../../images/cluster-recover-flow.svg">
</picture>

## Non-goals

- Restoring Kubernetes objects with Velero. Argo CD recreates them from git. Velero brings back volume data only, never database volumes.
- etcd snapshots for disaster recovery, drills or restore in place. A snapshot brings back the old nodes and Machines.
- Encrypting the key backups and etcd snapshots. In v1 the key backup stays as today, gzipped and uploaded, and etcd snapshots aren't encrypted either. Both get fixed together later, with the security work, because a snapshot holds the sealed-secrets keys too and encrypting only one protects nothing (2026-12-07).
- Upgrade and security. They are planned next, per provider.

## Must not happen

- A drill writes to the live buckets, DNS or alerting.
- The old cluster still runs while its replacement restores. It would sync commit 1 and write into the new backup folders.
- Argo CD creates an empty database before the restore runs, or an app starts on its database before the dump is loaded.
- Data is lost without warning. Every restore point and loss window is on screen before anything is deleted.
- Credentials are printed, or committed without sealing.
- Keys or secrets the CLI downloads stay on the operator's disk after the run.

## Decided

| Decision | Detail |
|---|---|
| Steps | Sections 0–10 and the other kinds below, locked 2026-12-05. |
| Changes go through git | Commit 1 sets the recovery settings: the Velero restore, the read-only bucket, the database settings and the new etcd snapshot folder. Commit 2 removes them and keeps the new backup folder. The CLI edits values files with yq, as `cluster upgrade` does, so it needs no Helm rendering. |
| Database restores | Through the PR, with three rules: check point in time before offering it, one failed database never stops the others, prove restores in drills (2026-12-05). See "Database restore" below. |
| Backup credentials | Saved in `secrets.yaml` when bootstrap sets backups up. Recovery uses the same, and asks only for what's missing (2026-12-07). Never opened from git. |
| Backups at bootstrap | When the operator turns backups on, bootstrap asks for two buckets and turns on the sealed-secrets key backup and a nightly Velero backup (2026-12-05). etcd snapshots come from a peer's work (TODO below). NetBird's and Keycloak's databases back up into the Velero bucket under `cnpg/`, so no third bucket is asked for (2026-12-07). See "Backups at bootstrap" below. |
| Buckets | Any S3 store. Two buckets, each with its own keys: the backups bucket (Velero and the CLI's own databases) and the sealed-secrets bucket. |
| Reaching the buckets | The CLI assumes the operator's machine and the new cluster can reach every bucket and kubeaid-config. Making that true (a public address, NetBird) is set up outside the CLI (2026-12-05). |
| Volumes | Velero restores PVC data, never database volumes, with its data mover on every provider; bootstrap turns it on. hcloud volumes can't be snapshotted (to confirm), so v1 doesn't restore them and they start empty (2026-12-07). |
| Databases | Picked per database. Postgres (CNPG) offers point in time or a dump. MongoDB offers its dumps (kubeaid-addons backs it up with mongodump). MariaDB and MySQL offer dumps once KubeAid templates them. |
| Readiness | CNI and CSI (Rook Ceph included) must be Healthy before any restore. |
| etcd snapshots | A peer is building the etcd snapshot backups (2026-12-15). For now they're gzipped, not encrypted, and protected only by their bucket's access key and secret. "Control plane lost" reads them from wherever that work puts them (TODO below). |
| Drills | Only the restore waves run (network, secrets, storage, volumes, databases); apps stay off. The copy uses its own API address (the new load balancer's IP, no DNS) and its own NetBird registration, with no Obmondo agent, external-dns or alerts. Bare-metal clusters drill on Hetzner cloud servers, which proves the data restores but not the bare-metal rebuild (2026-12-07). Automatic sync is off in the copy and the CLI syncs each wave itself; cert-manager in the copy uses self-signed issuers; cleanup deletes the throwaway branch too (2026-12-17). |
| Replacement servers | Disaster recovery on bare metal supports new servers. The operator puts them and the failover IP in `general.yaml`, and commit 1 updates only those entries in values-capi-cluster, values-rook-ceph and values-kubelet-csr-approver with yq. Same provider and location only in v1 (2026-12-07). |
| Databases in scope | v1 restores the databases kubeaid-addons sets up. Others (an app's own Postgres, Zalando clusters) are listed as "not handled", and their apps wait until the operator picks "start empty" or restores them by hand (2026-12-07). |
| AWS and Azure | AWS moves to the same S3-with-keys setup as every provider, trading IAM roles for fixed keys; bucket names in `cloud.disasterRecovery` carry over. Azure keeps Blob storage in v1 (2026-12-07). |
| Restore in place | Databases only in v1; volumes later (2026-12-07). |
| Backup encryption | None in v1. The key backup stays as today, gzipped and uploaded, and etcd snapshots aren't encrypted. Both are fixed together later, with the security work; until then each bucket's keys are the only lock (2026-12-07). |
| New machine | Recovery checks `secrets.yaml`. If it's missing, the CLI asks for everything it should hold; if it's there, only for what's missing. Nothing is opened from git, and recovery never makes up a secret, because a new one wouldn't match the restored data (2026-12-07). |
| Old cluster off | Before disaster recovery's commit 1, the CLI checks the old nodes through the provider API. If any still run, it lists them and powers them off once the operator types the cluster name. If the API doesn't answer, the operator types the cluster name to confirm the nodes are off. "Control plane lost" runs the same check before it restores etcd (2026-12-15). See 6b. |
| Drill keys | A drill asks for read-only keys for each bucket, and the CLI seals them into the drill's copy in place of every live bucket key. A backup job that still runs in the copy then fails instead of writing to the live buckets. The drill still turns backups off (2026-12-15). |
| Backup alerts | When bootstrap turns backups on, it also turns on an alert for each: CNPG's own backup rules (KubeAid ships them off), the age of the newest sealed-secrets key backup, and Velero's backup age where KubeAid has no alert yet. The rules live in KubeAid's charts; the CLI switches them on (2026-12-15). Alerts for etcd snapshots come with the peer's work. |
| Bugs found in the review | Fixed ahead of the build, each as its own change (2026-12-15), and all merged by 2026-12-16: the sealed-secrets key restore, merge detection, the two AWS backup templates, and the kubeaid-addons dump job defaults. See the plan below. |
| KubeAid version | Before anything changes, recover and drills check `forkURLs.kubeaid.version` against the oldest KubeAid release ClusterAid works with, today the first whose velero chart loads the plugins. An older cluster stops there, with the release to move to; the move is a normal reviewed PR (2026-12-17). See section 0. |

## Approaches considered

- **How restores reach the cluster.**
  - (A) The CLI renders and applies the objects itself. This needs a `helm template` render that matches Argo CD exactly, and the cluster drifts from git.
  - (B) Through git, in two commits. Each change can be reviewed, and Argo CD stays the only writer of what should run. The CLI itself only puts the keys in and deletes the databases and volumes the operator picked. **Picked.**
  - (C) Git for the settings, the CLI for one-shot objects such as the Velero Restore. Fewer merges, but two writers.
- **Who takes etcd snapshots.**
  - The CLI: rejected, because it only runs when someone runs it.
  - A plain `etcdctl` CronJob: it can encrypt, but snapshots hourly at best.
  - A KubeAid chart with etcd-backup-restore: full plus delta snapshots, so about a minute of loss. **Picked.**

## The prompts, section by section

The screens use the CLI's own style: huh forms, `printBox` summaries, and the merge box from `pkg/utils/git/pr.go`. Boxes are drawn open on the right here; the CLI closes them. The example is a Hetzner bare-metal cluster named `demo-cluster`.

### 0. Before the questions

The config comes from `~/.config/clusteraid/demo-cluster/configs` (via `--cluster-name`) or from `--configs-directory`, as for every command. If `general.yaml` is missing (the laptop is gone, or another operator runs this), the CLI offers to fetch the copy bootstrap already commits as `clusteraid.general.yaml` (task 4). A cluster last bootstrapped before the rename has it as `kubeaid-cli.general.yaml`, so the CLI falls back to that name. Today every `cluster` command refuses to start without local config, so recover needs that gate opened. The folder in kubeaid-config can differ from the cluster name; if it isn't found, the CLI asks for it. Then the CLI checks `secrets.yaml`. If it's missing, the CLI asks for everything it should hold; if it's there, only for what's missing. That covers the provider credentials (on the same screens as `config generate`), the bucket keys, and the secrets bootstrap generated: NetBird's datastore key, relay and TURN passwords, and with managed Keycloak its admin password and NetBird's client secret. Recovery never makes up a secret, because a new one wouldn't match the restored data.

```text
 Recover · cluster config

 ┃ No general.yaml for demo-cluster here. Fetch it from kubeaid-config?
 ┃ Repository
 ┃ > git@github.com:demo-org/kubeaid-config.git
 ┃ Found
 ┃   k8s/demo-cluster/clusteraid.general.yaml, committed 2026-11-30
```

Then, for each value `secrets.yaml` lacks:

```text
 Recover · secrets.yaml

 ┃ secrets.yaml has no netbird.datastoreEncryptionKey.
 ┃ Bootstrap generated it, and NetBird's restored data is encrypted with it.
 ┃ Paste it from your copy of secrets.yaml or your password store
 ┃ > ••••••••••••
 ┃   I don't have it: make a new one (NetBird can't read its restored data)
```

Last, the CLI checks `forkURLs.kubeaid.version` in `general.yaml`. ClusterAid no longer writes Velero's plugin images: KubeAid's velero chart loads them, but only from the release that added this. A cluster still on an older KubeAid release would get Velero with no plugin, and the restore couldn't read any backup. So the CLI stops before changing anything and names the release to move to. That move is a normal reviewed PR, best made long before a disaster.

### 1. What happened

The CLI checks the cluster first, then suggests a kind. On cloud providers it checks through the provider API; on bare metal, over SSH.

```text
╭─ Cluster check: demo-cluster
│  API server      https://203.0.113.10:6443   no answer (30s)
│  Control plane   cp-1 ✗   cp-2 ✗   cp-3 ✓ (SSH)
│  Workers         4 of 4 answer (SSH)
╰─

 Recover · what happened                                          Step 1/5

 ┃ What do you need?
 ┃   Disaster recovery    rebuild the whole cluster from backups
 ┃ > Control plane lost   bring etcd back from its snapshot; workers stay  (suggested)
 ┃   Restore in place     the cluster runs; restore some databases
 ┃   Drill                build a throwaway copy to prove the backups restore
```

If etcd still has quorum, the CLI refuses "control plane lost":

```text
✗ etcd still has quorum (2 of 3 members answer). A snapshot restore rolls the whole
  cluster back. Replace the broken control-plane node instead (see docs/recovery.md).
```

### 2. Backup buckets

The sealed-secrets bucket comes first because the keys in it open every SealedSecret. Answers are filled in from `general.yaml` and `secrets.yaml` where they exist. Anything typed is saved to `secrets.yaml`.

```text
 Backups · sealed-secrets bucket                                  Step 2/5

 ┃ Endpoint
 ┃ > https://s3.example.com                          from general.yaml
 ┃ Bucket
 ┃ > demo-sealed-secrets                             from general.yaml
 ┃ Access key ID
 ┃ > ••••••••••••                                    from secrets.yaml
 ┃ Secret access key
 ┃ > ••••••••••••

✓ 14 keys downloaded (newest 2026-12-01)
✓ 37 of 37 SealedSecrets in k8s/demo-cluster open with them

 Backups · backups bucket                                         Step 2/5

 ┃ Endpoint
 ┃ > https://s3.example.com                          from general.yaml
 ┃ Bucket
 ┃ > demo-backups                                    from general.yaml
 ┃ Access key ID
 ┃ > ••••••••••••                                    from secrets.yaml
 ┃ Secret access key
 ┃ > ••••••••••••
```

If a SealedSecret doesn't open, for example because it was sealed after the newest key backup, the CLI names it. The operator then picks: carry on without it, or stop. A database that backs up to some other bucket gets the same four questions when `secrets.yaml` doesn't have its keys.

Which S3 credentials each kind needs (every bucket has its own endpoint and keys):

```text
 Disaster recovery: 2 buckets
 ├─ 1 sealed-secrets bucket   from secrets.yaml, or typed
 │    └─ key backups   the keys go into the new cluster before sealed-secrets starts
 ├─ 2 backups bucket          from secrets.yaml, or typed
 │    ├─ velero/       volume backups
 │    └─ cnpg/         NetBird's and Keycloak's databases
 └─ + any other bucket a database backs up to: typed if secrets.yaml lacks it

 Drill: the same buckets, with read-only keys
 └─ sealed into the drill's copy in place of the live keys, so nothing there can write

 Control plane lost: the bucket holding the etcd snapshots (TODO: set by the etcd backup work)
 └─ snapshots only; a snapshot brings back every Secret, the sealed-secrets keys included

 Restore in place: 1 bucket
 └─ 2 backups bucket          from secrets.yaml, or typed
```

### 3. What the backups hold

This is read-only and asks nothing.

```text
╭─ Backups for demo-cluster
│  Volumes    nightly-20261205010012   2026-12-05 01:00   10 volumes
│             nightly-20261204010009   2026-12-04 01:00   10 volumes
│  keycloak   Postgres   point in time ✓ 2026-11-28 01:00 → 2026-12-05 10:41
│                        dumps 2026-12-05 02:00, 2026-12-04 02:00, …
│  harbor     Postgres   point in time ✓ 2026-11-28 01:00 → 2026-12-05 10:40
│  demo-app   MongoDB    dumps 2026-12-05 03:00, 2026-12-04 03:00, …
│  etcd       full 2026-12-05 10:00, deltas to 10:41
│
│  ⚠ Made inside the cluster, not in git (new values after a rebuild):
│    harbor/harbor-core secretKey
╰─
```

✓ means the point-in-time check passed: no WAL gap between the base backup and the newest WAL, and the backup's Postgres version matches the image. A failed check shows ✗ and the reason, and the newest dump becomes that database's default.

Volume backups whose data never left the cluster (plain CSI snapshots on Rook Ceph or ZFS LocalPV) are lost with it. The inventory marks them ✗ for disaster recovery and drills. A database with no backup at all is shown as such, and starts empty.

The ⚠ list needs a running cluster, so it only shows for restore in place and drills. That makes a drill the place to catch these secrets, before a real disaster.

### 4. Volumes

```text
 Restore · volumes                                                Step 3/5

 ┃ Restore volumes from
 ┃ > nightly-20261205010012   2026-12-05 01:00 UTC   (newest)
 ┃   nightly-20261204010009   2026-12-04 01:00 UTC
 ┃   Don't restore volumes
 ┃
 ┃ Namespaces (database volumes are never included)
 ┃ [x] grafana     2 volumes
 ┃ [x] harbor      1 volume
 ┃ [x] demo-app    3 volumes
 ┃ [x] loki        4 volumes
```

Each namespace opens to its volumes, each marked: restored; starts empty (KubeAid's Velero skips rabbitmq, redis, MongoDB replica-set and OpenSearch volumes); or can't be restored (its data never left the cluster). The report repeats the list.

### 5. Databases, one screen each

```text
 Restore · databases (1 of 3)                                     Step 4/5

 ┃ keycloak (Postgres, namespace keycloak): restore from
 ┃ > Point in time, latest          2026-12-05 10:41:07 UTC
 ┃   Point in time, pick a time …
 ┃   Dump                           2026-12-05 02:00 UTC
 ┃   Older dump …
 ┃   Start empty
```

- "Point in time" is the default only when its check passed (section 3); otherwise the newest dump is.
- "Point in time, latest" sets no target time, so CNPG replays all the WAL there is. The window starts at the end of the oldest base backup, not at its start.
- "Pick a time" asks for a UTC time and checks that it falls inside the window.
- "Same time as the volumes" only appears for apps that also have volumes, such as harbor. Keycloak has none, so its screen above doesn't offer it.
- Restore in place adds "Leave as is" and makes it the default.

### 6. Confirm

```text
╭─ Recovery plan
│  Kind        Disaster recovery: rebuild demo-cluster on Hetzner
│  Volumes     nightly-20261205010012, 4 namespaces       loses after 01:00
│  keycloak    point in time, latest                      loses after 10:41
│  harbor      same time as the volumes                   loses after 01:00
│  demo-app    dump 2026-12-05 03:00                      loses after 03:00
│  Merges      2 (3 if the API address changes)
│  Plan file   ~/.config/clusteraid/demo-cluster/configs/recovery-plan.yaml
╰─

 ┃ Start the recovery?
 ┃   Yes     > No
```

- Anything that deletes data (restore in place, control plane lost) makes the operator type the cluster name instead of picking Yes or No.
- On a rerun, the CLI finds `recovery-plan.yaml`, shows this box and asks only "Use this plan?".
- `--yes` skips that question too, for CI.
- The plan file names exact backups and UTC times, never "newest", so a rerun restores what the pull request showed. "Point in time, latest" is the one exception: it means all the WAL there is.

### 6b. The old cluster is off (disaster recovery)

Before commit 1, the CLI checks the old nodes through the provider API. A node that still runs would sync commit 1 and write into the new backup folders.

```text
╭─ Old nodes: demo-cluster (Hetzner API)
│  cp-1, cp-2   off
│  cp-3         running
│  4 workers    running
╰─

 ┃ 5 old nodes still run. They would sync commit 1 and write into the
 ┃ new backup folders. Type demo-cluster to power them off
 ┃ > demo-cluster
✓ 5 nodes powered off
```

If the provider API doesn't answer, the CLI can't see the nodes. The operator powers them off another way and types the cluster name to confirm they're off. "Control plane lost" runs the same check before it restores etcd (see "What changes per kind").

### 7. Commit 1: recovery settings

```text
→ Commit 1: recovery settings (k8s/demo-cluster)
    recovery-plan.yaml                  added
    argocd-apps/values-keycloakx.yaml   recover from revision 3; new backups go to revision 4
    argocd-apps/values-harbor.yaml      recover to 01:00; new backups go to revision 2
    argocd-apps/values-demo-app.yaml    restore the 03:00 dump
    argocd-apps/values-velero.yaml      bucket read-only; restore nightly-20261205010012
    argocd-apps/values-etcd-backup.yaml new snapshot folder (revision 2); one etcd history per folder
✓ Pushed kubeaid-demo-cluster-1764932561

╭─
│ Open and merge in your browser:
│ https://github.com/demo-org/kubeaid-config/compare/main...kubeaid-demo-cluster-1764932561
│
│ Press ENTER once merged  •  Ctrl+C to abort
╰─
>
```

The harbor change uses the keys kubeaid-addons already has, plus the new `targetTime` (task 11):

```diff
 global:
   postgresql:
     instanceName: harbor
-    revision: 1
+    revision: 2
+    recover:
+      enabled: true
+      revision: 1
+      targetTime: "2026-12-05T01:00:00Z"
```

Commit 1 also turns off automatic sync for each app whose volumes or database get restored, because Velero skips a volume that already exists and only warns. Commit 2 turns it back on.

With `--skip-pr-workflow`, the CLI pushes straight to the default branch and carries on.

### 8. Rebuild (disaster recovery and drill)

This is today's flow, unchanged:
1. A k3d management cluster starts.
2. Cluster API builds the cluster.
3. The sealed-secrets keys go in before the controller starts.
4. `clusterctl move` hands Cluster API over to the new cluster.

If the API address changed, today's extra Cilium commit and its merge box come here. In a drill, that edit goes into the drill's folder and is pushed to its throwaway branch, with no merge box; the live cluster's folder is never touched.

### 9. Apps, one wave at a time

```text
→ Apps, one wave at a time (each waits for Healthy)
  ✓ 1 network     cilium, ccm-hetzner                      Healthy     1m10s
  ✓ 2 secrets     sealed-secrets, cert-manager             Healthy     0m50s
  ✓ 3 storage     rook-ceph                                Healthy     6m40s
  ✓ 4 volumes     velero, restore nightly-20261205010012   Completed  14m02s
  ✓ 5 databases   cloudnative-pg, keycloak, harbor, …      Healthy     9m30s
  → 6 the rest    22 of 34 Healthy
```

On Hetzner the cloud controller (ccm-hcloud or ccm-hetzner) joins wave 1, because nodes keep a NoSchedule taint until it runs and nothing else would schedule. Rook Ceph is a single Argo CD app (operator, cluster and CSI drivers together), so wave 3 waits on that app.

In a drill every app in the copy has automatic sync off, so nothing starts on its own. The CLI syncs each wave itself, and in the databases wave only the database objects, so the apps stay stopped.

If a wave times out, the CLI asks:

```text
 ┃ storage: rook-ceph isn't Healthy after 20m (HEALTH_WARN, 2 OSDs down)
 ┃ > Keep waiting 20m more
 ┃   Skip it (restores that need storage will fail)
 ┃   Stop (run the same command again to continue)
```

### 9b. When a database restore fails

Databases restore side by side. One failure never stops the others, and only the failed database's own app waits; the other apps carry on. The CLI shows why it failed and asks:

```text
 ┃ keycloak: point-in-time restore failed after 12m
 ┃   CNPG: WAL file 000000010000000A000000F3 not found in the backup bucket
 ┃ The other databases carry on. What now for keycloak?
 ┃ > Retry the same restore              no merge, or one commit if the folder must move
 ┃   Recover as far as the WAL goes (to 2026-12-04 22:13 UTC)       one more commit
 ┃   Use the newest dump instead (2026-12-05 02:00 UTC)             one more commit
 ┃   Start it empty                                                 one more commit
 ┃   Leave it for now (keycloak stays down; rerun later as restore in place)
 ┃   Stop here (run the same command again to continue)
```

- Retry: the CLI deletes the failed database and its volumes, and Argo CD recreates it from the same git settings. If the failed attempt already wrote to the new backup folder, the retry needs another folder, which is one commit.
- As far as the WAL goes: as for Retry, but one commit drops the target time, so CNPG replays up to the gap. The screen shows the time that reaches.
- Newest dump or empty: the CLI deletes the failed database and its volumes, as for Retry, because CNPG reads its start-up settings only when a database is created. One commit switches that database's settings, moves its backup folder if the attempt wrote to it, and records in git what was really restored.
- Leave it: the report flags it, and commit 2 keeps its recover settings so a later restore in place picks it up.

### 10. Commit 2 and the report

```text
→ Commit 2: back to normal (k8s/demo-cluster)
    recovery-plan.yaml                  removed
    argocd-apps/values-keycloakx.yaml   recover settings removed; backups stay on revision 4
    argocd-apps/values-velero.yaml      bucket read-write; restore removed
    … then the same merge box

╭─ Recovered demo-cluster (backups not yet proven)
│  Took        1h12m
│  Volumes     10 restored, as of 2026-12-05 01:00 UTC
│  keycloak    as of 10:41:07 UTC   new backups: revision 4
│  harbor      as of 01:00 UTC      new backups: revision 2
│  demo-app    dump of 03:00 UTC
│  Commits     a1b2c3d recovery settings · e4f5a6b back to normal
│  Check       harbor-core secretKey is new: re-enter registry credentials in Harbor
│  Backups     first runs tonight: velero 01:00, databases 02:00, keys 04:05
│  Expires     nightly-20261205010012 on 2027-01-04 (Velero keeps dailies 30 days)
╰─
```

Until each backup has run once in the new cluster, the report says "backups not yet proven"; the backup alerts catch one that never runs. The report also says when the backup it restored from expires.

### What changes per kind

| Kind | Differences from the flow above |
|---|---|
| Restore in place | No rebuild, and no volumes step in v1. If a touched app syncs automatically, a separate commit before commit 1 turns that off, and the CLI syncs root and checks the app before pushing commit 1. Otherwise the running database would pick up the new backup folder and spoil it before the CLI deletes it. Commit 2 turns automatic sync back on. After the typed confirm, the CLI deletes each picked database and its volumes, syncs the app, and waits for Healthy. The app is down from the delete until the restore finishes. |
| Drill | The CLI asks for a name (screen below) and renders `k8s/demo-cluster-drill` on a throwaway branch, with the drill's folder and that branch in every Argo CD app. A plain copy won't do: each app has the live folder and the default branch written into it. The turn-offs below are edits to that copy's values. Every app in the copy has automatic sync off (section 9), and cert-manager's issuers are self-signed, because the live ones would order certificates for the live hostnames: DNS-01 writes into the live zone, and Let's Encrypt allows only 5 duplicate certificates a week. Only the restore waves run; apps stay off. A bare-metal cluster's drill runs on Hetzner cloud servers, with storage classes mapped to hcloud's. Commit 1 goes to that branch with no merge box. There is no commit 2. The run ends with "Delete the drill cluster now?", and that cleanup also deletes the throwaway branch. Section 2 asks for read-only keys, which the CLI seals into the copy in place of every live bucket key. The copy's API answers only the operator's address, and every cloud resource the drill makes carries its name, so the cleanup finds them all. |
| Control plane lost | No volumes, databases or commits; the snapshot folder stays, because the restored etcd carries on the same history. After the credentials for the bucket holding the snapshots comes a snapshot box: "newest full 10:00, deltas to 10:41:20; the cluster comes back as of 10:41:20". Then "Restore on which control-plane node?". The other old control-plane nodes are checked and powered off as in 6b, and then comes the typed confirm. After the restore, Cluster API replaces the other control-plane nodes. These screens are provisional until the procedure has been tested. |

```text
 Drill · throwaway copy                                           Step 1/5

 ┃ Name for the drill cluster
 ┃ > demo-cluster-drill
 ┃
 ┃ demo-cluster is bare metal, so the drill runs on Hetzner cloud servers.
 ┃ That proves the data restores, not the bare-metal rebuild.
 ┃ Runs only network, secrets, storage, volumes and databases. Apps stay off,
 ┃ so nothing writes to live buckets, sends mail or runs cron jobs.
 ┃ Its own API address (the new load balancer's IP) and NetBird registration.
 ┃ Off: writing backups (Velero, Postgres, MongoDB dumps, etcd, sealed-secrets keys),
 ┃ external-dns, alerts, the Obmondo agent, automatic sync (the CLI syncs each wave).
 ┃ Certificates are self-signed, so none is ordered for the live hostnames.
 ┃ Bucket keys in the copy are read-only, so a backup that still runs fails.
 ┃ Go on?
 ┃ > Yes     No
```

## Database restore: through the PR (decided)

Picked on 2026-12-05: through the PR, with the rules in sections 3, 5 and 9b. The comparison below is kept as the record. Either way, a recreated Postgres database with backups on needs a new backup folder in git (`revision` + 1), because a new database refuses to archive into a folder that already holds backups. So git can't be skipped; the choice was who creates the database.

```text
 Through the PR
 picker
 │
 v
 commit 1: recover settings + new backup folder        (same commit as the Velero lines)
 │ merge
 v
 Argo CD creates each database from git
 │  point in time: born from the backup (CNPG bootstrap.recovery)
 │  dump:          born empty; the app stays stopped until a kubeaid-addons Job loads the dump
 v
 commit 2: recover settings removed, new folder stays  (same commit as the Velero lines)
```

```text
 Inside the CLI
 picker
 │
 v
 commit: new backup folder only
 │ merge
 v
 the CLI creates each database itself, before Argo CD syncs the app
 │  point in time: the CLI writes the CNPG Cluster with bootstrap.recovery
 │  dump:          Argo CD creates it empty, then a CLI Job loads the dump
 v
 Argo CD syncs the app and adopts the database (told to ignore the bootstrap fields)
```

| | Through the PR | Inside the CLI |
|---|---|---|
| Extra merges, disaster recovery and drills | none: the database lines ride on commits 1 and 2 | none |
| Merges, restore in place | 2, or 3 if the app syncs automatically | 1, or 2 if the app syncs automatically |
| Who creates databases | only Argo CD | the CLI, then Argo CD adopts them |
| Must match what the chart renders | no | yes: name, storage, image and the backup object store, or Argo CD fights it |
| What the PR shows | which database goes back to which time | a folder bump |
| Per-engine work | KubeAid charts | CLI code |

- To test on the PR route: CNPG must accept Argo CD writing the normal spec back onto a restored database (commit 2).
- MongoDB dumps need no folder bump.
- KubeAid doesn't template MariaDB or MySQL today; they take the PR route too once it does.

## Backups at bootstrap

Today the CLI sets up backups only on AWS and Azure. `config generate` gets an optional backups step for every provider:

```text
 Backups (optional)

 ┃ Set up backups now?
 ┃ > Yes     Not now (cluster recover will have nothing to restore)
 ┃
 ┃ Backups bucket (volumes, and the NetBird and Keycloak databases)
 ┃ Endpoint            > https://s3.example.com
 ┃ Bucket              > demo-backups
 ┃ Access key ID       > ••••••••••••
 ┃ Secret access key   > ••••••••••••
 ┃
 ┃ Sealed-secrets bucket (key backups)
 ┃ Endpoint            > https://s3.example.com
 ┃ Bucket              > demo-sealed-secrets
 ┃ Access key ID       > ••••••••••••
 ┃ Secret access key   > ••••••••••••
```

What goes where:

```text
 demo-backups
 ├─ velero/                        Velero, in its own folder
 └─ cnpg/
    ├─ <instance>/revision-N/      point in time: base backups and WAL
    └─ <scope>/logical_backups/    nightly dumps (kubeaid-addons' own layout)

 demo-sealed-secrets
 └─ <YYYYMMDD>.gz                  sealed-secrets keys, gzipped (not encrypted in v1)
```

- Endpoints and bucket names go into `general.yaml`; the keys go into `secrets.yaml`. Recovery reads the same files and asks only for what's missing.
- ClusterAid writes only Velero's storage locations (`provider: aws` and the endpoint, for any S3 store). KubeAid's velero chart loads the plugin that provider names, so no plugin version lives in the CLI.
- The CLI tells the operator to keep a copy of `secrets.yaml` outside the laptop, such as in a password store. Recovery on another machine asks for its values, and the secrets bootstrap generated can't be made up again.
- Bootstrap seals the bucket keys into kubeaid-config. It then turns on the sealed-secrets key backup, a nightly Velero backup with the data mover, and point-in-time backups plus nightly dumps for the NetBird and Keycloak databases it sets up, each with an alert (see Decided). Today the CLI never turns the key backup on (it doesn't set the chart's `backup.enabled`), NetBird's backups are switched off in the CLI's values, and Keycloak's use the chart's AWS-only defaults.
- Each database gets its own folder under `cnpg/`. Two databases in one folder would archive into the same `revision-N` and break each other's backups.
- Other apps' databases stay set per app, in each app's values. If one backs up to either of these buckets, recovery reuses those keys; otherwise it asks.

## Per provider

| Provider | Disaster recovery | Control plane lost | Restore in place | Drill | Storage wave |
|---|---|---|---|---|---|
| AWS | partly built today | yes | yes | yes | EBS CSI (not wired yet) |
| Azure | partly built today (Blob) | yes | yes | yes | Azure Disk CSI |
| Hetzner cloud | new | yes | yes | yes | hcloud CSI (volumes not restored in v1) |
| Hetzner bare metal | new | yes | yes | on Hetzner cloud servers | Rook Ceph or ZFS LocalPV |
| Hetzner hybrid | new | yes | yes | on Hetzner cloud servers | as bare metal |
| EKS, AKS | refused | n/a (managed etcd) | yes | refused | none |
| KubeOne bare metal | refused | refused | yes | refused | none |
| Local (k3d) | refused | refused | refused | refused | none |

## Plan, in build order

Task numbers match the session task list.

1. **Bug fixes, ahead of the build** (2026-12-15), each its own change: the sealed-secrets key restore (23), merge detection by content (24), the two AWS backup templates (27), the kubeaid-addons dump job defaults (28); later also the no-change `cluster upgrade` rerun and three Velero fixes: the AWS `extraEnvVars` list, `useSecret: false` on AWS, and the plugins, now loaded by KubeAid's velero chart (30, 33, 34). Done: all merged by 2026-12-16.
2. **Groundwork:**
   - refuse unsupported providers clearly (3);
   - let recover start without local config, from the `clusteraid.general.yaml` bootstrap already commits, or the older `kubeaid-cli.general.yaml` (4);
   - stop early when `forkURLs.kubeaid.version` is older than the KubeAid release ClusterAid needs (36);
   - the two buckets, each with its own keys, asked for in `config generate` (7);
   - working backups for the NetBird and Keycloak databases, into the backups bucket under `cnpg/` (7);
   - turn the sealed-secrets key backup on (`backup.enabled`), with bucket keys, on every provider (7);
   - the backup alerts (26);
   - etcd snapshot backups (20): a peer's work, see TODO;
   - readiness waves (5), and the storage gaps they depend on (6).
3. **Find out:** check the cluster and ask what happened (22), and power off the old nodes (25); the backup inventory and key check (8); the picker and `recovery-plan.yaml` (9).
4. **Restore:** the two commits (19); Velero volumes (10); Postgres (11); MongoDB, then MariaDB and MySQL (12).
5. **Kinds:**
   - disaster recovery (13), built together with the drill (14), because a drill is how it gets tested;
   - restore in place (15);
   - control plane lost last (21), after a test run of the procedure.
6. **Docs:** write them, and fix the stale parts: the "-recover" comment in kubeaid-addons and the etcd line in `docs/post-bootstrap.md` (16).

**KubeAid changes:**
- the etcd-backup chart (merged in Obmondo/KubeAid#626; the rest of the etcd backup work is a peer's, see TODO);
- `targetTime`, database, owner and secret for the kubeaid-addons Postgres recovery;
- a read-only switch and a Restore object the velero chart can render (to check);
- a restore-from-dump Job for Postgres and MongoDB (to check what the backup images offer);
- the kubeaid-addons dump job's defaults, fixed ahead of the build (28);
- alert rules: the key backup's age in the sealed-secrets chart, and Velero's backup age where missing (26);
- the sealed-secrets backup script exits under `set -u` when it runs with kube2iam, because it reads `S3_ACCESS_KEY_ID` unconditionally (found 2026-12-15).

## Open questions

- None. The design review's four decisions were answered on 2026-12-15 (Decided, above).

## TODO

- **etcd snapshot backups (2026-12-15).** A peer is building them. For now they're gzipped, not encrypted, and protected only by their bucket's access key and secret. Recovery needs these from that work:
  - the bucket and keys that read the snapshots;
  - a folder per etcd history, named so no folder is a prefix of another (e.g. `revision-1`, `revision-10`), so after a rebuild commit 1 starts a fresh one instead of mixing with the old;
  - the restore steps for "control plane lost", including a revision bump and restarts of the components that watch etcd;
  - care with the bucket's keys: a snapshot holds every Secret, the sealed-secrets keys included, so those keys need the same care as the sealed-secrets bucket's;
  - an alert when the newest snapshot gets too old, and a way for a drill to read back the newest snapshot, so drills prove the snapshots open too.

## My calls (correct any)

- Only the key backup job gets the sealed-secrets bucket's keys. With no encryption in v1, those keys are the only lock on the sealed-secrets keys.
- Velero gets its own `velero/` folder in the backups bucket, because it rejects a store whose top level holds folders it doesn't know.
- Point in time stays Postgres-only. For MongoDB, MariaDB and MySQL it would need continuous oplog or binlog archiving, a new backup system per engine.
- Section 2 checks that each bucket answers, and stops at once if one doesn't. Wave 4 repeats the check from inside the new cluster before restoring anything.
- When a generated secret is missing, the operator can pick "make a new one" instead of pasting it. The screen says what breaks; for NetBird's datastore key, NetBird can't read its restored data.
- The CLI keeps downloaded keys in memory and never writes them to disk, because an early exit skips any cleanup. The section 2 check proves the keys open the SealedSecrets without writing anything it opened, and after wave 2 the CLI checks that every SealedSecret reports Synced.
- `recovery-plan.yaml` lives in the configs folder and goes into commit 1, so the pull request shows what will be restored.
- Recover looks in kubeaid-config for `clusteraid.general.yaml` first, then for `kubeaid-cli.general.yaml`, which clusters last bootstrapped before the rename still have.
- Commit 1 comes after the questions and before the rebuild.
- Restore in place works on any provider with a running cluster except Local (k3d), because it never touches the infrastructure.
- The app waves above, with 20 minutes per wave before the CLI asks.
- The list of things the drill turns off.
- In "control plane lost", the check and power-off cover the old control-plane nodes other than the one the restore runs on; the workers keep running.
- A drill on a store that can't make read-only keys runs only after the operator types the cluster name, with every backup turned off and a check that none runs in the copy.
- A run writes a lock (`recovery.lock`: who and when) to the backups bucket before commit 1 and removes it after commit 2. A second run that finds it stops and shows it, unless the operator types the cluster name to take over. Drills don't take the lock.
- From the 2026-12-07 review: the per-volume marks (section 4), "latest" without a target time (section 5), exact values in the plan file (section 6), automatic sync off in commit 1 (section 7), "as far as the WAL goes" (9b), "backups not yet proven" and the restored backup's expiry in the report (section 10), and the drill's limited API access and tags.

## Left to the builder

- Find where the velero chart takes the Restore, and check that pruning it in commit 2 deletes nothing but the restore logs.
- In a drill, keep the barman object store readable while WAL archiving is off.
- Render the drill's folder so every Argo CD app points at it and at the throwaway branch (`root.yaml.tmpl` writes in the folder and `HEAD`).
- Resume a stopped run from the plan file.
- Work out how "control plane lost" rebuilds Cluster API's view after the restore, since that view comes back from the snapshot.
- Test the etcd restore on a cluster running etcd 3.6, because etcd-backup-restore bundles etcd 3.5 libraries.
- A brand-new control-plane node needs the cluster CA, which after the pivot lives only inside etcd. Decide how "control plane lost" gets it when no control-plane disk survives.
- A database lives inside its app's Argo CD application, because kubeaid-addons is a subchart. "Database before app" therefore needs a sync wave on the CNPG objects in kubeaid-addons, or a resource-level sync from the CLI. The same mechanism keeps the app's workloads stopped until a dump has loaded.
- The point-in-time check reads the bucket: WAL continuity from the base backup to the target, and the Postgres version in the backup's metadata.
- The key download must read only the top-level `*.gz` files in the sealed-secrets bucket. Today's recover code downloads the whole bucket into a local folder; check what it fetches.
- Power off per provider: EC2, Azure VMs, hcloud, and Hetzner Robot for bare metal.
- Check that Velero's data-mover restore and CNPG's recovery work with read-only keys; kopia may want to write lock files to its repository.
- Find how KubeAid's argocd-apps turn automatic sync on per app, so commit 1 can turn it off for the restored apps.
- kubeaid-addons renders barman's S3 credentials only when `cloud: aws` is set, so any S3 store needs `cloud: aws` with kube2iam off. Barman also asks the store for server-side encryption (`encryption: AES256`); check that RustFS and other S3 stores accept it.
- A bare-metal cluster's drill on Hetzner cloud: map storage classes for Velero's restore, and in the copy's database values.
- In recovery, skip `FillMissingSecrets` (`pkg/config/parser/fill_secrets.go`) and ask for each missing field instead; the "make a new one" choice reuses its generators. Prepare must also let recover start without `secrets.yaml`.
- Keep the oldest KubeAid release ClusterAid works with in one place, and raise it whenever ClusterAid starts relying on a newer chart.

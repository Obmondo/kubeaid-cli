# ClusterAid - Architecture

> A GitOps-native, multi-cloud Kubernetes provisioning tool.
> Go • ClusterAPI • ArgoCD • AWS / Azure / Hetzner / KubeOne

**License:** Apache-2.0 &nbsp;•&nbsp; **Runtime:** single `clusteraid` binary (+ Docker for K3D) &nbsp;•&nbsp; **Source:** [Obmondo/clusteraid](https://github.com/Obmondo/clusteraid)

---

## Who should read this

This document is the single entry point for understanding how ClusterAid is put together. It is written for three audiences:

- **Operators** who want to know what the tool does before trusting it with a production cluster.
- **Contributors** who need to find the right file to edit for a given feature.
- **Integrators** who are adding a new cloud provider, template, or addon.

If you only want to *use* the CLI, start at the [README](../../README.md). This doc assumes you already understand Kubernetes, ClusterAPI, and GitOps at a conceptual level.

## Table of contents

1. [Introduction](#1-introduction)
2. [Architecture at a glance](#2-architecture-at-a-glance)
3. [Binary model](#3-binary-model)
4. [Bootstrap flow](#4-bootstrap-flow)
5. [Cloud providers](#5-cloud-providers)
6. [Configuration system](#6-configuration-system)
7. [Template engine](#7-template-engine)
8. [GitOps with ArgoCD](#8-gitops-with-argocd)
9. [Secrets & identity flow](#9-secrets--identity-flow)
10. [Cluster lifecycle](#10-cluster-lifecycle)
11. [Codebase map](#11-codebase-map)
12. [Development guide](#12-development-guide)
13. [How ClusterAid uses Cluster API](why-clusteraid-builds-on-cluster-api.md)

---

## 1. Introduction

ClusterAid provisions, upgrades, tests, and recovers production Kubernetes clusters across multiple clouds, from a single YAML config. Everything it does eventually lands as commits in a Git repository called **KubeAid Config**, and [ArgoCD](https://argo-cd.readthedocs.io/) reconciles that repository onto the target cluster.

**What makes it different:**

- **GitOps-native.** Day-2 operations are Git commits, not `kubectl apply`.
- **One config, many clouds.** The same `general.yaml` shape provisions AWS, Azure, Hetzner, or bare-metal clusters.
- **Opinionated addon stack.** Cilium, Cert-Manager, Sealed Secrets, KubePrometheus, Rook-Ceph, Velero - pre-wired.
- **Self-managing result.** After `clusterctl move`, the target cluster manages itself; the bootstrap environment can be thrown away.

For the boundary between ClusterAid, Cluster API, and `clusterctl`, see
[How ClusterAid uses Cluster API](why-clusteraid-builds-on-cluster-api.md).

**Supported providers:**

| Provider            | Provisioning           | Management cluster   |
| ------------------- | ---------------------- | -------------------- |
| AWS                 | ClusterAPI (CAPA)      | K3D (local)          |
| AWS EKS             | ClusterAPI (CAPA, `AWSManagedControlPlane`) | K3D (local) |
| Azure               | ClusterAPI (CAPZ) + CrossPlane | K3D (local) |
| Azure AKS           | ClusterAPI (CAPZ, managed) | K3D (local)     |
| Hetzner HCloud      | ClusterAPI (CAPH)      | K3D (local)          |
| Hetzner bare metal  | ClusterAPI (CAPH) + Robot API | K3D (local)   |
| Hetzner hybrid      | ClusterAPI (CAPH)      | K3D (local)          |
| Generic bare metal  | KubeOne (deprecated)   | None (direct)        |
| BYOH bare metal (experimental) | ClusterAPI (Platform9 BYOH) | K3D (local) |

---

## 2. Architecture at a glance

Five diagrams. Each zooms in on one concern; together they cover the whole system.

### 2.1 System overview

```mermaid
%%{init: {'flowchart': {'htmlLabels': false}}}%%
flowchart LR
  subgraph U["User workstation"]
    CFG["general.yaml + secrets.yaml"]
    CLI["clusteraid (single binary, engine built in)"]
  end

  subgraph DK["Docker"]
    K3D["K3D management cluster (CAPI clouds only)"]
  end

  subgraph CLOUD["Cloud / infra APIs"]
    AWS["AWS"]
    AZ["Azure"]
    HZ["Hetzner HCloud + Robot"]
    BM["Bare metal (KubeOne)"]
  end

  subgraph GIT["GitOps"]
    REPO["KubeAid Config Git repo"]
    ARGO["ArgoCD on target cluster"]
  end

  CFG --> CLI
  CLI -- "creates + runs" --> K3D
  K3D -- "clusterctl / CAPI" --> CLOUD
  CLI -- "KubeOne: installs directly (no K3D)" --> BM
  CLI -- "render + git push" --> REPO
  REPO -- "sync" --> ARGO
  ARGO -- "manages addons" --> CLOUD

  classDef user fill:#eef2ff,stroke:#4f46e5,color:#1e1b4b;
  classDef engine fill:#ecfeff,stroke:#0891b2,color:#083344;
  classDef cloud fill:#fef3c7,stroke:#d97706,color:#451a03;
  classDef gitops fill:#dcfce7,stroke:#16a34a,color:#052e16;
  class CFG,CLI user;
  class K3D engine;
  class AWS,AZ,HZ,BM cloud;
  class REPO,ARGO gitops;
```

### 2.2 Bootstrap sequence

```mermaid
sequenceDiagram
  autonumber
  participant Op as Operator
  participant Cli as clusteraid
  participant Core as kubeaid-core
  participant CP as CloudProvider
  participant Mgmt as K3D mgmt cluster
  participant Tgt as Target cluster
  participant Git as KubeAid Config

  Op->>Cli: cluster bootstrap
  Cli->>Core: in-process call (embedded, no container)
  Core->>CP: ProvisionPrerequisiteInfrastructure
  Note over CP: Network, SSH keys, VSwitch, Hetzner OS install (parallel)
  Core->>Mgmt: create K3D + install CAPI providers
  Core->>Git: render templates, push CAPI manifest
  Mgmt->>Tgt: clusterctl apply (CAPI reconciles)
  Tgt-->>Mgmt: control-plane + nodes ready
  Core->>Tgt: install ArgoCD + Sealed Secrets
  Core->>Git: push addons (root app)
  Tgt->>Git: ArgoCD pulls, applies addons
  Core->>Tgt: clusterctl move (pivot)
  Note over Mgmt,Tgt: target becomes self-managing, K3D is disposed
  Core-->>Op: kubeconfig + PR link
```

### 2.3 Config → templates → GitOps data flow

```mermaid
%%{init: {'flowchart': {'htmlLabels': false}}}%%
flowchart LR
  subgraph IN["Inputs"]
    gy["general.yaml"]
    sy["secrets.yaml"]
    env["env / flags: AWS_*, HCLOUD_TOKEN, ROBOT_*"]
  end

  subgraph PARSE["pkg/config"]
    parser["parser + defaults + validate"]
    psg["Parsed{General,Secrets}Config"]
  end

  subgraph RENDER["pkg/core/templates"]
    tpl["Go templates (embed.FS)"]
    out["kubeaid-config clone: k8s/<cluster>/*.yaml"]
  end

  subgraph DEPLOY["Cluster"]
    repo[("KubeAid Config repo")]
    argo["ArgoCD"]
    addons["Sealed Secrets, Cilium, Cert-Mgr, KubePrometheus, Rook-Ceph, Velero"]
  end

  gy --> parser
  sy --> parser
  env --> parser
  parser --> psg
  psg --> tpl
  tpl --> out
  out --> repo
  repo -- "ArgoCD sync" --> argo
  argo --> addons

  classDef in fill:#eef2ff,stroke:#4f46e5,color:#1e1b4b;
  classDef mid fill:#ecfeff,stroke:#0891b2,color:#083344;
  classDef out fill:#dcfce7,stroke:#16a34a,color:#052e16;
  class gy,sy,env in;
  class parser,psg,tpl,out mid;
  class repo,argo,addons out;
```

---

## 3. Binary model

`clusteraid` is a **single self-contained binary**. `cmd/clusteraid` embeds the `cmd/kubeaid-core` command tree and runs it in-process, so Cluster API, ArgoCD, templating, and the cloud SDKs are all compiled in — there is no separate engine process or container to pull. A second small binary, `kubeaid-storagectl`, runs on bare-metal hosts to apply storage plans.

```mermaid
%%{init: {'flowchart': {'htmlLabels': false}}}%%
flowchart TB
  user(["Operator"]) --> cli["clusteraid (single binary)"]
  cli -- "embeds" --> core["cmd/kubeaid-core (engine)"]
  core --> pkgs{{"pkg/core · pkg/cloud · pkg/kubernetes · pkg/templates"}}
  cli -. "runs a local K3D cluster (CAPI clouds)" .-> docker["Docker"]
  sctl["kubeaid-storagectl (cmd/kubeaid-storagectl)"] -. "runs on each bare-metal host" .-> disks[("disks: OS / ZFS / Ceph")]

  classDef client fill:#eef2ff,stroke:#4f46e5,color:#1e1b4b;
  classDef engine fill:#ecfeff,stroke:#0891b2,color:#083344;
  classDef util fill:#fdf4ff,stroke:#a21caf,color:#3b0764;
  class cli client;
  class core,pkgs engine;
  class sctl,disks,docker util;
```

| Binary               | Role                                                                                          | Where it runs           |
| -------------------- | --------------------------------------------------------------------------------------------- | ----------------------- |
| `clusteraid`        | The whole tool — parses config, renders manifests, drives Cluster API / KubeOne and ArgoCD. The `kubeaid-core` engine is compiled in. | Operator workstation    |
| `kubeaid-storagectl` | Applies storage plans (disk partition, ZFS pool, Ceph prep).                                  | On each bare-metal host |

Operators install only `clusteraid`. Go, the CAPI providers, `kubectl`, `clusterctl`, and `helm` are vendored into the binary; **Docker** is required only to run a local [K3D](https://k3d.io/) cluster (Kubernetes-in-Docker) — and only for the Cluster API clouds, since the bare-metal (KubeOne) path installs directly onto the hosts.

---

## 4. Bootstrap flow

`kubeaid-core cluster bootstrap` is the most important code path. It runs four phases sequentially. Entry point: [pkg/core/bootstrap_cluster.go](../../pkg/core/bootstrap_cluster.go).

```mermaid
%%{init: {'flowchart': {'htmlLabels': false}}}%%
flowchart TB
  start(["kubeaid-core cluster bootstrap"]) --> p1

  subgraph p1["Phase 1 - Prerequisite infra (Hetzner only)"]
    direction TB
    net["Create Hetzner Network"]
    sshk["Create SSH keys (HCloud + Robot)"]
    nat["Create NAT Gateway"]
    vsw["Create VSwitch + attach servers"]
    osi["Install OS on bare metal (Robot API, parallel)"]
    sp["Generate storage plans"]
    lb["Create control-plane LB"]
    net --> sshk --> nat --> vsw --> osi --> sp --> lb
  end

  p1 --> p2

  subgraph p2["Phase 2 - Management cluster"]
    direction TB
    iam["[AWS] IAM CloudFormation stack"]
    cfg["Clone KubeAid Config repo"]
    k3d["Create K3D cluster"]
    scm["SetupCluster(management)"]
    caps["Install CAPI + infra providers (CAPA / CAPZ / CAPH)"]
    iam --> cfg --> k3d --> scm --> caps
  end

  p2 --> p3

  subgraph p3["Phase 3 - Main cluster"]
    direction TB
    dec{"Provider?"}
    km["KubeOne apply (bare metal)"]
    capi["Sync capi-cluster ArgoCD app (AWS / Azure / Hetzner)"]
    wait["Wait for nodes, save kubeconfig"]
    smm["SetupCluster(main)"]
    piv["clusterctl move (pivot)"]
    dec -- "bare metal" --> km --> wait
    dec -- "CAPI" --> capi --> wait
    wait --> smm --> piv
  end

  p3 --> p4

  subgraph p4["Phase 4 - Finalize"]
    direction TB
    dr["[optional] Velero DR setup"]
    sync["SyncAllArgoCDApps"]
    bkp["[optional] Initial backup"]
    dr --> sync --> bkp
  end

  p4 --> done(["Main cluster ready"])

  classDef phase1 fill:#fef3c7,stroke:#d97706,color:#451a03;
  classDef phase2 fill:#ecfeff,stroke:#0891b2,color:#083344;
  classDef phase3 fill:#dcfce7,stroke:#16a34a,color:#052e16;
  classDef phase4 fill:#fdf4ff,stroke:#a21caf,color:#3b0764;
  class net,sshk,nat,vsw,osi,sp,lb phase1;
  class iam,cfg,k3d,scm,caps phase2;
  class dec,km,capi,wait,smm,piv phase3;
  class dr,sync,bkp phase4;
```

### Why only Hetzner has a "prerequisite infra" phase

AWS and Azure are provisioned declaratively by ClusterAPI + CrossPlane. Hetzner bare-metal has no such provider - networks, VSwitches, and OS installs must be done imperatively via the Robot API before CAPH can reconcile machines.

### The pivot

After Phase 3, the target cluster hosts its own CAPI controllers and ArgoCD. `clusterctl move` transfers all CAPI custom resources from the K3D management cluster to the target, and the K3D cluster can be disposed.

```mermaid
%%{init: {'flowchart': {'htmlLabels': false}}}%%
flowchart LR
  subgraph B["Before pivot"]
    direction TB
    mgmt1["K3D mgmt: CAPI · ArgoCD · Cluster CR · Machines"]
    tgt1["Target: worker nodes · workloads"]
    mgmt1 -- reconciles --> tgt1
  end

  subgraph A["After pivot"]
    direction TB
    mgmt2["K3D mgmt (disposable)"]
    tgt2["Target: CAPI · ArgoCD · Cluster CR · Machines · nodes · workloads"]
  end

  tgt1 -. clusterctl move .-> tgt2

  classDef before fill:#fef3c7,stroke:#d97706,color:#451a03;
  classDef after fill:#dcfce7,stroke:#16a34a,color:#052e16;
  class mgmt1,tgt1 before;
  class mgmt2,tgt2 after;
```

---

## 5. Cloud providers

Every provider implements the [`CloudProvider`](../../pkg/cloud/cloud_provider.go) interface. The interface is deliberately small - it only covers operations that differ meaningfully between clouds; provisioning is delegated to ClusterAPI/KubeOne, and addons to ArgoCD.

```mermaid
classDiagram
  class CloudProvider {
    <<interface>>
    +GetVMSpecs(ctx, vmType) VMSpec
    +SetupDisasterRecovery(ctx)
    +UpdateCapiClusterValuesFile(ctx, path, updates)
    +UpdateMachineTemplate(ctx, client, name, updates)
  }
  class AWS
  class Azure
  class Hetzner {
    -hcloudClient
    -robotClient
    +InstallOSOnBareMetalServers(ctx)
    +GenerateStoragePlans(ctx, cfg)
  }

  CloudProvider <|.. AWS
  CloudProvider <|.. Azure
  CloudProvider <|.. Hetzner
```

Only `aws`, `azure`, `hetzner` and `byoh` (under [`pkg/cloud`](../../pkg/cloud)) implement `CloudProvider`. BareMetal (KubeOne, no CAPI) and Local (the K3D management cluster *is* the main cluster) don't - see their rows in the table below.

| Provider  | Package                                 | Distinctive work                                           |
| --------- | --------------------------------------- | ---------------------------------------------------------- |
| AWS       | [`pkg/cloud/aws`](../../pkg/cloud/aws)     | CloudFormation IAM stack; CAPA provider. `cloud.aws.eks: true` swaps in `AWSManagedControlPlane` - see [§5.1](#51-managed-control-planes-eks--aks) |
| Azure     | [`pkg/cloud/azure`](../../pkg/cloud/azure) | CrossPlane provisions resource group, VNet, OIDC blob; Workload Identity. `cloud.azure.aks: true` swaps in a CAPZ managed control plane - see [§5.1](#51-managed-control-planes-eks--aks) |
| Hetzner   | [`pkg/cloud/hetzner`](../../pkg/cloud/hetzner) | Network, VSwitch, NAT GW, failover IP; Robot API for bare-metal OS install and storage plans |
| BareMetal | embedded in core (KubeOne, deprecated)  | No CAPI; `kubeone apply` runs directly against target hosts, for both bootstrap and Kubernetes version upgrades (see [`upgrade-bare-metal.md`](../operations/upgrade-bare-metal.md)) |
| BYOH      | [`pkg/cloud/byoh`](../../pkg/cloud/byoh)   | Checks the hosts, installs Platform9's BYOH agent on them over SSH (one `BootstrapKubeconfig` per host), kube-vip VIP; after `clusterctl move`, rehomes every agent to the new cluster (`byohctl rehome`). `cluster sync` adds and removes hosts. See [`byoh-provisioning.md`](./byoh-provisioning.md) |
| Local     | not applicable                          | The K3D management cluster *is* the main cluster            |

### 5.1 Managed control planes (EKS / AKS)

Setting `cloud.aws.eks: true` or `cloud.azure.aks: true` in `general.yaml` swaps the self-managed `KubeadmControlPlane` for the cloud's managed control plane - CAPA's `AWSManagedControlPlane` (EKS) or CAPZ's managed control plane (AKS). Workers stay self-managed MachineDeployments on AWS, and become `AzureManagedMachinePool` agent pools on AKS. Both flavours are guarded by `config.ManagedControlPlaneEnabled()` and cross-field validation in `pkg/config/parser/validate.go` (`validateAWSConfig` / `validateAzureConfig`).

Managed clusters have no control-plane Nodes and no `KubeadmControlPlane` postKubeadm hook, so the cloud's default CNI is disabled (EKS: `AWSManagedControlPlane.spec.vpcCni.disable`; AKS: `networkPlugin: "none"`) and `installCiliumOnManagedCluster` (in [`pkg/core/bootstrap_cluster.go`](../../pkg/core/bootstrap_cluster.go)) Helm-installs Cilium directly against the just-provisioned cluster - the `cilium` ArgoCD App adopts the same manifests once the main cluster's ArgoCD is up.

`cluster bootstrap` and `cluster delete` are fully supported on managed control planes. `cluster upgrade` and `cluster recover` are guarded off: on a managed cluster, "upgrade" is just a GitOps bump of `global.kubernetes.version` (the cloud manages the control-plane version), not the `KubeadmControlPlane`/MachineTemplate recreate-and-replace `cluster upgrade` performs for self-managed clusters.

---

## 6. Configuration system

Two YAML files drive everything: `general.yaml` (shape of the cluster) and `secrets.yaml` (API tokens, SSH keys). They are parsed, defaults are filled in, the result is validated, and the parsed structs become globals for the rest of the run.

```mermaid
%%{init: {'flowchart': {'htmlLabels': false}}}%%
flowchart TD
  g["general.yaml"] --> merge
  s["secrets.yaml"] --> merge
  env["env vars / flags"] --> merge
  merge["merge into structs (pkg/config)"] --> defaults
  defaults["apply struct-tag defaults"] --> validate
  validate["validate (go-playground/validator)"] --> hydrate
  hydrate["cross-field hydration"] --> globals[("Parsed{General,Secrets}Config")]

  classDef in fill:#eef2ff,stroke:#4f46e5,color:#1e1b4b;
  classDef step fill:#ecfeff,stroke:#0891b2,color:#083344;
  classDef out fill:#dcfce7,stroke:#16a34a,color:#052e16;
  class g,s,env in;
  class merge,defaults,validate,hydrate step;
  class globals out;
```

**Key files:**

- [pkg/config/general.go](../../pkg/config/general.go) - `GeneralConfig` struct tree.
- [pkg/config/secrets.go](../../pkg/config/secrets.go) - `SecretsConfig` struct tree.
- [pkg/config/parser/](../../pkg/config/parser) - orchestrates parse → defaults → validate → hydrate (`parse.go`, `validate.go`, …).

### 6.1 AWS credential resolution

`secrets.yaml` can name a `~/.aws` profile instead of carrying keys, so a machine that manages several AWS accounts does not have to have its `~/.aws/config` rewritten per cluster:

```yaml
aws:
  profile: acme-prod
```

Resolution order, in `hydrateAWSCredentials` ([`pkg/config/parser/parse.go`](../../pkg/config/parser/parse.go)):

1. `accessKeyID` / `secretAccessKey` / `sessionToken` spelled out in `secrets.yaml` win outright.
2. Otherwise the credentials are read from `aws.profile` in `~/.aws`.
3. With neither, the SDK's own default resolution applies (`AWS_PROFILE`, `[default]`, instance role, …).

`config generate` fills `aws.profile` in: it lists the profiles across `~/.aws/config` and `~/.aws/credentials` and, when there is more than one, asks which account this cluster belongs to (with "enter credentials manually" as the way out). A lone profile that isn't `default` is recorded too, since the SDK would otherwise look for a `[default]` section that doesn't exist.

When there is no profile to use — no `~/.aws`, or the operator chose to type keys in — the credential inputs are seeded from `AWS_ACCESS_KEY_ID` / `AWS_SECRET_ACCESS_KEY` / `AWS_SESSION_TOKEN`, blanks only, so values recovered from an existing `secrets.yaml` still win. They are prefilled rather than accepted silently because environment variables last one shell session while `cluster bootstrap` needs the credentials on every later run, so they have to be confirmed into `secrets.yaml`. A config never ends up carrying both a profile and keys: the keys would win at bootstrap, making the profile a lie.

Every AWS SDK client is built through `awsCloudProvider.LoadSDKConfig` ([`pkg/cloud/aws/aws.go`](../../pkg/cloud/aws/aws.go)), which pins the selected profile via `WithSharedConfigProfile`. `SetAWSSpecificEnvs` also exports `AWS_PROFILE`, so the embedded `clusterawsadm` commands — which build their own SDK config — read the same profile's shared config as the rest of the run, and a stale profile inherited from the operator's shell is cleared.

Their *credentials* come from the static keys exported alongside it. Worth knowing when reasoning about this: an `AWS_PROFILE` env var does **not** outrank `AWS_ACCESS_KEY_ID`/`AWS_SECRET_ACCESS_KEY`. `resolveCredentialChain` only takes the profile branch when the profile was set programmatically (it inspects the `LoadOptions`, not the `EnvConfig`), so env-var credentials win over an env-var profile — but lose to `WithSharedConfigProfile`.

**Top-level `GeneralConfig` fields:**

| Field            | Purpose                                                       |
| ---------------- | ------------------------------------------------------------- |
| `Git`            | KubeAid Config repo URL, branch, credentials reference        |
| `Cluster`        | Name, Kubernetes version, pod/service CIDRs, feature flags    |
| `Cloud`          | Discriminated union: exactly one of `aws`/`azure`/`hetzner`/`bareMetal`/`local` |
| `Forks`          | The KubeAid repo (Obmondo's or a fork) and your own KubeAid Config repo |
| `MonitoringSetup`| KubePrometheus, Grafana, alerting config                      |
| `DisasterRecovery`| Velero backup target (S3/Azure Blob)                         |

### Why a two-file split?

`general.yaml` is expected to land in Git (the KubeAid Config repo itself). `secrets.yaml` stays on the operator's machine and is referenced via Sealed Secrets inside the cluster.

---

## 7. Template engine

Go templates live in two trees. [`pkg/core/templates`](../../pkg/core/templates) embeds every KubeAid Config manifest (CAPI cluster, ArgoCD apps, Sealed Secrets, KubeOne) - rendered with `ParsedGeneralConfig` as their data context and written into the local clone of the KubeAid Config repo (under `/tmp/kubeaid-core/`), from where they are committed and pushed. [`pkg/render/templates`](../../pkg/render/templates) embeds just `general.yaml.tmpl` and `secrets.yaml.tmpl` - rendered by `config generate` from the interactive prompt's answers.

```mermaid
%%{init: {'flowchart': {'htmlLabels': false}}}%%
flowchart LR
  embed[("embed.FS: pkg/core/templates/*.yaml")] --> render
  cfg["ParsedGeneralConfig"] --> render
  render["text/template render"] --> files["kubeaid-config clone: k8s/<cluster>/*.yaml"]
  files --> commit["git add / commit / push"]
  commit --> repo[("KubeAid Config repo")]
  repo -- "ArgoCD sync" --> cluster["Target cluster"]

  classDef src fill:#eef2ff,stroke:#4f46e5,color:#1e1b4b;
  classDef mid fill:#ecfeff,stroke:#0891b2,color:#083344;
  classDef out fill:#dcfce7,stroke:#16a34a,color:#052e16;
  class embed,cfg src;
  class render,files,commit mid;
  class repo,cluster out;
```

**Template categories:**

| Category             | Example output path                                       | Purpose                                |
| -------------------- | --------------------------------------------------------- | -------------------------------------- |
| CAPI cluster         | `argocd-apps/capi-cluster/values.yaml`                    | Cluster CR, control-plane, node groups |
| ArgoCD apps          | `argocd-apps/<addon>/Chart.yaml`, `values.yaml`           | One directory per addon                |
| Root app             | `argocd-apps/root/templates/*.yaml`                       | App-of-apps manifest                   |
| Sealed Secrets       | `sealed-secrets/*.yaml`                                   | Encrypted secret material              |
| KubeOne (bare metal) | `kubeone.yaml`                                            | Direct install manifest                |

Rendering is deterministic: re-running `bootstrap` on the same config regenerates the same files byte-for-byte, which makes the PR workflow reviewable.

---

## 8. GitOps with ArgoCD

KubeAid uses the **app-of-apps** pattern. A single "root" ArgoCD Application manages many child Applications, each representing one addon.

```mermaid
%%{init: {'flowchart': {'htmlLabels': false}}}%%
flowchart TD
  root["root (app-of-apps)"] --> argocd["argocd"]
  root --> caphc["capi-cluster"]
  root --> sealed["sealed-secrets"]
  root --> cert["cert-manager"]
  root --> cil["cilium"]
  root --> kp["kube-prometheus"]
  root --> rook["rook-ceph"]
  root --> vel["velero"]
  root --> hr["hetzner-robot (Hetzner only)"]
  root --> ca["cluster-autoscaler"]
  root --> snap["snapshot-controller"]
  root --> csi["CSI driver (provider-specific)"]

  classDef root fill:#eef2ff,stroke:#4f46e5,color:#1e1b4b;
  classDef app fill:#ecfeff,stroke:#0891b2,color:#083344;
  class root root;
  class argocd,caphc,sealed,cert,cil,kp,rook,vel,hr,ca,snap,csi app;
```

**Why app-of-apps?** Operators only hand ArgoCD one manifest (`root`); every other addon is reconciled transitively. Enabling or disabling an addon is a one-line flip in `general.yaml`.

**Related code:**

- [pkg/utils/kubernetes/argo.go](../../pkg/utils/kubernetes/argo.go) - ArgoCD install, client, sync helpers.
- [pkg/constants/constants.go](../../pkg/constants/constants.go) - `ArgoCDApp*` names.
- [pkg/core/setup_cluster.go](../../pkg/core/setup_cluster.go) - the sync orchestration.

---

## 9. Secrets & identity flow

One of the most important architectural properties of ClusterAid is that **no long-lived secret is ever committed to Git**. There are two parallel flows: user-provided secrets (API tokens, SSH keys, registry creds) go through Sealed Secrets; cloud access for in-cluster controllers goes through provider-native identity (Workload Identity on Azure, kube2iam-brokered IAM roles on AWS, Basic Auth on Hetzner Robot). Both flows converge at the target cluster without leaving plaintext material in the KubeAid Config repo.

```mermaid
%%{init: {'flowchart': {'htmlLabels': false}}}%%
flowchart LR
  subgraph OP["Operator machine"]
    sy["secrets.yaml (plaintext, local)"]
    env["env / flags: AWS · HCloud · Robot"]
  end

  subgraph CORE["kubeaid-core (in-process)"]
    parse["pkg/config → ParsedSecretsConfig"]
    render["pkg/core/templates → SealedSecret CRs"]
    kubeseal["kubeseal (via controller pubkey)"]
  end

  subgraph REPO["KubeAid Config (Git)"]
    ss["SealedSecret CRs (ciphertext only)"]
  end

  subgraph TGT["Target cluster"]
    ssc["sealed-secrets controller"]
    k8s["native Secret (in namespace)"]
    wi["Workload Identity / kube2iam / Robot auth"]
  end

  sy --> parse
  env --> parse
  parse --> render --> kubeseal --> ss
  ss --> ssc --> k8s
  parse -. "cloud creds (in-memory only)" .-> wi

  classDef op fill:#eef2ff,stroke:#4f46e5,color:#1e1b4b;
  classDef engine fill:#ecfeff,stroke:#0891b2,color:#083344;
  classDef git fill:#fef3c7,stroke:#d97706,color:#451a03;
  classDef cluster fill:#dcfce7,stroke:#16a34a,color:#052e16;
  class sy,env op;
  class parse,render,kubeseal engine;
  class ss git;
  class ssc,k8s,wi cluster;
```

**Two-plane model:**

| Plane               | Source                          | Transit                                   | At rest in cluster         |
| ------------------- | ------------------------------- | ----------------------------------------- | -------------------------- |
| User secrets        | `secrets.yaml` on operator host | Encrypted by `kubeseal` → Git → ArgoCD    | `Secret` decrypted by controller |
| Cloud identity (AWS) | CLI flags / env                | Used to bootstrap the CloudFormation IAM stack; then CAPA instance profiles + kube2iam take over | IAM role assumed via kube2iam pod annotation |
| Cloud identity (Azure) | CLI flags / env              | Used to create CrossPlane + UAMI; then Workload Identity | Federated token, no secret stored |
| Cloud identity (Hetzner) | `ROBOT_USER`/`ROBOT_PASSWORD` + `HCLOUD_TOKEN` | Mounted into kubeaid-core; wired to `hetzner-robot` addon via SealedSecret | Controller reads SealedSecret |

**Why this matters:**

- **Git repo is safe to share.** The KubeAid Config repo contains only manifests and ciphertext; operators can open PRs, grant team-wide read access, or mirror it publicly without leaking credentials.
- **Rotation is surgical.** Rotating a cloud credential means editing `secrets.yaml` and re-running `bootstrap` (or a dedicated rotation command). The sealed-secrets controller's keypair is the only long-lived secret, and it is backed up by the `backup-sealed-secrets` CronJob.
- **Disaster recovery preserves identity.** Velero backs up the sealed-secrets controller's private key; a recovered cluster can decrypt the same SealedSecret manifests from Git without operator intervention.
---

## 10. Cluster lifecycle

Every lifecycle command has its own entry point under [pkg/core](../../pkg/core). The commands share configuration parsing, template rendering, and ArgoCD sync; they differ in which subset of phases they run.

| Command                  | Entry point                                                     | What it does                                         |
| ------------------------ | --------------------------------------------------------------- | ---------------------------------------------------- |
| `cluster bootstrap`      | [bootstrap_cluster.go](../../pkg/core/bootstrap_cluster.go)        | Four-phase provision (see §4)                        |
| `cluster upgrade`        | [upgrade_cluster.go](../../pkg/core/upgrade_cluster.go)            | Bump K8s version: update values file, recreate MachineTemplates, rolling replace. Refused on EKS/AKS - see [§5.1](#51-managed-control-planes-eks--aks) |
| `cluster test`           | [test_cluster.go](../../pkg/core/test_cluster.go)                  | Smoke-test a provisioned cluster (Cilium, DNS, storage) |
| `cluster delete`         | [delete_cluster.go](../../pkg/core/delete_cluster.go)              | Delete Cluster CR, wait for CAPI cleanup, tear down infra |
| `cluster recover`        | [recover_cluster.go](../../pkg/core/recover_cluster.go)            | Restore from Velero backup onto a fresh cluster. Not yet supported on EKS/AKS |

The shared primitives - create dev env, setup cluster, setup KubeAid Config - live alongside them ([create_dev_env.go](../../pkg/core/create_dev_env.go), [setup_cluster.go](../../pkg/core/setup_cluster.go), [setup_kubeaid_config.go](../../pkg/core/setup_kubeaid_config.go)).

---

## 11. Codebase map

```text
clusteraid/
├── cmd/
│   ├── clusteraid/         # Binary entry point (embeds kubeaid-core root)
│   ├── kubeaid-core/        # Engine: Cobra command tree, compiled into clusteraid
│   └── kubeaid-storagectl/  # Bare-metal storage plan executor
├── pkg/
│   ├── core/                # Lifecycle orchestration (bootstrap, upgrade, delete…)
│   │   └── templates/       # embed.FS: KubeAid Config manifests (CAPI, ArgoCD apps, Sealed Secrets, KubeOne)
│   ├── cloud/
│   │   ├── aws/             # IAM, CAPA wiring
│   │   ├── azure/           # CrossPlane, OIDC, Workload Identity
│   │   ├── hetzner/         # Network, VSwitch, Robot API, storage plans
│   │   └── cloud_provider.go
│   ├── config/
│   │   ├── parser/          # parse → defaults → validate → hydrate
│   │   └── ...              # GeneralConfig, SecretsConfig
│   ├── render/
│   │   └── templates/       # embed.FS: general.yaml.tmpl, secrets.yaml.tmpl (config generate)
│   ├── constants/           # Shared names, env vars, flag names, timeouts
│   ├── globals/             # Process-wide state (parsed configs, CP instance)
│   └── utils/
│       ├── assert/          # Fail-fast helpers (os.Exit on error)
│       ├── git/             # Clone, commit, PR
│       ├── commandexecutor/ # Run external CLIs (kubeone, clusterctl, helm)
│       ├── kubernetes/      # Client factories, apply, wait, argo.go (ArgoCD), clusterapi.go (CAPI helpers, clusterctl move)
│       ├── logger/          # slog setup, context-attached attrs
│       └── templates/       # Template rendering primitives
├── docs/                    # This file + per-feature guides
├── tools/generators/        # Code generation for config schema
└── Makefile                 # Build, lint, image, run targets
```

**Global state** lives in [pkg/globals/globals.go](../../pkg/globals/globals.go) - intentionally small: the cloud provider instance, parsed configs, the ArgoCD client, and a handful of cloud-specific handles. New state should have a strong reason before going here.

**Error handling** is fail-fast. [pkg/utils/assert](../../pkg/utils/assert) wraps `assert.AssertErrNil` / `assert.Assert` and exits the process with a structured log line on any unexpected failure. This keeps call sites free of repetitive error-plumbing while still producing readable incident logs.

---

## 12. Development guide

### 12.1 Build

All build targets live in the [Makefile](../../Makefile). Version, commit, and build date are injected into the binary via `-ldflags -X`.

| Target                     | Output                                                   |
| -------------------------- | -------------------------------------------------------- |
| `make build`               | `./build/clusteraid` (CGO-off, ready to ship)           |
| `make build-storagectl`    | `./build/kubeaid-storagectl`                             |
| `make lint`                | `golangci-lint run ./...`                                |
| `make format`              | `golangci-lint fmt` - imports, golines, etc.             |
| `make test`                | Unit tests; writes `coverage.out`                        |
| `make check-coverage`      | Enforce `testcoverage.yaml` thresholds                   |
| `make addlicense`          | Adds Apache-2.0 headers to any Go file that lacks one    |
| `make run-generators`      | Regenerates config artifacts from the struct definitions |
| `make fetch-k8s-eol`       | Refreshes embedded Kubernetes end-of-life data and the built-in K3s images |
| `make management-cluster-delete` | Deletes the local K3D management cluster           |

### 12.2 Local dev loop

```bash
# 1. Build the CLI.
make build

# 2. Generate a config, then bootstrap against it. The kubeaid-core engine
#    is compiled into the binary and runs in-process - no image to pull.
./build/clusteraid config generate --configs-directory ./outputs/configs/<cluster>/
./build/clusteraid cluster bootstrap --configs-directory ./outputs/configs/<cluster>/

# 3. Tear down the local management cluster when done.
make management-cluster-delete
```

### 12.3 Coding standards

- Follow Google's [Go style decisions](https://google.github.io/styleguide/go/decisions) and [best practices](https://google.github.io/styleguide/go/best-practices).
- Run `make lint` and `make format` before pushing; CI is strict.
- Fail fast via [pkg/utils/assert](../../pkg/utils/assert) instead of bubbling errors up through every caller.
- Use `log/slog` everywhere; attach per-entity attrs with `logger.AppendSlogAttributesToCtx` so parallel flows remain filterable.

### 12.4 Contributing

1. Open an [issue](https://github.com/Obmondo/clusteraid/issues) describing the problem or feature.
2. Fork the repo and create a topic branch.
3. Run `make lint` and any relevant tests (`go test ./...`).
4. Open a PR that references the issue; describe the why in the body, not just the what.
5. For multi-step features, include a short architecture note in [docs/](..)

### 12.5 External references

- [ClusterAPI book](https://cluster-api.sigs.k8s.io/)
- [Hetzner Robot webservice API](https://robot.hetzner.com/doc/webservice/en.html)
- [ArgoCD docs](https://argo-cd.readthedocs.io/)
- [KubeOne docs](https://docs.kubermatic.com/kubeone/)
- [KubeAid (the upstream Helm/ArgoCD library)](https://github.com/Obmondo/KubeAid)

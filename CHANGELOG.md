- - -
## v0.34.0 - 2026-12-17
#### Features
- (**bootstrap**) clearer closing screen and colours - (aa50d68) - Shivam
- <span style="background-color: #d73a49; color: white; padding: 2px 6px; border-radius: 3px; font-weight: bold; font-size: 0.85em;">BREAKING</span>(**bootstrap**) check deploy key access before bootstrap - (8389d85) - Shivam
- (**bootstrap**) say if the kubeconfig works from the LAN and that ArgoCD's cert is self-signed, an old cluster keeps its address - (f055e56) - Shivam
- (**bootstrap**) number the steps, print where the config and log are, and call the local cluster K3s, users couldn't tell how far along it was or find their files - (443d18a) - Shivam
- (**bootstrap**) check the cluster answers before printing the kubectl steps, and give up after 15s instead of hanging on a dead address - (e07bb37) - Shivam
- (**bootstrap**) show what each wait is for and how long it took, a bare spinner sat for minutes and looked stuck - (42f816e) - Shivam
- (**bootstrap**) bootstrap and delete BYOH clusters, with clusterctl move - (0917f7c) - Shubh Gaur
- (**byoh**) check, onboard, rehome and decommission BYOH hosts over SSH - (fc06949) - Shubh Gaur
- (**cluster**) add cluster status - (fc06017) - Shubh Gaur
- (**cluster**) stop on a failed or unfinished clusterctl move, and ask before deleting - (b7b490f) - Ashish Jaiswal
- (**config**) check the BYOH hosts in config check - (3e95259) - Shivam
- (**config**) add config check - (4f7e6f0) - Shubh Gaur
- (**config**) list next steps after config generate - (f0f4c06) - Shivam
- (**config**) use repo deploy keys for kubeaid-config - (a48705b) - Shivam
- (**config**) parse, validate and prompt for BYOH configs - (9eab225) - Shubh Gaur
- (**config**) add the BYOH provider to general.yaml - (b2566a2) - Shubh Gaur
- (**day2**) cluster sync and cluster upgrade for BYOH clusters - (fe225dd) - Shubh Gaur
- (**eol**) carry one K3s image per supported K8s minor, refreshed and checked with the EOL data, so Local bootstrap needs no lookup - (eb54f09) - Ashish Jaiswal
- (**k3d**) carry every K3s patch's image and run the exact version on Local - (611cbd9) - Shivam
- (**k3d**) keep the Local API on 127.0.0.1, or put cloud.local.lanAddress in the kubeconfig and cert, the kubeconfig said 0.0.0.0 and failed TLS from the LAN - (db9a125) - Shivam
- (**k3d**) run the K3s image built into the CLI on Local, bootstrap no longer depends on Docker Hub answering - (1a33440) - Ashish Jaiswal
- (**logger**) colour log levels from the ui palette - (c295252) - Shivam
- (**progress**) show the touch prompt for FIDO2 keys too - (6c57760) - Shivam
- (**progress**) colour step headers and finished steps - (3400032) - Shivam
- (**prompt**) ask the K8s version first for every provider, Local runs what K3s has and skips security - (776c235) - Shivam
- (**prompt**) recommend the key found at the default path - (ad8c1fc) - Shivam
- (**prompt**) group the summary into sections - (5db145d) - Shivam
- (**prompt**) read KubeAid's version from git tags as fallback - (6c4cc3f) - Shivam
- (**prompt**) ask Local's K8s version and security apps - (b02319c) - Shivam
- (**prompt**) ask the cluster name once, explain providers - (640a3f5) - Shivam
- (**prompt**) number the steps and link the docs - (7fa8353) - Shivam
- (**prompt**) ask if the Local cluster is for this machine or the LAN, pre-filled with this machine's IP - (a3ca257) - Shivam
- (**ui**) left-align Yes/No buttons and indent group titles - (8574694) - Shivam
- (**ui**) add a colour palette, boxes and step lists - (0a18713) - Shivam
#### Bug Fixes
- (**argocd**) list each synced app once - (183dae9) - Shivam
- (**argocd**) wait for argocd-server before reconnecting, the CLI exited silently when its Pod was moving - (e0eec13) - Shubh Gaur
- (**aws**) render Velero's extraEnvVars as the list the chart expects - (5b43c07) - Ashish Jaiswal
- (**aws**) render disaster-recovery buckets where KubeAid's charts read them - (402b1d0) - Ashish Jaiswal
- (**backup**) look for the exporter in the obmondo namespace first - (55c2939) - Ashish Jaiswal
- (**bootstrap**) don't report a refused key as a network problem - (cec31a5) - Ashish Jaiswal
- (**bootstrap**) say the cluster check is running while it runs, the terminal sat silent for up to 15s after the last step - (3fc8aee) - Shubh Gaur
- (**byoh**) dim the form fields you're not on in the BYOH prompts - (6254a07) - Shubh Gaur
- (**byoh**) safer host removal, and bind the management API to apiServerHost - (45b359d) - Shubh Gaur
- (**byoh**) don't let one host stop cluster delete, and bring reused hosts back in their pool - (3350f99) - Shubh Gaur
- (**byoh**) delete removed node groups, and roll node groups one at a time - (a7307e8) - Shubh Gaur
- (**byoh**) stop early when the KubeAid version has no BYOH controller - (675c404) - Shubh Gaur
- (**byoh**) refuse hosts already running a node, and don't read a failed SSH check as "no" - (690332d) - Shubh Gaur
- (**byoh**) wait for the dpkg lock when installing, upgrading and purging the agent - (bfd14b8) - Shubh Gaur
- (**byoh**) release dead hosts on sync, keep top-level ssh port in host overrides, check global values for control-plane rollouts - (5c0f096) - Shivam
- (**byoh**) handle host removal and pool moves in sync, guard decommission, pin agent bundle - (2d8b29f) - Shivam
- (**cluster**) show each app's namespace in cluster status - (21421b0) - Shivam
- (**cluster**) flag certificates past cert-manager's renewal time, not a fixed window - (184effa) - Shubh Gaur
- (**cluster**) flag certificates near expiry in cluster status, and colour bad states - (7f21b04) - Shubh Gaur
- (**cluster**) name the --kubeconfig path when cluster status can't read it - (75f5581) - Shubh Gaur
- (**cluster**) stop cluster recover cleanly outside AWS and Azure - (c822b61) - Ashish Jaiswal
- (**cluster**) keep clusterctl move from crashing, and harden cluster delete - (7a05575) - Ashish Jaiswal
- (**config**) don't crash config check when git has no key fields - (e924b90) - Shivam
- (**config**) list every check in config check when the SSH agent is missing - (dea92ab) - Shubh Gaur
- (**config**) say in config check when ArgoCD's key can also push - (22be0e5) - Shubh Gaur
- (**config**) refuse one key for ArgoCD and pushing only at bootstrap - (17bfb8a) - Ashish Jaiswal
- <span style="background-color: #d73a49; color: white; padding: 2px 6px; border-radius: 3px; font-weight: bold; font-size: 0.85em;">BREAKING</span>(**config**) require an SSH URL for kubeaid-config - (90de97c) - Shivam
- (**config**) refuse SSH key files with a passphrase - (561e3b9) - Shivam
- (**config**) require an odd number of BYOH control-plane nodes - (5ae8d03) - Shubh Gaur
- (**config**) default node-group labels to an empty map - (448dbd8) - Ashish Jaiswal
- (**config**) stop suggesting a personal SSH key as the ArgoCD deploy key - (4ab761d) - Ashish Jaiswal
- (**config**) keep --configs-directory in config generate's next step - (b7df6c8) - Ashish Jaiswal
- (**config**) default node-group labels to an empty map, a node group without labels failed to load - (48d4125) - Shubh Gaur
- (**delete**) wait for BYOH to finish resetting the hosts before k3d can be deleted - (3790ae2) - Shubh Gaur
- (**deps**) bump go-openapi/swag to clear the yamlutils DoS advisory - (1f4a0b3) - rishi
- (**devenv**) print the ArgoCD access box again for 'devenv create' on Local, only bootstrap has a closing panel that covers it - (1448c52) - Shubh Gaur
- (**git**) detect squash and rebase merges of the config PR - (1573b54) - Ashish Jaiswal
- (**git**) say to create the pull request before merging it, the compare link doesn't create one - (6e542bf) - Shivam
- (**k3d**) show the older K3s patch notice only when creating the cluster, an existing one keeps its image - (6a66d0b) - Shubh Gaur
- (**kube-prometheus**) default Prometheus storage to 50Gi - (a0fe598) - shubham singh mahar
- (**kubeaid-agent**) keep the values template's notes out of kubeaid-config - (2355a70) - Ashish Jaiswal
- (**local**) say why a hand-edited lanAddress is invalid - (dcd5580) - Ashish Jaiswal
- (**local**) delete the LAN kubeconfig with k3d's other files - (cb38ac8) - Ashish Jaiswal
- (**local**) don't save the detected LAN address on Ctrl+C, and save the address trimmed - (fe9c7e4) - Ashish Jaiswal
- (**local**) reject loopback, 0.0.0.0 and localhost as lanAddress - (7298340) - Shivam
- (**local**) keep the CLI on 127.0.0.1 with a separate LAN kubeconfig, validate lanAddress as IPv4 or hostname, skip VPN tunnels in the prefill - (8f3ff01) - Shivam
- (**monitoring**) write alertmanager-main once as a plain SealedSecret - (c2390ae) - Ashish Jaiswal
- (**nix**) fix the flake build, broken since go.mod required go 1.26.12 - (18d06ce) - rishi
- (**nix**) restore betterleaks 1.10.1 and limit cog's bump to kubeaid-cli - (96f07fa) - Ashish Jaiswal
- (**progress**) leave time spent waiting on the operator out of substep durations, merging the PR read like a slow step - (6b580f1) - Shubh Gaur
- (**prompt**) list every SSH agent key instead of asking which pushes - (47f2d6f) - Ashish Jaiswal
- (**prompt**) dim the form fields you're not on - (29033e8) - Shivam
- (**recover**) restore all sealed-secrets keys from S3 and Azure backups - (fd594e9) - Ashish Jaiswal
- (**upgrade**) skip the merge wait when there is nothing to commit - (2397db0) - Ashish Jaiswal
- (**velero**) leave the plugin images to KubeAid's velero chart - (191ef8a) - Ashish Jaiswal
- (**velero**) turn off the credentials Secret on AWS and update the AWS plugin - (9738696) - Ashish Jaiswal
#### Documentation
- (**byoh**) Platform9 now publishes the Ubuntu 26.04 bundles - (5c04337) - Shubh Gaur
- (**byoh**) mark BYOH as experimental - (dccfaad) - Shubh Gaur
- (**byoh**) the agents talk to the management cluster only until clusterctl move - (4011682) - Shubh Gaur
- (**byoh**) onboarding refusals, odd control planes, node group removal and rollout order - (9b9eb61) - Shubh Gaur
- (**byoh**) how BYOH provisioning, sync and upgrades work - (75d3a57) - Shubh Gaur
- (**setup**) add a setup index, an SSH key guide and a single local K3D guide - (a1540b6) - shubham singh mahar
- say bootstrap stops when a key check fails, not config check - (b607389) - Shivam
- cover config check and cluster status - (733c594) - Shivam
- open the README and Local guide with a demo of a Local cluster - (0775d00) - Shubh Gaur
- correct the deploy key guides - (cd8776d) - Ashish Jaiswal
- deploy key guides and README rewrite (#170) - (73e9b51) - Shivam Kumar
- fix stale comments on SSH key validation and render parity - (39016a9) - Ashish Jaiswal
- correct the setup guides and README against the current CLI - (96f3f46) - Ashish Jaiswal
- move the clusterctl move recovery guide into docs/operations - (bff25ed) - Ashish Jaiswal
- correct the README command table and a dead anchor - (2cac895) - shubham singh mahar
- group the docs into setup, operations, reference, architecture and development - (90b8449) - shubham singh mahar
#### Tests
- (**byoh**) drive the new kubeaid-config repo and deploy key step in the prompt flow - (55b93c3) - Shubh Gaur
- (**e2e**) follow the new prompts and step numbers - (12f4282) - Shivam
#### Build system
- bump Go to 1.26.12 and x/net to v0.64.0, allowlist GO-2026-7067 - (8b2517d) - Shivam
#### Refactoring
- (**byoh**) share repeated helpers, simplify registry and rollout code, trim comments - (034ccef) - Shivam
- (**cli**) rename binary from kubeaid-cli to clusteraid - (ded494d) - rishi
- (**cluster**) drop cluster delete's no-op grace period - (67bdf6b) - Ashish Jaiswal
- (**git**) drop the empty case in the auth mode switch - (82f392a) - Shivam
#### Miscellaneous Chores
- (**config**) refresh the embedded K8s EOL snapshot - (4df72f1) - Shivam
- (**version**) v0.34.0 - (47ce39b) - rishi
- refresh k3s image list for v1.35.12/v1.36.8/v1.37.4 - (7220640) - rishi
- point everything at the renamed Obmondo/clusteraid repo - (b36ff99) - rishi
- say repo instead of fork - (19e1cc9) - Shivam
#### Style
- (**config**) use the shared colours in config check - (dac17b5) - Shivam

- - -

## v0.33.1 - 2026-12-04
#### Features
- (**cli**) add -v and --version, only `kubeaid-cli version` worked and the usual flags failed - (23b6e63) - Shivam
- (**cli**) print the version, platform and log file when the CLI fails, so failure reports have what we need to debug them - (0481e9c) - Shivam
- (**docker**) say how to fix Docker and check for cgroup v2, k3s failed at bootstrap with no clear reason on cgroup v1 hosts - (a1d41e7) - Shivam
- (**k8s**) require Kubernetes 1.35 or newer, and drop what only older versions needed - (d2a6182) - Ashish Jaiswal
- (**k8s**) support Kubernetes 1.37, and make an end-of-life version block only cluster bootstrap - (5722595) - Ashish Jaiswal
- (**prompt**) check Docker before the config questions, users answered everything only to find out at bootstrap it couldn't be used - (6727d5b) - Shivam
#### Bug Fixes
- (**delete**) actually unpause the Cluster, a paused one never got deleted and the move retries couldn't recover - (bba7682) - Ashish Jaiswal
- (**deps**) build with Go 1.26.11 and bump x/net, x/crypto, klauspost/compress and Helm, govulncheck found 25 fixable vulnerabilities the code calls - (f70efe3) - Ashish Jaiswal
- (**deps**) bump argo-cd, grpc, go-jose, containerd and OpenTelemetry, 16 Dependabot alerts were open on them including a critical one - (2edf491) - Ashish Jaiswal
- (**git**) clear the YubiKey touch line before a failed clone exits, it stayed on screen above the error - (324863a) - Shivam
- (**k3d**) run the management cluster on k3s v1.37.3, KubeAid now ships Cluster API v1.13 - (0b519cd) - Ashish Jaiswal
- (**k3d**) pin the management cluster to k3s v1.34.13, the latest k3s is newer than Cluster API supports - (1dc1c06) - Ashish Jaiswal
- (**k3d**) use k3s images that exist for local installs and time out k3s lookups, a new k8s patch broke local bootstrap until k3s caught up - (271c379) - Shivam
- (**templates**) drop blank first and last lines that fail yamllint - (4f147b2) - iminfinity
#### Continuous Integration
- scan every release build with govulncheck, one CI job per platform - (7460f16) - Ashish Jaiswal
- scan the release binaries with govulncheck, the source scan runs the CI runner out of memory - (81e0cc8) - Ashish Jaiswal
- run govulncheck on pull requests, Dependabot misses Go standard library bugs and can't tell whether vulnerable code is called - (2825f99) - Ashish Jaiswal
- switch secret scanning from gitleaks to betterleaks - (630256b) - Divyam Azad
- scan pull requests for secrets with gitleaks - (75bdb64) - Divyam Azad
#### Refactoring
- (**cli**) return errors from command hooks to main instead of exiting, so each error prints once without usage text - (23c9961) - Shivam

- - -

## v0.33.0 - 2026-12-03
#### Features
- (**helm**) show what is blocking a failed Helm install - (0a029b7) - Shivam
- (**render**) add default labels to generated node-groups - (332475c) - kaffie-1517
#### Bug Fixes
- (**hetzner**) take ZFS pool sizes from general.yaml, drop 200 GB floor - (a332037) - Ashish Jaiswal
- (**k3d**) use registry proxy v0.10 and bind it to localhost - (fe079de) - Shivam
- (**netbird**) enable PKCE login for the NetBird mobile apps - (b32ddc2) - Ashish Jaiswal
#### Miscellaneous Chores
- (**config**) refresh the embedded K8s EOL snapshot - (2775c39) - Ashish Jaiswal

- - -

## v0.32.0 - 2026-11-24
#### Features
- (**snapshot-controller**) replace external-snapshotter with KubeAid's chart - (20457d3) - Ashish Jaiswal
#### Bug Fixes
- (**cert-manager**) keep the ServiceMonitor off at bootstrap - (3ea3303) - mdasif
- (**coredns**) map the apiserver endpoint to the LB private IP only - (7309dd2) - Ashish Jaiswal
- (**csr-approver**) drop the leading blank line that fails yamllint - (9aa1f33) - iminfinity
- (**hetzner**) let sealed-secrets adopt the pre-created cloud-credentials Secret - (ed2c77c) - shubham singh mahar
- (**sealed-secrets**) keep the ServiceMonitor off in the Argo CD app values - (0a28c5a) - mdasif
- (**sealed-secrets**) disable the ServiceMonitor on the bootstrap Helm install - (82f3df5) - mdasif
- (**tetragon**) use server-side diff so the app stops showing OutOfSync - (2ad38c1) - Shivam
- (**traefik-internal**) publish an Ingress address for Argo CD health - (78af074) - Ashish Jaiswal
- use output workspace for Docker mounts - (310a1b2) - rishi
#### Documentation
- explain SSH and YubiKey bootstrap - (11fe428) - Rishi Mondal

- - -

## v0.31.12 - 2026-10-13
#### Features
- (**azure**) install Crossplane providers from the crossplane-provider chart - (9114e0a) - Divyam Azad
#### Bug Fixes
- (**cert-manager**) enable the cert-manager ServiceMonitor - (5920db4) - mdasif
- (**storageplanner**) prefer NVMe, then SSD, then HDD for OS disks - (88a2e55) - Deepak Tiwari
#### Documentation
- organize maintainer teams - (f605c80) - rishi
#### Continuous Integration
- pin go-test-coverage to a release that builds with Go 1.26 - (d2fa475) - Divyam Azad

- - -

## v0.31.11 - 2026-09-28
#### Bug Fixes
- (**kubeone**) bind scheduler and controller-manager metrics to 0.0.0.0 - (fd0854e) - aman
#### Documentation
- (**readme**) clarify Apache-2.0 vs AGPLv3 licensing delineation - (ee47a99) - rishi
#### Tests
- (**e2e**) expect the AWS AMI prompts before the security form - (a843ac3) - aman
#### Miscellaneous Chores
- (**config**) refresh the embedded K8s EOL snapshot - (52d83a0) - aman
- (**config**) refresh embedded K8s EOL snapshot - (2f9618b) - rishi
- (**kubeone**) bump KubeOne to v1.14.3 - (df6ddc2) - aman

- - -

## v0.31.10 - 2026-09-23
#### Bug Fixes
- (**backup**) discover the exporter by its component label - (4c255b7) - Ashish Jaiswal
- (**cilium**) addig vswitch+ network interface to the list of usable devices - (34a03fd) - Archisman
- (**hetzner**) logic to put Hetzner Bare Metal servers into rescue mode - (575f18c) - Archisman
- (**templates**) emit the renamed kubeaid-security-exporter key - (0acbb2a) - Ashish Jaiswal
#### Miscellaneous Chores
- (**config**) refresh the embedded K8s EOL snapshot - (f87a59c) - aman
- (**kubeone**) bump the Cilium version to 1.20.2 - (8bcf8a6) - aman

- - -

## v0.31.9 - 2026-09-04
#### Features
- (**aws**) let a cluster name the ~/.aws profile its credentials come from - (bdb6b76) - Ashish Jaiswal

- - -

## v0.31.8 - 2026-08-26
#### Features
- (**aws**) worker node-group defaults to amd64 (c6i.xlarge), each with its own AMI - (cece3bd) - Ashish Jaiswal
- (**aws**) default to ARM (Graviton) on Ubuntu 26.04, with a 3-node default node-group - (ab1af98) - Ashish Jaiswal
- (**azure**) run AKS kube-proxy-free — Cilium replaces kube-proxy - (0763308) - Ashish Jaiswal
- (**azure**) add AKS (managed control plane) cluster support - (faeb73d) - Ashish Jaiswal
- (**config**) ask whether to deploy the optional security apps - (1ce7617) - Ashish Jaiswal
- (**kubeaid-agent**) follow the vulnerability-scanning answer for the exporter - (ffb796a) - Ashish Jaiswal
- (**prompt**) show az CLI commands for the Azure credential inputs - (a245bf8) - Ashish Jaiswal
- (**prompt**) reuse an RSA deploy key as the Azure VM login key - (a379a26) - Ashish Jaiswal
- (**prompt**) complete the Azure self-managed flow to AWS parity - (a5200cb) - Ashish Jaiswal
- give each cluster one home for configs and outputs - (7a28ff2) - Ashish Jaiswal
- round-trip every hcloud worker node-group, not just one - (18a227d) - Ashish Jaiswal
#### Bug Fixes
- (**aws**) keep the control-plane default small (t4g.medium) - (3f120da) - Ashish Jaiswal
- (**cluster**) stop the shared prepare step preempting bootstrap's config fetch - (9d4b01e) - iminfinity
- (**config**) show the saved clusters in the picker's first frame - (88b7ed2) - Ashish Jaiswal
- (**config**) ask before reusing a config in the default directory - (b73240a) - Ashish Jaiswal
- (**kubeaid-agent**) use the subchart's values key for the security exporter - (afc3b28) - Ashish Jaiswal
- (**prompt**) start fresh asks for a cluster name and writes under it - (7d33be4) - Ashish Jaiswal
- (**prompt**) stop re-asking for SSH keys the config already supplies - (6e779cd) - Ashish Jaiswal
- (**prompt**) lowercase the RSA-key validation error (staticcheck ST1005) - (bc22512) - Ashish Jaiswal
- (**prompt**) default Azure self-managed VMs to Ubuntu 26.04 - (cc31d17) - Ashish Jaiswal
- (**prompt**) name the Azure compute service in the control-plane select - (6aee407) - Ashish Jaiswal
- (**render**) strip trailing whitespace so kubeaid-config yamllint passes - (5380995) - iminfinity
- give hcloud clusters a default worker pool and stop resume wiping it - (d449710) - Ashish Jaiswal
- render hcloud worker node groups so clusters no longer come up with zero workers - (33d42de) - iminfinity
- check for cgroup in kubeone cluster upgrade with magic number - (ae2d98b) - Faizan Ahmad
- resolve lint findings and restore the prompt-package coverage gate - (c7c3695) - Ashish Jaiswal
#### Documentation
- (**readme**) quick start uses the default config location - (8ef7eeb) - Ashish Jaiswal
- (**readme**) move the k8s version matrix to docs/, drop Contributing from the TOC - (d0258f4) - Ashish Jaiswal
- (**readme**) trim the table of contents to the high-traffic sections - (66a2e98) - Ashish Jaiswal
- (**readme**) tighten the prerequisites auth table - (d68553c) - Ashish Jaiswal
- (**readme**) keep the list-style table of contents - (47ac983) - Ashish Jaiswal
- (**readme**) present prerequisites as a clear pick-one auth table - (fb6668a) - Ashish Jaiswal
- (**readme**) replace the 15-item table of contents with a one-line nav - (656949d) - Ashish Jaiswal
- (**readme**) add version, Go Report Card and docs badges - (2766ec2) - Ashish Jaiswal
- (**readme**) surface EKS/AKS support and align with the KubeAid platform framing - (00d4747) - Ashish Jaiswal
- fix architecture drift, regenerate config artifacts, guard generators in CI - (2c37110) - Ashish Jaiswal
- add the AKS workload-identity design - (320fed5) - Ashish Jaiswal
#### Tests
- answer the two new security confirms in the prompt-flow e2e tests - (f195b1d) - iminfinity
#### Continuous Integration
- bump the Go image to 1.26.5 - (4e23c70) - Ashish Jaiswal
#### Refactoring
- (**aws**) flatten the AMI resolution into guard-style helpers - (b603189) - Ashish Jaiswal
- (**config**) replace else-if validator chains with pick-then-check - (de31b59) - Ashish Jaiswal
- (**core**) extract per-cloud addon template-set selection - (25c2577) - Ashish Jaiswal
- drop remaining if/else and else-if branches - (bcd5d23) - Ashish Jaiswal
#### Miscellaneous Chores
- (**deps**) bump velero to v1.18.1 - (34d6575) - Ashish Jaiswal
- refresh k8s-eol.json from endoflife.date - (d819a3b) - Ashish Jaiswal

- - -

## v0.31.7 - 2026-08-10
#### Bug Fixes
- (**render**) always emit git's privateKeyFilePath without an agent - (7ac46a7) - Ashish Jaiswal

- - -

## v0.31.6 - 2026-08-10
#### Miscellaneous Chores
- (**version**) v0.31.5 - (8fd28c4) - Ashish Jaiswal

- - -

## v0.31.5 - 2026-08-10
#### Features
- (**aws**) add EKS (managed control plane) cluster support - (5784e53) - Ashish Jaiswal
- (**config**) ask for the ssh key path instead of failing without one - (de2089b) - Ashish Jaiswal
- (**obmondo**) write the ssh keys an install token delivers - (7e7b2df) - Ashish Jaiswal
#### Bug Fixes
- (**config**) expand ~ in ssh key paths, and refuse a key with no material - (5e1b878) - Ashish Jaiswal
#### Documentation
- add ROADMAP.md - (78510f9) - mavrick-1
- format MAINTAINERS.md as a table (#53) - (9e9ea42) - Rishi Mondal
- add email as an alternative security reporting channel - (7b89889) - mavrick-1
- add CONTRIBUTING.md and SECURITY.md - (c3c90f7) - mavrick-1
- refine adopter descriptions based on each company's actual business - (79ec708) - mavrick-1
- add Obmondo, GN, HBK, ebillet, and Officient to ADOPTERS.md - (a11cea7) - mavrick-1
- add ADOPTERS.md with an issue-based submission workflow - (0c06116) - mavrick-1
#### Miscellaneous Chores
- (**deps**) bump vulnerable dependencies flagged by dependabot - (1445c8f) - Ashish Jaiswal
- (**deps**) update argo-cd to v3.5.0 and lift the k8s v0.33 pins - (19071a0) - Ashish Jaiswal

- - -

## v0.31.4 - 2026-08-04
#### Features
- (**config**) require a parseable certificate, and keep monitoring in the gate - (398a093) - Ashish Jaiswal
- (**config**) let an opensource user enable monitoring without Obmondo certs - (3669a4a) - Ashish Jaiswal
- <span style="background-color: #d73a49; color: white; padding: 2px 6px; border-radius: 3px; font-weight: bold; font-size: 0.85em;">BREAKING</span>(**obmondo**) bootstrap from Obmondo with --token and --certname - (2c593c3) - Ashish Jaiswal
#### Documentation
- update maintainer list, drop Project Origins from GOVERNANCE.md - (5e6683f) - mavrick-1
- add GOVERNANCE.md - (4a11899) - mavrick-1
- add MAINTAINERS.md and adopt CNCF Code of Conduct - (260b0a4) - mavrick-1
#### Tests
- (**parser**) assert rendered config passes the validation that reads it - (0e907f0) - Ashish Jaiswal
#### Refactoring
- (**config**) drop the redundant monitoring check from the gate - (5f524df) - Ashish Jaiswal
- (**config**) keep the predicates on config, drop the query package - (019c5d3) - Ashish Jaiswal
- (**config**) name the new packages under pkg/config - (5e80ad7) - Ashish Jaiswal
- (**config**) make pkg/config a leaf so its schema can be validated anywhere - (f0d555b) - Ashish Jaiswal
- (**config**) mirror the two core/v1 types instead of importing them - (ec3fd19) - Ashish Jaiswal
- (**render**) extract a leaf package for config rendering - (8c8c493) - Ashish Jaiswal
- (**types**) move Parsed and the storage types into leaf packages - (8513bdd) - Ashish Jaiswal
#### Miscellaneous Chores
- relicense from AGPL-3.0 to Apache-2.0 - (8da2ca5) - mavrick-1

- - -

## v0.31.3 - 2026-08-03
#### Features
- (**cli**) add config schema command to publish the form spec - (4a7a053) - Ashish Jaiswal
- (**config**) locate cluster configs by --cluster-name - (c2f8016) - Ashish Jaiswal
- (**config**) tag basic fields and when-conditions, close prompt-only validation gaps - (57abf6b) - Ashish Jaiswal
- (**generators**) read validate, tier and when struct tags - (bd5faa4) - Ashish Jaiswal
- (**obmondo**) fetch cluster config via --connect-obmondo - (d30e0fc) - Ashish Jaiswal
- (**prompt**) extract pure Render, export field validators to pkg/config/validate - (1b87ee3) - Ashish Jaiswal
- (**schema**) emit a JSON form spec for the add-cluster web form - (910b41a) - Ashish Jaiswal
#### Bug Fixes
- (**config**) create the configs directory 0700, not 0750 - (e6ce1bf) - Ashish Jaiswal
- (**config**) keep cluster-name validation narrow at parse time - (19059b3) - Ashish Jaiswal
- (**generators**) resolve embedded struct fields in a deterministic order - (7dfb512) - Ashish Jaiswal
- (**obmondo**) take the certname from the certificate CN - (aa65d26) - Ashish Jaiswal
- (**prompt**) write golden fixtures 0600 to satisfy gosec G306 - (792524c) - Ashish Jaiswal
#### Revert
- (**cli**) remove the add-cluster form-spec JSON export - (3d24707) - Ashish Jaiswal
- (**config**) drop the tier/when struct-tag machinery - (eb09d2f) - Ashish Jaiswal
#### Refactoring
- (**obmondo**) flatten the general.yaml existence check - (f994e69) - Ashish Jaiswal
- (**repository**) repository URL parsing logic refactored into the dedicated repository package - (eaa429e) - Archisman

- - -

## v0.31.2 - 2026-07-27
#### Features
- address the prompt and bootstrap papercuts from issue #21 - (a7aad2a) - Ashish Jaiswal
#### Bug Fixes
- (**lint**) check fmt.Fprintln returns in renderResourceTable - (6b1dd64) - Ashish Jaiswal
#### Miscellaneous Chores
- (**k8s-eol**) refresh embedded endoflife.date snapshot - (1ccc2de) - Ashish Jaiswal

- - -

## v0.31.1 - 2026-07-23
#### Features
- (**sync**) gate the whole run behind an upfront confirmation - (31e208c) - Ashish Jaiswal

- - -

## v0.31.0 - 2026-07-22
#### Features
- add backup status - (6a619dd) - Ashish Jaiswal
#### Bug Fixes
- (**backup**) look in monitoring first, and clarify the report - (9c968b3) - Ashish Jaiswal
- (**cog**) push releases to the gitea remote, not the nonexistent github one - (cf46a7b) - Ashish Jaiswal
#### Continuous Integration
- add GitHub Actions workflow - (7af1e11) - Sanskar Bhushan

- - -

## v0.30.0 - 2026-07-16
#### Features
- (**config**) make NetBird optional for workload clusters - (f049b43) - Ashish Jaiswal
- (**hetzner**) boot bare-metal servers into rescue instead of full OS install - (ec1be3f) - Archisman
- (**netbird**) emit clusterName + flat groups for the operator chart - (e3ae4fd) - Ashish Jaiswal
- (**netbird**) name the NetworkRouter after the cluster - (0a47359) - Ashish Jaiswal
- (**netbird**) match operator values to the shared-group chart structure - (f02faeb) - Ashish Jaiswal
- update kubeconfig path for local provider - (71cf1a3) - Shubham Gupta
#### Bug Fixes
- compare ZFS disk types instead of device names in alikeness check - (89db15d) - aman
#### Documentation
- (**spec**) make NetBird optional for workload clusters (prompt gate) - (3de317e) - Ashish Jaiswal
- (**todo**) capture day-2 cloud instance-type sync design - (101ea81) - Ashish Jaiswal
- add a diagram to the disk layout setup docs - (bc4c68d) - Archisman

- - -

## v0.29.8 - 2026-07-07
#### Bug Fixes
- (**ci**) run Trivy in filesystem mode so the release scan stops failing - (a0bec02) - Ashish Jaiswal
- (**config**) name the server when its pre-requisite checks fail - (311f5b8) - Ashish Jaiswal
- (**upgrade**) make the downgrade rejection actionable - (6b4fc8a) - Ashish Jaiswal
#### Documentation
- (**readme**) correct KubeOne range to v1.33-v1.35, readable doc links, de-dup DEVELOPMENT.md - (9f71ce1) - Ashish Jaiswal
- (**readme**) restructure the Kubernetes version support section for readability - (a422452) - Ashish Jaiswal
- (**readme**) 'your own' KubeAid Config repo, not 'per-customer' - (b378fab) - Ashish Jaiswal
- (**readme**) SSH agent is optional (private key works too); bullet the per-target provisioning flow - (323c79f) - Ashish Jaiswal
- (**readme**) trim implementation trivia from the architecture intro - (5c35eac) - Ashish Jaiswal
- (**todo**) drop the removed-OIDC items (apiserver auth, groups-scope verify); fix title and a stale line ref - (2fc4a7e) - Ashish Jaiswal
- add docs/troubleshooting.md from the TODO notes; link it in the README and drop the fulfilled TODO section - (1e8f447) - Ashish Jaiswal
- finish OIDC->clusterProxy migration in netbird-vpn-architecture and keycloak-bootstrap - (2ebc47f) - Ashish Jaiswal
- kube-apiserver access is via the NetBird clusterProxy, not OIDC; drop the sunset Go Report Card badge - (c279097) - Ashish Jaiswal
- kubeaid-cli is a single binary; clarify K3D is CAPI-only - (2a0bef8) - Ashish Jaiswal
- add Kubernetes version matrix, tidy README, fix stale references - (3495977) - Ashish Jaiswal

- - -

## v0.29.7 - 2026-07-06
#### Features
- (**bootstrap**) clearer phases and a next-steps panel for every cluster - (5202763) - Ashish Jaiswal
- (**bootstrap**) fail fast on unhealthy Bare Metal hosts - (fe0df46) - Ashish Jaiswal
- (**bootstrap**) stream KubeOne output to the run log - (a721aee) - Ashish Jaiswal
- (**cli**) 'cluster sync' reconciles Bare Metal clusters via KubeOne - (397557e) - Ashish Jaiswal
- (**config**) kubelet tuning for Bare Metal hosts via general.yaml - (4f34358) - Ashish Jaiswal
- (**sync**) reconcile kubelet tuning after operator consent - (23c4bac) - Ashish Jaiswal
- (**upgrade**) consent-gated PDB handling for single-node drains - (80b1210) - Ashish Jaiswal
#### Bug Fixes
- (**azure**) correct OpenID provider SSH public key validation - (a9b6cfc) - Ashish Jaiswal
- (**bootstrap**) advertise 'cluster sync' only on Bare Metal - (a2349be) - Ashish Jaiswal
- (**bootstrap**) single kubeaid-config PR on Bare Metal bootstrap - (a585ca1) - Ashish Jaiswal
- (**bootstrap**) create the outputs dir before saving the kubeconfig - (4d8f57d) - Ashish Jaiswal
- (**bootstrap**) skip management-cluster steps on the Bare Metal path - (0be5f88) - Ashish Jaiswal
- (**bootstrap**) fail fast when the Docker daemon is unreachable - (300dc93) - Ashish Jaiswal
- (**cli**) day-2 PRs carry the general.yaml copy too - (95e8f8a) - Ashish Jaiswal
- (**cli**) show progress output for 'cluster upgrade' and 'cluster sync' - (5669e02) - Ashish Jaiswal
- (**config**) collect Bare Metal hosts in the prompt; reject host-less configs at parse - (9ef6067) - Ashish Jaiswal
- (**upgrade**) explain the valid targets when rejecting a downgrade - (6f44afe) - Ashish Jaiswal
- (**upgrade**) reconcile manifest-only changes at the target version - (cb49be4) - Ashish Jaiswal
#### Miscellaneous Chores
- (**lint**) zero out the repo-wide golangci findings - (d4d62ac) - Ashish Jaiswal
- (**lint**) make the NetBird token-choice switch exhaustive - (c0f1656) - Ashish Jaiswal
#### Style
- (**core**) put the first argument of multiline calls on its own line - (159f8dc) - Ashish Jaiswal

- - -

## v0.29.6 - 2026-07-05
#### Features
- <span style="background-color: #d73a49; color: white; padding: 2px 6px; border-radius: 3px; font-weight: bold; font-size: 0.85em;">BREAKING</span>(**cluster**) make 'cluster upgrade' GitOps driven - no flags, no provider subcommands - (bd861eb) - Ashish Jaiswal
- (**cluster**) day-2 K8s version upgrades for the Bare Metal (KubeOne) provider - (ea62151) - Ashish Jaiswal
- (**kubeone**) bump KubeOne to v1.13.5, supporting K8s v1.33 - v1.35 - (1e10ae7) - Ashish Jaiswal
- <span style="background-color: #d73a49; color: white; padding: 2px 6px; border-radius: 3px; font-weight: bold; font-size: 0.85em;">BREAKING</span>(**netbird**) workload access via clusterProxy; remove kube-apiserver OIDC - (d28d4a8) - Ashish Jaiswal
#### Bug Fixes
- (**cli**) report embedded VCS build info from plain 'go build' binaries - (cc411f7) - Ashish Jaiswal
- (**hetzner**) wait until all bare-metal servers are attached to vSwitch - (da06d7e) - Archisman
- (**hetzner**) retry vSwitch attach on VSWITCH_IN_PROCESS so all servers attach - (af8a617) - Archisman
#### Miscellaneous Chores
- (**cli**) consistent command descriptions - (d6edc1f) - Ashish Jaiswal

- - -

## v0.29.5 - 2026-07-03
#### Features
- (**config**) re-running config generate edits the existing config - (d12c763) - Ashish Jaiswal
- (**config**) default kube-prometheus to v0.18.0; support k8s 1.36 - (3b4f903) - Ashish Jaiswal
- (**hetzner**) render single-node public control-plane for any cluster type - (497c31b) - Ashish Jaiswal
- (**hetzner**) skip the NAT gateway for the single-node public VPN topology - (2c675a9) - Ashish Jaiswal
- (**hetzner**) derive the single-node public-control-plane VPN topology - (524d0af) - Ashish Jaiswal
- (**netbird**) show the kubeseal SealedSecret command for durable token setup - (7f2522b) - Ashish Jaiswal
- (**netbird**) interactive API-key gate with paste-now, wait, or defer - (3491152) - Ashish Jaiswal
- (**netbird**) render netbird-operator networkRouter/networkResources/clusterProxy from config - (8dd47ef) - Ashish Jaiswal
- (**prompt**) collect the NetBird API key for workload clusters - (f291513) - Ashish Jaiswal
- (**prompt**) ask for the internal apps domain in plain terms - (dc13ca9) - Ashish Jaiswal
- (**traefik**) enable internal traefik-internal instance when a NetBird Mgmt key is set - (48b27c1) - Ashish Jaiswal
#### Bug Fixes
- (**argocd**) recover helm release stuck in non-deployed state via upgrade - (b9e9039) - Ashish Jaiswal
- (**bootstrap**) run host-firewall lockdown before disabling the control-plane LB - (0aa82a0) - Ashish Jaiswal
- (**hetzner**) default LB private-IP targets on vpn-type clusters - (13ca7bd) - Ashish Jaiswal
- (**netbird**) reject a mesh DNS zone equal to the control-plane or Mgmt domain - (822a258) - Ashish Jaiswal
- (**prompt**) Early Adopter risk is Medium, not Medium-High - (3fc4b0b) - Ashish Jaiswal
- (**vpn**) print Keycloak create-user box before the NetBird operator gate - (43cbca4) - Ashish Jaiswal
#### Documentation
- (**hetzner**) cut the storage-plan VG0.Size comment to the why - (9c01d95) - Ashish Jaiswal
- (**netbird**) plain-language token prompt; trim the operator values header - (1eee77f) - Ashish Jaiswal
- (**netbird**) record the mesh-objects TODO; cut comments to purpose + why - (dd8a3e4) - Ashish Jaiswal
#### Tests
- (**config**) fix the HCloud control-plane LB endpoint validation test - (6fd9c76) - Ashish Jaiswal
#### Refactoring
- (**hetzner**) reuse $preCreatedLB for loadBalancer.enabled - (7554706) - Ashish Jaiswal
- (**hetzner**) name the chart-values topology conditions - (8a11899) - Ashish Jaiswal
- (**netbird**) move bootstrap-side NetBird orchestration to pkg/core/netbird - (d4e70e7) - Ashish Jaiswal
- (**netbird**) drop clusterProxy.clusterName, derive from cluster.name - (84261ff) - Ashish Jaiswal
- (**netbird**) drive operator router + traefik-internal resource from convention, not config - (8113ce9) - Ashish Jaiswal
- (**traefik**) deploy traefik-internal as its own ArgoCD app - (7b3fc90) - Ashish Jaiswal
- (**ui,config**) extract shared next-steps UI and cluster predicates - (2c45235) - Ashish Jaiswal
#### Miscellaneous Chores
- anonymize real cluster names in fixtures and comments - (14f91df) - Ashish Jaiswal

- - -

## v0.29.4 - 2026-07-01
#### Features
- (**capi**) wait for control-plane rollout to settle before workload installs - (ae0309e) - Ashish Jaiswal
- (**hetzner**) default hcloud nodes to ubuntu-26.04 - (5a395ec) - Ashish Jaiswal
#### Bug Fixes
- (**hetzner**) ignore immutable installImage on HetznerBareMetalMachine - (50fcf9d) - Ashish Jaiswal
- (**hetzner**) stop comment trim markers gluing CCM values keys - (e1ac2f6) - Archisman, *Claude Opus 4.8*
- (**hetzner**) never enable networking on the robot CCM - (824bdbb) - Ashish Jaiswal
- (**hetzner**) two CCMs for hybrid; fix HCloud CP InternalIP on bare-metal - (a28a5d3) - Ashish Jaiswal
- (**sealed-secrets**) recover a failed/superseded release via helm upgrade - (c136c71) - Ashish Jaiswal

- - -

## Unreleased
#### Bug Fixes
- (**hetzner**) two CCMs for hybrid: ccm-hcloud (networking + LBs) + ccm-hetzner (robot); fix hybrid HCloud CP InternalIP

- - -
## v0.29.3 - 2026-06-30
#### Features
- (**hetzner**) config-drive the NAT-gateway server type - (a13d5a8) - Ashish Jaiswal
- (**hetzner**) single ccm-hetzner CCM for all modes; drop ccm-hcloud - (c652de7) - Ashish Jaiswal
#### Bug Fixes
- (**deps**) update azure-sdk-for-go monorepo - (e5e8aca) - Renovate Bot
- (**deps**) update aws-sdk-go-v2 monorepo - (9839267) - Renovate Bot
- (**deps**) update module github.com/argoproj/argo-cd/v2 to v2.14.21 - (91024aa) - Renovate Bot
- using CPX22 for NAT gateway, shorter management cluster name, reading network and vSwitch subnet CIDR from config - (47c49b6) - Archisman
#### Refactoring
- (**hetzner**) tidy vSwitch CIDR handling - (6b8f2f6) - Ashish Jaiswal

- - -

## v0.29.2 - 2026-06-29
#### Features
- (**rook-ceph**) only deploy on Hetzner bare-metal with >= 3 worker nodes - (eaca546) - Ashish Jaiswal
- (**storagectl**) make `plan` a read-only dry run - (6371dc3) - Ashish Jaiswal
#### Bug Fixes
- (**storageplanner**) trim the 'primary' ZFS pool, not 'rpool' - (ec637f9) - Ashish Jaiswal
- (**storageplanner**) provision blank disks instead of aborting the plan - (d85c64a) - Ashish Jaiswal
#### Documentation
- (**readme**) fix build command from `make build-cli` to `make build` - (d1ba5d8) - shubham singh mahar, *Claude Opus 4.8*

- - -

## v0.29.1 - 2026-06-26
#### Features
- (**hcloud**) verify stun/turn DNS resolves to the Coturn Floating IP - (ad2d6fc) - Ashish Jaiswal
- (**hcloud**) deploy hcloud-fip-controller + run Coturn as a host-network DaemonSet - (34e7933) - Ashish Jaiswal
- (**hcloud**) provision a Coturn Floating IP for multi-CP VPN clusters - (bb5e12b) - Ashish Jaiswal

- - -

## v0.29.0 - 2026-06-26
#### Features
- (**cilium**) render the host-firewall policy for bare-metal nodes - (624e767) - Ashish Jaiswal
- (**cluster**) apply the Cilium host firewall at the end of bootstrap - (75823b2) - Ashish Jaiswal
#### Bug Fixes
- (**hetzner**) show "Created NAT Gateway" before the YubiKey SSH prompt - (83f785d) - Ashish Jaiswal
- (**hetzner**) provision NAT gateway as x86 cx23 instead of ARM cax11 - (bb1f987) - Ashish Jaiswal
- (**local**) don't wait on CAPI apps the local provider never renders - (70d442d) - asgerthomsen123, *Claude Opus 4.8 (1M context)*
#### Refactoring
- <span style="background-color: #d73a49; color: white; padding: 2px 6px; border-radius: 3px; font-weight: bold; font-size: 0.85em;">BREAKING</span>(**firewall**) remove the Hetzner Robot firewall - (551bd29) - Ashish Jaiswal
#### Miscellaneous Chores
- (**lint**) clear pre-existing golangci-lint findings - (e1b18d9) - Shubham Gupta

- - -

## v0.28.0 - 2026-06-20
#### Features
- <span style="background-color: #d73a49; color: white; padding: 2px 6px; border-radius: 3px; font-weight: bold; font-size: 0.85em;">BREAKING</span>(**cli**) remove login command and klist registry - (8242cd9) - Ashish Jaiswal
#### Bug Fixes
- (**hetzner**) drop ash from ARM NAT-gateway location list - (9141a67) - Ashish Jaiswal
#### Refactoring
- (**hetzner**) drop auto kubernetes.<dnsZone> apiserver cert SAN - (c4158a3) - Ashish Jaiswal

- - -

## v0.27.0 - 2026-06-16
#### Features
- (**cert-manager**) post-bootstrap hint when no usable issuer is configured - (bdb16f1) - Ashish Jaiswal
- (**cert-manager**) DNS-01 ClusterIssuer for mesh-exposed services - (a41319a) - Ashish Jaiswal
- <span style="background-color: #d73a49; color: white; padding: 2px 6px; border-radius: 3px; font-weight: bold; font-size: 0.85em;">BREAKING</span>(**config**) remove teleportAgent and teleport-kube-agent rendering - (265b91e) - Ashish Jaiswal
- (**config**) netbird.dnsZone field with <cluster-name>.local default - (a20a3b2) - Ashish Jaiswal
- (**firewall**) bare-metal Robot firewall — config, per-role rulesets, apply tool - (3e788f5) - Ashish Jaiswal
- (**hetzner**) add Robot stateless firewall client (MVP, not yet wired) - (ae84c3e) - Ashish Jaiswal
- (**login**) pre-flight the chosen OIDC issuer's discovery endpoint - (c7ec359) - Ashish Jaiswal
- (**login**) choose the OIDC issuer when a cluster trusts more than one - (8adbefa) - Ashish Jaiswal
- (**prompt**) ask the NetBird mesh DNS zone for every cluster type - (f4ffaa5) - Ashish Jaiswal
- (**templates**) default apiserver cert SAN kubernetes.<netbird-dns-zone> - (b3c48e1) - Ashish Jaiswal
#### Bug Fixes
- (**baremetal**) default wipeDisks to false to avoid OS-upgrade data loss - (d95ac73) - Ashish Jaiswal
- (**baremetal**) default wipeDisks to true - (5ddc851) - Ashish Jaiswal
- (**cert-manager**) always render the HTTP-01 catch-all solver - (8a4ba16) - Ashish Jaiswal
- (**constants**) correct the Obmondo SRE Keycloak issuer URL - (e00cecc) - Ashish Jaiswal
- (**login**) request offline_access so kubelogin refreshes silently - (86b3443) - Ashish Jaiswal
#### Documentation
- (**config**) surface acmeDNS01 + acme.cloudflareApiToken in scaffolds - (b2b5ef4) - Ashish Jaiswal
- (**firewall**) explain Robot firewall vs Cilium host netpol choice - (1a7e877) - Ashish Jaiswal
- (**keycloak**) document Obmondo SRE access setup - (fcb5ae0) - Ashish Jaiswal
- (**readme**) list the login command and index the operator docs - (05b5a5d) - Ashish Jaiswal
- (**spec**) netbird mesh DNS zone + apiserver cert SANs - (79a00e9) - Ashish Jaiswal
- (**todo**) pin concrete port rules for Hetzner Robot firewall - (3b90adc) - Ashish Jaiswal
- (**todo**) file Hetzner Robot stateless-firewall lock-down for bare-metal - (5115a7e) - Ashish Jaiswal
- how to use kubeaid-cli login - (2010d32) - Ashish Jaiswal
- add Hetzner bare-metal network surface reference - (8f4bae6) - Ashish Jaiswal
#### Refactoring
- (**certsans**) netbird DNS zone is operator-supplied, no <cluster>.local default - (c2c0e3d) - Ashish Jaiswal
- (**certsans**) drop the redundant hcloud loadBalancer.extraCertSANs - (d3bfd89) - Ashish Jaiswal

- - -

## v0.26.0 - 2026-06-12
#### Features
- (**hetzner**) generate per-cluster kubelet-csr-approver values from Robot API - (163fb79) - Ashish Jaiswal
- (**klist**) resolve cluster identity by in-YAML name, not filename - (627b35f) - Ashish Jaiswal
- (**login**) fall back to the full klist registry when NetBird is empty - (7457929) - Ashish Jaiswal
- (**netbird-operator**) wire the Mgmt API token + managementURL end to end - (0db865b) - Ashish Jaiswal
- (**storagectl**) allow pinning version from general.yaml - (1bc5d7b) - Ashish Jaiswal
- (**wait**) log Machine progress in the background after wait succeeds - (92faee1) - Ashish Jaiswal
#### Bug Fixes
- (**capi-cluster**) stop apiServer fusing onto the last Hetzner region - (88d3809) - Ashish Jaiswal
- (**capi-cluster**) emit controlPlane.apiServer for Hetzner, not just AWS - (92d5b53) - Ashish Jaiswal
- (**cli**) re-register the login subcommand on the root command - (fac94cb) - Ashish Jaiswal
- (**login**) always prompt in the NetBird-empty fallback, never auto-login - (60af774) - Ashish Jaiswal
- (**prompt**) rewrite NetBird setup-key guidance with dialog field values - (82de8e0) - Ashish Jaiswal
- (**prompt**) require Cloud API token for every Hetzner mode - (5d348cb) - Ashish Jaiswal
- (**secrets**) emit the hcloud key for bare-metal clusters too - (fa2ae0e) - Ashish Jaiswal
- (**ux**) rename "Main cluster Machines provisioned" to reflect what's checked - (3989bd6) - Ashish Jaiswal
- (**wait**) require v1beta2 Ready=True on counted CP/worker Machines - (8d84e72) - Ashish Jaiswal
- (**wait**) require 1 CP + 1 worker Machine Running before declaring main cluster ready - (c8fd186) - Ashish Jaiswal
- (**wait-table**) truncate long Status messages so the table grid survives - (a3558a2) - Ashish Jaiswal
- (**wwns**) sort HetznerBareMetalHost.WWNs for byte-stable renders - (a22cb0e) - Ashish Jaiswal
#### Documentation
- (**keycloak**) document groups scope, verified-email, and group RBAC - (c27ce8c) - Ashish Jaiswal
- (**todo**) OIDC-on-Hetzner retrofit + Keycloak groups-scope check - (285e23b) - Ashish Jaiswal
- drop the release-pin caveat from the add-worker runbooks - (49a3a9e) - Ashish Jaiswal
- how to add a bare-metal worker (kubeaid-cli flow + manual flow) - (67a857d) - Ashish Jaiswal
#### Refactoring
- (**audit-logging**) align audit paths with upstream kubeadm layout - (58d3296) - Ashish Jaiswal
- (**csr-approver**) switch values file to standard tmpl pattern - (c03896b) - Ashish Jaiswal
#### Miscellaneous Chores
- (**hetzner-robot**) bump ArgoCD sync-order to 5 - (134074b) - Ashish Jaiswal

- - -

## v0.25.0 - 2026-06-10
#### Features
- (**wait**) overlay live HBMM status onto the bare-metal wait table - (93251cd) - Ashish Jaiswal
#### Bug Fixes
- (**storagectl**) pass two writers to CreateLogger to avoid panic - (1d74c0c) - Ashish Jaiswal
- (**storageplan**) use VG0.Size (not RootVolumeSize) as the OS reserve - (8420a46) - Ashish Jaiswal

- - -

## v0.24.0 - 2026-06-10
#### Features
- (**bootstrap**) surface InfrastructureProvider conditions during sync - (489c28e) - Ashish Jaiswal
- (**config**) move the interactive prompt to `config generate` - (3e4c039) - Ashish Jaiswal
- (**hetzner**) drop HCloud API token requirement for pure bare-metal - (1de68d8) - Ashish Jaiswal
- (**hetzner**) auto-create vSwitch for pure bare-metal mode - (791087f) - Ashish Jaiswal
- (**netbird**) pause bootstrap until operator API-key Secret exists - (4316883) - Ashish Jaiswal
- (**prompt**) implement interactive config resume and state management - (27f9aaf) - Shubham Gupta
- (**prompt**) hetzner bare-metal UX polish + hybrid mode + secrets quoting - (25b4c50) - Ashish Jaiswal
- (**prompt**) hetzner bare-metal hosts via add-loop with Robot validation - (929f931) - Ashish Jaiswal
- (**storageplan**) render the approval layout as a bordered box - (fb3ed7d) - Ashish Jaiswal
- (**storageplan**) compact per-group composition + ZFS sub-volume summary - (b2195ea) - Ashish Jaiswal
- (**verify**) check Keycloak + NetBird endpoints before declaring bootstrap done - (082c073) - Ashish Jaiswal
- add Obmondo support configuration and validation in prompts and tests - (2a8516c) - Shubham Gupta
- enhance prompt configuration and validation logic also add comprehensive tests - (93cff46) - Shubham Gupta
#### Bug Fixes
- (**argo**) upsert the kubeaid-agent project role so re-runs are idempotent - (9849bda) - Ashish Jaiswal
- (**argo**) wait only for child Apps the root sync actually created - (fa227e4) - Ashish Jaiswal
- (**argocd-sync**) classify all codes.Unavailable as transient - (02acad0) - Ashish Jaiswal
- (**argocd-sync**) retry Sync on transient port-forward failures - (15d23ef) - Ashish Jaiswal
- (**capi**) drop customer-id suffix from InfrastructureProvider name - (8759a43) - Ashish Jaiswal
- (**capi-cluster**) pin kubeaid-storagectl version to kubeaid-cli release - (709e2ab) - Ashish Jaiswal
- (**ccm**) run hcloud CCM as a DaemonSet to dodge hostPort surge deadlock - (efbf6ce) - Ashish Jaiswal
- (**config**) require hetzner.apiToken for every mode including bare-metal - (d7f7cd4) - Ashish Jaiswal
- (**git**) prompt to retry when GPG commit signing fails mid-bootstrap - (67247c8) - Ashish Jaiswal
- (**hetzner**) render controlPlane.endpoint.host for bare-metal clusters - (df7e8c4) - Ashish Jaiswal
- (**hetzner**) always emit hcloud key in cloud-credentials, including bare-metal - (5e2a361) - Ashish Jaiswal
- (**hetzner**) skip kubeaidStoragectl block for non-bare-metal clusters - (dcca23a) - Ashish Jaiswal
- (**hetzner**) emit controlPlane.bareMetal.zfs.size to satisfy CAPH chart - (29fc46d) - Ashish Jaiswal
- (**hetzner**) populate controlPlane.regions from Robot DCs on bare-metal - (119c94c) - Ashish Jaiswal
- (**hetzner**) route storage-plan SSH through SSH_AUTH_SOCK - (ea15615) - Ashish Jaiswal
- (**hetzner**) route HBMS reachability probe through SSH_AUTH_SOCK - (03846af) - Ashish Jaiswal
- (**hetzner**) reuse SSH key registered under a different name - (87c483e) - Ashish Jaiswal
- (**installimage**) default bare-metal image to Ubuntu 26.04 zstd - (632e3d5) - Ashish Jaiswal
- (**k3d**) scope bootstrap cluster name to target cluster - (7a02a11) - Ashish Jaiswal
- (**netbird**) override dashboard AUTH_SUPPORTED_SCOPES to match Keycloak scope - (1397500) - Ashish Jaiswal
- (**netbird**) verify the bootstrap operator is on the right mesh - (96c9609) - Ashish Jaiswal
- (**secrets**) drop trim markers on comment blocks in cloud-credentials templates - (a22c741) - Ashish Jaiswal
- (**yubikey-prompt**) skip "Tap YubiKey" hint on file-backed SSH paths - (31ddff5) - Ashish Jaiswal
#### Documentation
- (**bare-metal**) document CheckDisk permanent-error recovery - (7d5ca5f) - Ashish Jaiswal
- (**post-bootstrap**) rewrite break-glass section with concrete commands - (78b180b) - Ashish Jaiswal
- (**todo**) capture findings from the netbird-mgmt-com bootstrap - (654af90) - Ashish Jaiswal
- (**todo**) record storagectl dev-version detect + helm-values preflight - (48b968f) - Ashish Jaiswal
- (**todo**) record the kubeaid-cli login mesh-check follow-up - (135e61b) - Ashish Jaiswal
- add Puppet Server certificate generation guide via HTTP API - (a71deb9) - Shubham Gupta
- rewrite bare-metal-provisioning to match the actual flow - (8fc2435) - Ashish Jaiswal
- add rescue-first bare-metal provisioning design - (8ecfc8f) - Ashish Jaiswal
#### Refactoring
- (**capi**) drop per-customer namespace suffix from GetCapiClusterNamespace - (c4773bd) - Ashish Jaiswal
- (**hetzner**) drop static zfs.size literals, persist on approval instead - (f2b26e1) - Ashish Jaiswal
- change module name to github.com/Obmondo/kubeaid-cli/ - (8c1d671) - Shubham Gupta
#### Miscellaneous Chores
- (**bootstrap**) show per-substep progress through the bare-metal path - (e20a1b7) - Ashish Jaiswal
- (**bootstrap**) hide OIDC issuer re-probe from the progress bar - (f2a59b1) - Ashish Jaiswal
- (**config**) trim verbose struct docs leaking into sample configs - (cb1d676) - Ashish Jaiswal
- (**hetzner**) pool SSH connections per host within prereq-infra - (2f38232) - Ashish Jaiswal
- (**hetzner**) spell out "HBMS" in user-facing strings - (68981ee) - Ashish Jaiswal
- (**hetzner**) surface YubiKey-touch prompt during HBMS reachability poll - (07e44de) - Ashish Jaiswal
- (**hetzner**) bump HBMS OS-install wait from 12 to 20 minutes - (937c0b4) - Ashish Jaiswal
- (**lint**) fix gofumpt, goconst, unparam findings - (da79bac) - Ashish Jaiswal
- (**prompt**) drop the cluster-name prefix from the worker default - (91a8680) - Ashish Jaiswal
- (**storageplan**) spell out the 2-disk requirement in the error - (b9ad412) - Ashish Jaiswal
- (**storageplan**) log every lsblk row + dropped-disk reasons - (08db3b2) - Ashish Jaiswal
- (**storageplan**) surface scanned-disk inventory on allocation failure - (16efd2e) - Ashish Jaiswal
- (**storageplan**) collapse alike layouts in the per-group display - (c4330bd) - Ashish Jaiswal

- - -

## v0.23.0 - 2026-05-18
#### Features
- (**argocd-apps**) render traefik + LE ClusterIssuer for managed Keycloak - (c886bcd) - Ashish Jaiswal
- (**argocd-apps**) conditional keycloakx + cloudnative-pg rendering - (e66215f) - Ashish Jaiswal
- (**bootstrap**) show elapsed run time in the next-steps panel title - (5e4014f) - Ashish Jaiswal
- (**bootstrap**) inline Keycloak password + OIDC-only netbird up in panel - (3a72eb5) - Ashish Jaiswal
- (**bootstrap**) add post-bootstrap next-steps panel for VPN clusters - (a34e2fb) - Ashish Jaiswal
- (**bootstrap**) gate on cert-manager Certificates being Ready - (7e87a8d) - Ashish Jaiswal
- (**bootstrap**) gate post-provisioning on CP Nodes' networking-ready - (e85ac79) - Ashish Jaiswal
- (**bootstrap**) fail fast when workload bootstrap can't reach the mesh - (2606c7f) - Ashish Jaiswal
- (**bootstrap**) workload-cluster OIDC pre-flight banner + how-to doc - (9c3aa91) - Ashish Jaiswal
- (**capi-cluster**) pass KubeaidFork.Version to chart's global.kubeaid.version - (43c10e5) - Ashish Jaiswal
- (**cli**) add login subcommand for klist-based kubeconfig generation - (40d7298) - Ashish Jaiswal
- (**config**) allow keycloak reference on workload clusters (mode=external) - (f91f5e5) - Ashish Jaiswal
- (**config**) auto-derive apiServer.oidc from cluster.keycloak when managed - (e4a426f) - Ashish Jaiswal
- (**config**) drop commit-hash kubeaid version, reject 'latest', probe remote at validate - (7604f07) - Ashish Jaiswal
- (**config**) allow cluster.keycloak.mode=external on VPN clusters - (1bd9725) - Ashish Jaiswal
- (**config**) add cluster.netbird.{stunDNS,turnDNS,turnUser} - (04bf6e7) - Ashish Jaiswal
- (**config**) require cluster.acmeEmail for managed Keycloak - (5452fd8) - Ashish Jaiswal
- (**config**) cluster.keycloak schema + validation - (f968321) - Ashish Jaiswal
- (**config**) keycloak/OIDC apiServer block + pre-bootstrap discovery probe - (1130587) - Ashish Jaiswal
- (**core**) split managed-vs-VPN-cluster gates and template lists - (23a80bd) - Ashish Jaiswal
- (**git**) GPG-sign commits when YubiKey GPG card is present - (e5e8756) - Ashish Jaiswal
- (**git**) box the PR-merge prompt with lipgloss to match the DNS table - (8b23930) - Ashish Jaiswal
- (**git**) show clickable PR URL in WaitUntilPRMerged prompt - (6100da7) - Ashish Jaiswal
- (**git**) wait for operator ENTER instead of polling for PR merge - (04fb147) - Ashish Jaiswal
- (**goreleaser**) publish standalone kubeaid-storagectl binary asset - (573c2aa) - Ashish Jaiswal
- (**hcloud**) enable deletion protection on critical HCloud resources - (1e76dff) - Rishi
- (**hcloud**) expose control-plane LB IPs for chart-side cert SAN + CoreDNS patch - (b1beb17) - Ashish Jaiswal
- (**hcloud**) implement NAT persistence and improve CCM configuration - (896255e) - Sanskar Bhushan
- (**hcloud-lb**) surface CCM SyncLoadBalancerFailed events during LB wait - (af98691) - Ashish Jaiswal
- (**hetzner**) post-Traefik DNS wait for ingress-LB FQDNs - (ab004a6) - Ashish Jaiswal
- (**hetzner**) bound DNS-wait to 5min, show timer + retry, OS resolver only - (b97c328) - Ashish Jaiswal
- (**hetzner**) render DNS-wait status as a lipgloss table - (47a8b4d) - Ashish Jaiswal
- (**hetzner**) wait for stun/turn DNS too, redraw status table in place - (058acb8) - Ashish Jaiswal
- (**hetzner**) pre-create control-plane LB for cluster.type=vpn - (207f0f3) - Ashish Jaiswal
- (**hetzner**) pause for DNS A-record propagation after LB create - (f15f0db) - Ashish Jaiswal
- (**hetzner**) automate bare metal OS install via Robot API - (2b319a4) - Shivam
- (**k8s**) add Kubernetes EOL checks and update workflow for validation - (b18d5af) - Shubham Gupta
- (**keycloak**) capitalize api/groups labels on Keycloak consent screen - (d4b1559) - Ashish Jaiswal
- (**keycloak**) add groups scope + Group Membership mapper for JWT sync - (37a3eda) - Ashish Jaiswal
- (**keycloak**) add base64-key generator and pluggable secret-fetch helper - (add7f9d) - Ashish Jaiswal
- (**keycloak**) wire ReconcileNetBird into BootstrapCluster - (17ce3a7) - Ashish Jaiswal
- (**keycloak**) add ReconcileNetBird orchestrator - (4f1f3cb) - Ashish Jaiswal
- (**keycloak**) idempotent admin-API reconciler via gocloak - (7bb8c40) - Ashish Jaiswal
- (**keycloak**) render keycloak-admin SealedSecret on managed VPN clusters - (e07105f) - Ashish Jaiswal
- (**kubeprom**) run build.sh inside a small docker image - (a010e8f) - Ashish Jaiswal
- (**login**) merge into kubeconfig, direct cluster.customer arg, suggestions on miss - (f47287a) - Ashish Jaiswal
- (**login**) NetBird-driven interactive picker + invoke kubelogin - (b4932d3) - Ashish Jaiswal
- (**netbird**) render NetBird ArgoCD app + values overlay - (6cc83d4) - Ashish Jaiswal
- (**netbird**) patch postgres DSN into netbird Secret post-CNPG-sync - (9e69bde) - Ashish Jaiswal
- (**netbird**) render full netbird + netbird-turn-credentials Secrets - (bd831e9) - Ashish Jaiswal
- (**netbird-operator**) render on VPN clusters too - (0505010) - Ashish Jaiswal
- (**oidc**) trust Obmondo's Keycloak as a second JWT issuer when monitoring is on - (68b6990) - Ashish Jaiswal
- (**oidc**) render AuthenticationConfiguration YAML instead of --oidc-* flags - (e59d144) - Ashish Jaiswal
- (**progress**) live CAPI status table during main-cluster wait - (2f6b573) - Ashish Jaiswal
- (**progress**) replace ArgoCD-access help text with lipgloss bordered box - (b4e4ab5) - Ashish Jaiswal
- (**progress**) split infra-provider sync into sync + pod-wait substeps - (7117fe1) - Ashish Jaiswal
- (**progress**) substeps across the entire bootstrap flow to the finish line - (0a4fc93) - Ashish Jaiswal
- (**progress**) substeps for cluster-api-operator + infra-provider sync - (d6c5c30) - Ashish Jaiswal
- (**progress**) show in-flight long-running steps with a transient sub-step - (dd05aa2) - Ashish Jaiswal
- (**progress**) substeps for the long-running management-cluster phase - (82c619c) - Ashish Jaiswal
- (**progress**) switch from tree-branch to section-style major-step layout - (b7ba298) - Ashish Jaiswal
- (**progress**) YubiKey prompt names the repo too ("clone Obmondo/kubeaid-config") - (1afcdc9) - Ashish Jaiswal
- (**progress**) YubiKey prompt names the op ("Tap YubiKey to <reason>") - (bbbdba3) - Ashish Jaiswal
- (**progress**) bracket all SSH-using git ops with the touch hint - (3050406) - Ashish Jaiswal
- (**progress**) tree-style sub-steps + dynamic YubiKey-touch hint - (1eb56a7) - Ashish Jaiswal
- (**progress**) docker-style log-up for completed bootstrap steps - (ee4f95f) - Ashish Jaiswal
- (**prompt**) post-prompt notice naming the 2 manual NetBird steps - (2b7dcb7) - Ashish Jaiswal
- (**prompt**) replace workload OIDC form with Keycloak-ref + reachability probe - (3adc922) - Ashish Jaiswal
- (**prompt**) auto-keyscan SSH host keys for self-hosted git forges - (1601540) - Ashish Jaiswal
- (**prompt**) hide Hetzner SSH key path when agent is detected - (68dab8d) - Ashish Jaiswal
- (**prompt**) source SSH key pair via agent when UseSSHAgent=true - (4d8b115) - Ashish Jaiswal
- (**prompt**) add Step 0 K8s version profile picker - (14cdb8f) - Ashish Jaiswal
- (**prompt**) redesign bootstrap prompt UX with grouped huh forms - (ac21d10) - Ashish Jaiswal
- (**prompt**) auto-derive NetBird/CP/ACME defaults from Keycloak DNS - (cefd838) - Ashish Jaiswal
- (**prompt**) ask Keycloak mode, collect netbird-backend secret on external - (699bab7) - Ashish Jaiswal
- (**prompt**) collect VPN cluster details (Keycloak/NetBird/ACME) - (ff1021b) - Ashish Jaiswal
- (**prompt**) ask whether to enable OIDC during interactive setup - (384dd49) - Ashish Jaiswal
- (**render**) netbird-operator ArgoCD app for workload + keycloak clusters - (1c5c617) - Ashish Jaiswal
- (**secrets**) idempotent sealed-secret rendering + managed-by label - (e2dc7dd) - Ashish Jaiswal
- adding bucket B unit tests - (7083e0c) - lucaspirito
#### Bug Fixes
- (**argocd**) claim the sealed-secrets controller resources right after root sync - (fdeb81f) - Ashish Jaiswal
- (**argocd**) wait on root app's reconcile status, not repo-server Deployment - (4982900) - Ashish Jaiswal
- (**argocd-sync**) sync cloudnative-pg before keycloakx and netbird - (b64ab01) - Ashish Jaiswal
- (**argocd-sync**) hard-refresh + retry on transient repo-fetch failures - (fc2dd17) - Ashish Jaiswal
- (**bootstrap**) widen Keycloak reconcile retry budget to ~60s - (d36fad4) - Ashish Jaiswal
- (**bootstrap**) include /auth in Keycloak base URL - (95b2f5e) - Ashish Jaiswal
- (**bootstrap**) use Keycloak public URL for admin reconcile, drop port-forward - (22a4d8d) - Ashish Jaiswal
- (**bootstrap**) retry Keycloak admin reconcile on transient EOFs - (5d6514b) - Ashish Jaiswal
- (**bootstrap**) create Keycloak OIDC clients before netbird syncs - (4e32a89) - Ashish Jaiswal
- (**bootstrap**) make the TLS cert timeout error readable - (e69200f) - Ashish Jaiswal
- (**bootstrap**) pause the progress bar around the ArgoCD-dashboard box - (be607a0) - Ashish Jaiswal
- (**bootstrap**) consolidate the pre-pivot output into one block - (e695ce0) - Ashish Jaiswal
- (**bootstrap**) sync ccm + traefik before the ingress-LB-DNS gate - (55a8252) - Ashish Jaiswal
- (**bootstrap**) narrow root sync on mgmt cluster to mgmt-relevant child Apps - (427076c) - Ashish Jaiswal
- (**bootstrap**) wait for Machines + render Nodes table before clusterctl move - (e387513) - Ashish Jaiswal
- (**bootstrap**) drop wasteful 5-minute pre-recovery wait on sealed-secrets - (c104eb5) - Ashish Jaiswal
- (**bootstrap**) verify sealed-secrets functional via API state, not Helm record - (d69987f) - Ashish Jaiswal
- (**bootstrap**) pre-seed sealed-secrets keys before install + secrets-app-first sync - (8629b31) - Ashish Jaiswal
- (**bootstrap**) copy sealed-secrets keys from management to main cluster - (45c2f81) - Ashish Jaiswal
- (**bootstrap**) pre-apply kube-system/cloud-credentials so HCloud CCM can start - (cb0c00c) - Ashish Jaiswal
- (**bootstrap**) autoscaler sync — AWS/Azure workload only, drop the intermediate var - (24457e9) - Ashish Jaiswal
- (**bootstrap**) skip cluster-autoscaler sync on Hetzner - (3223d19) - Ashish Jaiswal
- (**capi-cluster**) restore extraCertSANs + loadBalancer at controlPlane level - (23199ad) - Ashish Jaiswal
- (**capi-cluster**) render only chart-schema-permitted fields under controlPlane - (76d115f) - Ashish Jaiswal
- (**ccm-hcloud**) target LB backends by private IP on vpn-type clusters - (a353c67) - Ashish Jaiswal
- (**cli**) skip config prompt + container proxy on bare 'cluster' / 'devenv' - (f3f54b2) - Ashish Jaiswal
- (**cloud-credentials**) include network key for VPN-cluster CCM networking - (7e831e8) - Ashish Jaiswal
- (**commandexecutor**) readable error when a sub-command exits non-zero - (be83125) - Ashish Jaiswal
- (**config**) drop duplicate useSSHAgent field on GitConfig - (6fb29bc) - Ashish Jaiswal
- (**git**) drop redundant post-push default-branch lookup - (b9448e8) - Ashish Jaiswal
- (**git**) skip empty-commit-push-merge dance when kubeaid-config has no changes - (df4cbec) - Ashish Jaiswal
- (**git**) rebrand kubeaid-cli's commit identity from "KubeAid Bootstrap Script" to "Obmondo" - (c4e77fe) - Ashish Jaiswal
- (**git**) use 'gpg --card-status' for smartcard detection - (cce62e9) - Ashish Jaiswal
- (**git**) scope PR-merge verify fetch to default branch only, force-update - (6e56b80) - Ashish Jaiswal
- (**git**) suppress YubiKey-touch hint for HTTPS-routed transport ops - (3a917ef) - Ashish Jaiswal
- (**git**) align PR-merge prompt to the substep tree column - (506fd82) - Ashish Jaiswal
- (**git-auth**) route agent-only configs correctly + show YubiKey touch hint - (5f1b694) - Ashish Jaiswal
- (**giturl**) strip SSH port from HTTPCloneURL for ssh-derived URLs - (b16a66d) - Ashish Jaiswal
- (**giturl**) strip port from Host for filesystem paths and TLS SAN - (1cd5075) - Ashish Jaiswal
- (**hcloud-lb**) disable control-plane LB public IP on VPN clusters too - (527633c) - Ashish Jaiswal
- (**helm**) switch sealed-secrets recovery from Install.Replace to Upgrade - (07b4b4f) - Ashish Jaiswal
- (**helm**) use Install.Replace=true to recover stuck releases instead of uninstall - (8c1d8e9) - Ashish Jaiswal
- (**hetzner**) accept HCloud's 201 from ChangeProtection alongside 200 - (c84f893) - Ashish Jaiswal
- (**hetzner**) drop dead multipleSubnets config field - (ac52938) - Ashish Jaiswal
- (**hetzner**) NAT gateway PrivateNet panic + LB service/target wiring - (9affbaa) - Ashish Jaiswal
- (**hetzner**) narrow pre-cluster DNS wait to control-plane hostname only - (119ab94) - Ashish Jaiswal
- (**hetzner**) create NAT gateway before LB+DNS-wait, not after - (ed3dd31) - Ashish Jaiswal
- (**hetzner**) hoist Ctrl+C onto timer line, drop redundant verified message - (53386ef) - Ashish Jaiswal
- (**hetzner**) move Ctrl+C hint below DNS status table, match PR-merge box - (ec7ec16) - Ashish Jaiswal
- (**hetzner**) drop DNS-wait skip option, tidy the header line - (54d5a6e) - Ashish Jaiswal
- (**hetzner**) render DNS-status table immediately, before first lookups - (047c409) - Ashish Jaiswal
- (**hetzner**) try all ARM-capable HCloud locations for NAT gateway placement - (2daf749) - Ashish Jaiswal
- (**hetzner**) run HBMS OS install in pure bare-metal mode - (a3065fc) - Shivam
- (**keycloak**) prepend /auth to every derived Keycloak issuer URL - (145cabb) - Ashish Jaiswal
- (**keycloak**) set audience mapper to netbird-client client_id - (1255dd0) - Ashish Jaiswal
- (**keycloak**) enable OAuth 2.0 Device Authorization Grant on netbird-client - (c348c8c) - Ashish Jaiswal
- (**keycloak**) wire keycloakx ingress for cert-manager TLS - (d6ea1ab) - Ashish Jaiswal
- (**kube-prom-builder**) render templates before running build.sh - (0213e1f) - Ashish Jaiswal
- (**kube-prom-builder**) drop the redundant ImagePull, image is built locally - (bd370c2) - Ashish Jaiswal
- (**kube-prom-builder**) multi-stage build, drop ~552 MB of go toolchain from final image - (edfc7d7) - Ashish Jaiswal
- (**lint**) handle os.RemoveAll error + cut CreateNATGateway complexity - (db286c0) - Ashish Jaiswal
- (**lint**) address golangci-lint findings from prior PRs - (67326f5) - Ashish Jaiswal
- (**login**) clearer errors and explicit-empty NetBird filter - (ddee462) - Ashish Jaiswal
- (**netbird**) prefix Keycloak URLs with /auth in NetBird values - (0542e0f) - Ashish Jaiswal
- (**netbird**) pin postgresql backups off in kubeaid-cli's values overlay - (6e95944) - Ashish Jaiswal
- (**oidc**) skip pre-bootstrap discovery probe when Keycloak is managed - (157f997) - Ashish Jaiswal
- (**pr**) keep merge-prompt URL on one line so click capture works - (5359295) - Ashish Jaiswal
- (**progress**) PR-merge box now wraps long URLs inside the border - (ad167e8) - Ashish Jaiswal
- (**progress**) redraw survives mid-render terminal resize - (4728ae2) - Ashish Jaiswal
- (**progress**) redraw CAPI live-status timer line every second - (f95b6fb) - Ashish Jaiswal
- (**progress**) drop redundant "(on management)" suffix from substep - (0bd8fd1) - Ashish Jaiswal
- (**progress**) port line-count redraw to DNS-wait loop - (a63280c) - Ashish Jaiswal
- (**progress**) keep PR-merge box within terminal width on long URLs - (5293455) - Ashish Jaiswal
- (**progress**) move capi-cluster sync substep under "Creating management cluster" - (f23b8f6) - Ashish Jaiswal
- (**progress**) wait for the right infra-provider pod, on a sane interval - (fb54b81) - Ashish Jaiswal
- (**progress**) pause spinner during PR-merge prompt, auto-hide on success - (059969f) - Ashish Jaiswal
- (**progress**) erase YubiKey touch indicator on release instead of leaving Touched ✓ line - (753140c) - Ashish Jaiswal
- (**progress**) drop redundant major-step name from spinner caption - (ec73cba) - Ashish Jaiswal
- (**progress**) print "::  <major>" header so sub-steps are anchored - (e13ed75) - Ashish Jaiswal
- (**progress**) skip OIDC validation step for managed-Keycloak too - (9db32d2) - Ashish Jaiswal
- (**progress**) skip "Validating OIDC issuer" step when OIDC is off - (3a0d0ad) - Ashish Jaiswal
- (**prompt**) drop empty detection panels, inline KubeAid tag in picker title - (04e3c56) - Ashish Jaiswal
- (**prompt**) default kubeaid-config fork URL to SSH form, clarify key labels - (f608f36) - Ashish Jaiswal
- (**prompt**) default kubeaid + kubeaid-config fork URLs to HTTPS - (b93fbf4) - Ashish Jaiswal
- (**sealed-secrets**) fold controller cert into render cache key - (b694c39) - Ashish Jaiswal
- (**sync**) re-issue ArgoCD Sync in poll loop, not just hard-refresh - (1ce7ff8) - Ashish Jaiswal
- (**sync**) trust App.spec.syncPolicy.syncOptions, drop per-request override - (66c849d) - Ashish Jaiswal
- (**templates**) cluster-api-operator app uses KubeAid fork version - (fc1e54a) - Ashish Jaiswal
- (**templates**) eliminate trailing whitespace in rendered files - (6b55a2a) - Ashish Jaiswal
- (**test**) TestBuildPostgresDSN subtests should call t.Parallel - (336f5a0) - Ashish Jaiswal
- (**traefik**) send PROXY header from HCloud LB to preserve client IP - (7e5715a) - Ashish Jaiswal
- using util call for getenv - (ea5d6e1) - lpirito
- removing unnecessary aws dep for string pointer - (eb0dbe0) - lpirito
- waiting for apps to be ready instead of fixed sleep to request apps - (6bc73f4) - lpirito
- added termsetup package to prevent RGB errors in Docker PTY - (2bf1156) - Shubham Gupta
- trivy scan configuration and ignore some CVEs with fixing the Dockerfile to run as non-root user - (271374b) - Shubham Gupta
- Ubuntu validation, naming abbreviations - (40eb9af) - Shivam
#### Performance Improvements
- (**git**) drop redundant fetch in CreateAndCheckoutToBranch - (572b50e) - Ashish Jaiswal
- (**git**) cache origin/HEAD locally so GetDefaultBranchName skips remote list-refs - (f77218a) - Ashish Jaiswal
#### Documentation
- (**config**) regenerate config-reference.md + sample yaml for OIDC block - (94f132b) - Ashish Jaiswal
- (**git**) TODO to wire runtime passphrase prompt for encrypted private keys - (f3037e8) - Ashish Jaiswal
- (**keycloak**) cover external mode in keycloak-bootstrap.md - (4ad3775) - Ashish Jaiswal
- (**post-bootstrap**) add break-glass / disaster-recovery section - (3ab78a1) - Ashish Jaiswal
- (**progress**) clarify infra-provider wait works across all CAPI providers - (f72b66e) - Ashish Jaiswal
- add post-bootstrap operator guide - (a593fc7) - Ashish Jaiswal
- TODO list + VPN cluster network diagram - (9af959a) - Ashish Jaiswal
- add keycloak bootstrap design doc - (6725106) - Ashish Jaiswal
- add Hetzner k8s with NetBird-gated kube-api architecture - (6119bdd) - Ashish Jaiswal
- add architecture and configuration guide for Hetzner HCloud VPN cluster - (82930bb) - Sanskar Bhushan
#### Tests
- (**aws**) add unit tests for IAM and S3 services - (94b6d36) - Shubham Gupta
- (**aws**) add unit tests for cloud operations - (e2789a6) - Shubham Gupta
- (**aws**) add service fakes for IAM and S3 - (85596aa) - Shubham Gupta
- (**azure**) add unit tests for cloud operations - (f2b2643) - Shubham Gupta
- (**git**) unit-test gitAuthModeFor routing for both auth paths - (d7631a8) - Ashish Jaiswal
- (**hetzner**) add unit tests for loadbalancer operations - (e14f02c) - Shubham Gupta
- (**hetzner**) add unit tests for cloud operations - (7b87131) - Shubham Gupta
- (**keycloak**) add nolint directive and parallel subtest - (269d3d4) - Shubham Gupta
- (**prompt**) cover deriveRealmFromDNS / stripFirstLabel / deriveACMEEmailFromDNS - (2488689) - Ashish Jaiswal
- (**sealed-secrets**) pin cert-folded cache invariants for SealIfPlaintextChanged - (f7e7aeb) - Ashish Jaiswal
- add coverage for the post-managed-Keycloak code paths - (0453e6e) - Ashish Jaiswal
- add test to validate os installation - (5da738f) - Shivam
- add Bucket A unit tests - (bc03c78) - Shivam
- add unit tests for Kubernets utilities - (21eb270) - Shubham Gupta
#### Refactoring
- (**bootstrap**) unify ordered app sync into one []AppSyncStep list - (ccbf92b) - Ashish Jaiswal
- (**bootstrap**) gate per-app on the TLS Certificate, not after the whole sync - (67232f1) - Ashish Jaiswal
- (**cloud**) return errors from CloudProvider interface and implementations - (94ad81b) - Shubham Gupta
- (**core**) use docker SDK for kube-prometheus build, drop shell-out - (03bc141) - Shubham Gupta
- (**core**) use docker SDK for kube-prom-builder image build too - (5d34b29) - Ashish Jaiswal
- (**core**) refactor KubePrometheus build process to use Docker client - (d8a49fb) - Shubham Gupta
- (**git**) narrow per-repo fetch + attribute commits to operator - (4ff7c9d) - Ashish Jaiswal
- (**hcloud**) rename loadBalancer.hostname to endpoint and require it - (fab13aa) - Ashish Jaiswal
- (**hetzner**) make loadbalancer.go testable with dependency injection - (a6f1f79) - Shubham Gupta
- (**hetzner**) pin HBMS install to latest Ubuntu LTS - (3e73ce0) - Shivam
- (**keycloak**) extract kubernetes-<cluster> OIDC client to its own file - (d7d4505) - Ashish Jaiswal
- (**netbird**) move CNPG DSN patch into netbird's AfterSync hook - (429de56) - Ashish Jaiswal
- (**progress**) YubiKey touch as a transient sub-step instead of spinner suffix - (d868664) - Ashish Jaiswal
- (**progress**) single "✓ <step>" header per major step + sub-steps under management cluster - (730499f) - Ashish Jaiswal
- (**progress**) fold YubiKey-touch hint into the spinner caption - (588ae04) - Ashish Jaiswal
- (**secrets**) persist auto-generated values in secrets.yaml - (7123dc5) - Ashish Jaiswal
- drop kubescape/go-git-url for self-hosted forge support - (5f5e67f) - Ashish Jaiswal
- remove docker and related files for single binary approach - (af26b61) - Shubham Gupta
#### Miscellaneous Chores
- (**config**) drop stale HetznerConfig.VPNCluster duplicate field - (c3c7462) - Ashish Jaiswal
- (**dns-wait**) bump total timeout 5min → 10min - (ce01247) - Ashish Jaiswal
- (**lint**) clear all golangci-lint issues - (9b07994) - Ashish Jaiswal
- (**login**) satisfy golangci-lint (copyloopvar, errcheck, gofumpt, gosec) - (7be146e) - Ashish Jaiswal
- (**make**) collapse build alias, rename build-kubeaid-storagectl - (7b05810) - Ashish Jaiswal
- argocd retry on error - (6808e49) - Shubham Gupta
- fix lint and test - (31967f2) - Shubham Gupta
- update test coverage thresholds for cloud packages - (82628d7) - Shubham Gupta
#### Style
- lowercase error messages per Go conventions - (32b7563) - Shubham Gupta

- - -

## v0.22.4 - 2026-04-28
#### Bug Fixes
- (**kubeaid-agent**) create ArgoCD project-role Secret in obmondo namespace - (ffb9cc3) - Ashish Jaiswal
#### Miscellaneous Chores
- (**ci**) add ci to validate bad commit message - (7ddfd73) - Sanskar Bhushan

- - -

## v0.22.3 - 2026-04-24
#### Bug Fixes
- (**monitoring**) render alertmanager-main Secret to prevent pod deadlock - (57c5009) - Ashish Jaiswal

- - -

## v0.22.2 - 2026-04-23
#### Bug Fixes
- (**argocd**) render extraHosts under argo-cd subchart prefix - (8ad8124) - Ashish Jaiswal
- (**obmondo-clientcert**) render with base64Encode, not b64enc - (7789813) - Ashish Jaiswal
- create the namespace for monitoring, to apply the secret before hand - (74c6fc6) - Ashish Jaiswal
#### Refactoring
- migrate from survey to huh for interactive prompts and improve input handling - (297bbfb) - Shubham Gupta

- - -

## v0.22.1 - 2026-04-23
#### Bug Fixes
- (**ci**) pin trivy-action to v0.36.0 (existing tag) - (f27be6d) - Ashish Jaiswal
- (**ci**) pin actions/setup-go to go.mod so goreleaser finds go - (954abd1) - Ashish Jaiswal
- (**cog**) push main alongside tag, and restrict bumps to main - (e2dbc55) - Ashish Jaiswal
- (**gitea**) restore Set up Go step for goreleaser - (362b20e) - Ashish Jaiswal

- - -

## v0.22.0 - 2026-04-23
#### Features
- (**e2e**) wire obmondo.monitoring to deploy kubeaid-agent via ArgoCD - (e222cd9) - Ashish Jaiswal
- (**obmondo**) derive kube-prometheus certname from the mTLS cert CN - (3f5ec55) - Ashish Jaiswal
- (**obmondo**) require mTLS cert+key when monitoring is enabled - (37afacc) - Ashish Jaiswal
- Add interactive prompting for cluster configuration - (1da5422) - Shubham Gupta
#### Bug Fixes
- (**argocd**) reuse rendered values-argocd.yaml for initial ArgoCD install - (12436c4) - Ashish Jaiswal
- (**ci**) allow different binary count for goreleaser archive - (00249e1) - Archisman
- (**config**) validate git.knownHosts entries before bootstrap - (7b55391) - Ashish Jaiswal
- (**config**) add obmondo.teleportAgent toggle and teleportAuthToken secret - (da64e7b) - Ashish Jaiswal
- (**generators**) satisfy CreateLogger's two-writer contract - (1c1cc55) - Ashish Jaiswal
- (**gitea**) keep cog's release notes out of goreleaser's workspace - (96290e7) - Ashish Jaiswal
- (**obmondo**) render teleport-kube-agent with join token end-to-end - (7868294) - Ashish Jaiswal
- (**obmondo**) render mTLS client cert as a sealed-secret in both namespaces - (79f6879) - Ashish Jaiswal
- (**root**) update log file permissions to 0644 - (3c436a5) - Shubham Gupta
- (**storageplanner**) assigning priority score to disks for ZFS installation - (29e771d) - Archisman
- (**templates**) split teleport-kube-agent so it can be gated independently - (788eda9) - Ashish Jaiswal
#### Documentation
- (**obmondo**) regenerate sample general.yaml + config-reference - (3406154) - Ashish Jaiswal
- (**release**) document cog-driven release flow - (a8af02e) - Ashish Jaiswal
- add Architecture.md - (b309b45) - Shivam
#### Tests
- (**argocd**) cover argoCDHelmValues presence and absence of values-argocd.yaml - (ec58393) - Ashish Jaiswal
#### Continuous Integration
- (**gitea**) strip goreleaser to changelog-only - (c48aefb) - Ashish Jaiswal
- (**gitea**) generate release notes via cog and attach full CHANGELOG - (aafd9f7) - Ashish Jaiswal
- (**release**) build KubeAid Core natively per arch instead of QEMU - (d80de06) - Ashish Jaiswal
- split goreleaser config into github and gitea variants - (6e99810) - Ashish Jaiswal
#### Miscellaneous Chores
- (**ci**) remove building binary and container image on every PR - (d858ca9) - Archisman
- (**cog**) push release tags to both origin (gitea) and github - (b1bbe4f) - Ashish Jaiswal
- (**version**) v0.22.0 - (256dcff) - Ashish Jaiswal
- (**version**) v0.21.0 - (4adaada) - Archisman

- - -

## v0.22.0 - 2026-04-23
#### Features
- (**e2e**) wire obmondo.monitoring to deploy kubeaid-agent via ArgoCD - (e222cd9) - Ashish Jaiswal
- (**obmondo**) derive kube-prometheus certname from the mTLS cert CN - (3f5ec55) - Ashish Jaiswal
- (**obmondo**) require mTLS cert+key when monitoring is enabled - (37afacc) - Ashish Jaiswal
- Add interactive prompting for cluster configuration - (1da5422) - Shubham Gupta
#### Bug Fixes
- (**argocd**) reuse rendered values-argocd.yaml for initial ArgoCD install - (12436c4) - Ashish Jaiswal
- (**ci**) allow different binary count for goreleaser archive - (00249e1) - Archisman
- (**config**) validate git.knownHosts entries before bootstrap - (7b55391) - Ashish Jaiswal
- (**config**) add obmondo.teleportAgent toggle and teleportAuthToken secret - (da64e7b) - Ashish Jaiswal
- (**generators**) satisfy CreateLogger's two-writer contract - (1c1cc55) - Ashish Jaiswal
- (**obmondo**) render teleport-kube-agent with join token end-to-end - (7868294) - Ashish Jaiswal
- (**obmondo**) render mTLS client cert as a sealed-secret in both namespaces - (79f6879) - Ashish Jaiswal
- (**root**) update log file permissions to 0644 - (3c436a5) - Shubham Gupta
- (**storageplanner**) assigning priority score to disks for ZFS installation - (29e771d) - Archisman
- (**templates**) split teleport-kube-agent so it can be gated independently - (788eda9) - Ashish Jaiswal
#### Documentation
- (**obmondo**) regenerate sample general.yaml + config-reference - (3406154) - Ashish Jaiswal
- (**release**) document cog-driven release flow - (a8af02e) - Ashish Jaiswal
- add Architecture.md - (b309b45) - Shivam
#### Tests
- (**argocd**) cover argoCDHelmValues presence and absence of values-argocd.yaml - (ec58393) - Ashish Jaiswal
#### Continuous Integration
- (**gitea**) strip goreleaser to changelog-only - (c48aefb) - Ashish Jaiswal
- (**gitea**) generate release notes via cog and attach full CHANGELOG - (aafd9f7) - Ashish Jaiswal
- (**release**) build KubeAid Core natively per arch instead of QEMU - (d80de06) - Ashish Jaiswal
- split goreleaser config into github and gitea variants - (6e99810) - Ashish Jaiswal
#### Miscellaneous Chores
- (**ci**) remove building binary and container image on every PR - (d858ca9) - Archisman
- (**cog**) push release tags to both origin (gitea) and github - (b1bbe4f) - Ashish Jaiswal
- (**version**) v0.21.0 - (4adaada) - Archisman

- - -

## v0.21.0 - 2026-04-16
#### Features
- (**ci**) add build binaries and Docker image steps to CI workflow - (cc48157) - Shubham Gupta
- (**hetzner**) adding support for Hetzner Network - (c2b4b25) - Archisman
- (**hetzner/bare-metal**) storage plan generation and execution using kubeaid-storagectl - (d73ce0c) - Archisman
- (**hetzner/bare-metal**) automatically choosing disks for OS, ZFS and CEPH - (5a1c63c) - Archisman
#### Bug Fixes
- (**bare-metal**) creating the Kubeone config file before provisioning the main cluster - (915ab45) - Archisman
- (**ci**) allow different binary count for goreleaser archive - (00249e1) - Archisman
- (**ci**) separate ids for KubeAid CLI and KubeAid StorageCTL binary builds in GoReleaser config file - (9cae292) - Archisman
- (**ci**) shell command to download the JSONNET binary - (0867426) - Archisman
- (**cli**) initialize KubeAidCoreContainer fields before Run() - (8732264) - Sanskar Bhushan
- (**generator**) ignoring struct fields which aren't considered during YAML unmarshalling - (935d0b9) - Archisman
- (**hetzner**) removing G and passing OS and ZFS pool size as integers to capi-cluster Helm chart - (b8f4c2d) - Archisman
- (**storageplanner**) assigning priority score to disks for ZFS installation - (29e771d) - Archisman
- (**validation/kube-prometheus**) not supporting KubePrometheus v0.15 - (6c9963c) - Archisman
- correct InitTempDir exists-check, WithRetry zero-guard, and AssignPriorityScores NIC bonus - (04caa91) - Shivam
- all the bugs and run the local cluster - (d3fb0d6) - Shubham Gupta
- auto-add disk=nvme label to nodegroups with nvme zfs disks - (19db184) - mavrick-1
- waiting for lb ip provision and sealed-secret condition - (48b185d) - lucaspirito
- KubePrometheus version validation - (9d4310c) - Archisman
- bugs caught when trying to provision Kilroy's QA cluster - (da6728f) - Archisman
- correct install.sh URL path in README - (56371a3) - mavrick-1
- PR workflow by upgrading GoLangCI Lint version - (8745299) - Archisman
- issues with PR 353, and, simplify SSH key-pair processing logic - (2c6efd2) - Archisman
- pkg/cloud/hetzner/ssh_key.go - (c0eaee1) - Archisman
#### Tests
- add unit tests for utils and storageplanner packages - (f24623a) - Shivam
- bump test coverage for modules - (1333a69) - Shivam
#### Continuous Integration
- replacing commitlint + standard-version with cocogitto - (7f9d550) - Archisman
#### Refactoring
- move disk=nvme label hydration out of GenerateStoragePlans - (2b032e2) - mavrick-1
#### Miscellaneous Chores
- (**ci**) remove building binary and container image on every PR - (d858ca9) - Archisman
- (**dev**) shifting from commitlint to conform - (9a27376) - Archisman
- (**hetzner**) ignoring StoragePlan field from YAML encoding - (0e7c2fd) - Archisman
- (**version**) v0.21.0 - (5e5dd0e) - Archisman
- fixes and improvements related to vibe coded changes - (a4ab503) - Archisman
- pull from main branch and resolve merge conflicts - (912d609) - Archisman
- not streaming local command execution output in most of the cases - (a6a8021) - Archisman
- moving install.sh inside the scripts folder - (cf96cb4) - Archisman
- pulling from the main branch and resolving merge conflicts - (40a7f95) - Archisman
- pull from main branch and resolve merge conflicts - (27464a0) - Archisman

- - -


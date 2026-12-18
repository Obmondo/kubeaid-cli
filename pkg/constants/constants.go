// Copyright 2025 Obmondo
// SPDX-License-Identifier: Apache-2.0

package constants

import (
	"path"
	"time"
)

const DefaultTempDirectory = "/tmp/kubeaid-core"

// Environment variable names.
const (
	EnvNameSSHAuthSock   = "SSH_AUTH_SOCK"
	EnvNameSSHKnownHosts = "SSH_KNOWN_HOSTS"

	EnvNameAWSAccessKey    = "AWS_ACCESS_KEY_ID"
	EnvNameAWSSecretKey    = "AWS_SECRET_ACCESS_KEY"
	EnvNameAWSSessionToken = "AWS_SESSION_TOKEN"
	EnvNameAWSRegion       = "AWS_REGION"
	// EnvNameAWSProfile points the embedded clusterawsadm commands, which
	// build their own AWS SDK config, at the same profile as the rest of the
	// run — and clears a stale one inherited from the operator's shell.
	//
	// Their credentials come from the static keys exported alongside this:
	// an env-var profile does NOT outrank env-var credentials (only a
	// programmatic WithSharedConfigProfile does). What this settles is the
	// rest of the shared config those commands read.
	EnvNameAWSProfile = "AWS_PROFILE"
	// EnvNameAWSConfigFile and EnvNameAWSSharedCredentialsFile relocate the
	// two ~/.aws files. Read when listing the profiles to choose between, so
	// a direnv-style setup pointing elsewhere is seen.
	EnvNameAWSConfigFile            = "AWS_CONFIG_FILE"
	EnvNameAWSSharedCredentialsFile = "AWS_SHARED_CREDENTIALS_FILE"
	EnvNameAWSB64EcodedCredentials  = "AWS_B64ENCODED_CREDENTIALS"

	EnvNameHCloudToken   = "HCLOUD_TOKEN"
	EnvNameRobotUser     = "ROBOT_USER"
	EnvNameRobotPassword = "ROBOT_PASSWORD"

	EnvNameKubeconfig = "KUBECONFIG"
)

// CLI flags.
const (
	FlagNameDebug = "debug"

	FlagNameOutput = "output"

	FlagNameKubeAidVersion = "kubeaid-version"

	FlagNameManagementClusterName = "management-cluster-name"

	// ManagementClusterNamePrefix is prepended to the target cluster name when the operator
	// does not supply --management-cluster-name explicitly. The resulting name
	// (e.g. "mgmt-staging") scopes the local k3d bootstrap cluster to the
	// target cluster, preventing a second bootstrap run — or a bootstrap of a different
	// target cluster — from silently reusing a stale k3d cluster with leftover Cluster API
	// state. Operators who supply the flag explicitly retain full control.
	ManagementClusterNamePrefix = "mgmt-"

	FlagNameConfigsDirectory = "configs-directory"

	// FlagNameConfigsDirectoryDefaultValue is empty on purpose: with no
	// explicit directory the config is located under the per-user root via
	// --cluster-name (or the run is told to pass one of the two flags).
	// There is no implicit working-directory pickup.
	FlagNameConfigsDirectoryDefaultValue = ""

	// FlagNameClusterName locates a cluster's config by name, under
	// ~/.config/clusteraid/<name>/configs, so a follow-up command does not
	// need the full path spelled out. --configs-directory still wins when
	// both are given.
	FlagNameClusterName = "cluster-name"

	FlagNameSkipMonitoringSetup = "skip-monitoring-setup"
	FlagNameSkipPRWorkflow      = "skip-pr-workflow"
	FlagNameSkipClusterctlMove  = "skip-clusterctl-move"
	FlagNameYes                 = "yes"

	// FlagNameToken takes the short-lived bootstrap token the Obmondo
	// portal's add-cluster flow issues, and fetches that cluster's rendered
	// general.yaml and secrets.yaml instead of running `config generate`.
	// Supplying it is what selects the Obmondo path at all.
	FlagNameToken = "token"

	// FlagNameCertname names the cluster the token was issued for, as
	// <cluster>.<customer-id>. Required alongside the token: the API checks
	// the two agree and refuses the redemption otherwise, so the token alone
	// is not enough to fetch anything. The portal emits both together.
	FlagNameCertname = "certname"

	// FlagNameObmondoAPIURL overrides which Obmondo API the token is
	// redeemed against — needed to point at beta or a local build.
	FlagNameObmondoAPIURL = "obmondo-api-url"

	// EnvNameToken supplies the same bootstrap token as FlagNameToken.
	// Preferred over the flag on a shared machine: argv is world-readable
	// through ps, a process's environment is not.
	EnvNameToken = "CLUSTERAID_TOKEN"

	// EnvNameCertname supplies the same value as FlagNameCertname, so the
	// portal can emit one export block carrying both halves of the
	// redemption. Not a secret — it pairs with one purely for symmetry with
	// the token it must accompany.
	EnvNameCertname = "CLUSTERAID_CERTNAME"

	FlagNameAWSAccessKeyID     = "aws-access-key-id"
	FlagNameAWSSecretAccessKey = "aws-secret-access-key"
	FlagNameAWSSessionToken    = "aws-session-token"
	FlagNameAWSRegion          = "aws-region"

	FlagNameAzureClientSecret = "azure-client-secret"

	FlagNameHetznerAPIToken      = "hetzner-cloud-api-token"
	FlagNameHetznerRobotUsername = "hetzner-robot-username"
	FlagNameHetznerRobotPassword = "hetzner-robot-password"

	FlagNameOSSize      = "os-size"
	FlagNameZFSPoolSize = "zfs-pool-size"
)

// Kube API server CLI flags.
const (
	KubeAPIServerFlagAuditPolicyFile = "audit-policy-file"
	KubeAPIServerFlagAuditLogPath    = "audit-log-path"
)

// Cloud providers.
const (
	CloudProviderAWS       = "aws"
	CloudProviderHetzner   = "hetzner"
	CloudProviderAzure     = "azure"
	CloudProviderBareMetal = "bare-metal"
	CloudProviderBYOH      = "byoh"
	CloudProviderLocal     = "local"

	// CloudProviderLocalLabel is what users see for the Local provider: where they pick it, in the
	// summary and when bootstrap starts. general.yaml keeps CloudProviderLocal.
	CloudProviderLocalLabel = "local-k3d"

	// CloudProviderLocalDescription says what the Local provider runs, where
	// users pick it and when bootstrap starts.
	CloudProviderLocalDescription = "K3s in Docker, on this machine"

	// Local runs K3s in Docker (k3d), or k0s installed on this machine.
	LocalDistributionK3d = "k3d"
	LocalDistributionK0s = "k0s"

	// CloudProviderLocalK0sLabel and CloudProviderLocalK0sDescription are the same for Local with
	// k0s. general.yaml keeps CloudProviderLocal, with cloud.local.distribution: k0s.
	CloudProviderLocalK0sLabel       = "local-k0s"
	CloudProviderLocalK0sDescription = "k0s on this Linux machine"
)

// Platform9 BYOH (Cluster API Provider Bring Your Own Host).
const (
	// BYOHVersion pins the BYOH controller (rendered into the capi-cluster chart's
	// global.byoh.version, which KubeAid must have vendored under
	// argocd-helm-charts/capi-cluster/files/byoh/) and the agent installed on the hosts.
	// Platform9 publishes both on every commit to main, as `git describe` tags.
	BYOHVersion = "v2026.12.0-55-g70b60ec5"

	// BYOHAgentBundleRepo holds the agent's .deb package as an imgpkg bundle.
	BYOHAgentBundleRepo = "quay.io/platform9/cluster-api-provider-bringyourownhost/agent"
	// BYOHAgentBundleDigest pins the BYOHVersion tag of BYOHAgentBundleRepo : it's installed as
	// root, and tags can be moved. Update it together with BYOHVersion.
	BYOHAgentBundleDigest = "sha256:f326c2a27014b7e2ce43f128a782cbc81e92e376d73be8f0d452a5ec85e552a9"

	// BYOHPoolLabel is set on every ByoHost clusteraid onboards. Its value is the host pool:
	// BYOHControlPlanePool or the node group's name. The capi-cluster chart's ByoMachineTemplates
	// select hosts by it.
	BYOHPoolLabel        = "kubeaid.io/byoh-pool"
	BYOHControlPlanePool = "control-plane"

	// BYOHProviderNamespace is where KubeAid's capi-cluster chart installs the BYOH controller. It
	// can't be the CAPI namespace : BYOH's ByoHost webhook only trusts the controller's
	// ServiceAccount as system:serviceaccount:byoh-system:byoh-controller-manager.
	BYOHProviderNamespace = "byoh-system"

	// imgpkg pulls the agent bundle on the hosts.
	BYOHImgpkgVersion = "v0.45.0"
	BYOHImgpkgSHA256  = "c06708b47baf4e647ec7d88def7eca21c4d7732b369e832131b1649ab2a4a180"
)

// Disk types.
const (
	DiskTypeHDD  = "HDD"
	DiskTypeSSD  = "SSD"
	DiskTypeNVMe = "NVMe"

	DiskTypeUnknown = "Unknown"
)

const HighSpeedNICThreshold = 5000 // GBPS.

const OSDefaultSize = 50 // GB.

// ZFS.
const (
	ZFSPoolDefaultSize = (ZFSVolumeSizeContainerImages + ZFSVolumeSizePodLogs + ZFSVolumeSizePodEphemeralVolumes) + 20 // = 220 GB.

	ZFSVolumeSizeContainerImages     = 100
	ZFSVolumeSizePodLogs             = 50
	ZFSVolumeSizePodEphemeralVolumes = 50
)

const CEPHNodeMinSize = 50 // GB.

// RookCephMinNodes is the minimum number of Hetzner bare-metal worker nodes
// required before clusteraid deploys Rook Ceph. The shipped CephCluster needs
// 3 distinct hosts to be healthy: mon.count is 3 (one per host, with
// allowMultiplePerNode false) and the block pool uses replicated.size 3 with
// failureDomain host and requireSafeReplicaSize true. Below this, the mons
// never reach quorum and PGs stay undersized, so Rook Ceph would only ever sit
// unhealthy — we skip it entirely. Control-plane nodes don't count (Ceph can't
// schedule onto their taint); see config.HetznerBareMetalWorkerNodeCount.
const RookCephMinNodes = 3

// Output paths.
var (
	// TempDirectory holds the run workspace for cloned repositories, generated
	// known_hosts data, and downloaded backup contents. It starts under /tmp so
	// commands that fail before config parsing retain a usable default. Once
	// config parsing resolves an output home, constants.UseTemporaryDirectory moves
	// it beneath that home so Docker can bind-mount it, including when Docker is
	// installed through Snap.
	TempDirectory = DefaultTempDirectory

	OutputsDirectory = "outputs"

	OutputLogsDirectory = path.Join(OutputsDirectory, "logs")

	OutputPathKnownHostsFile = path.Join(TempDirectory, "known_hosts")

	OutputPathManagementClusterK3DConfig = path.Join(OutputsDirectory, "k3d.config.yaml")

	// The k0sctl config a Local k0s cluster is installed and upgraded with.
	OutputPathLocalK0sctlConfig = path.Join(OutputsDirectory, "k0sctl.yaml")

	OutputPathManagementClusterHostKubeconfig = path.Join(
		OutputsDirectory,
		"kubeconfigs/clusters/management/host.yaml",
	)
	OutputPathManagementClusterContainerKubeconfig = path.Join(
		OutputsDirectory,
		"kubeconfigs/clusters/management/container.yaml",
	)
	// The Local cluster's kubeconfig for other machines, written when it has a LAN address.
	OutputPathManagementClusterLANKubeconfig = path.Join(
		OutputsDirectory,
		"kubeconfigs/clusters/management/lan.yaml",
	)

	OutputPathMainClusterKubeconfig = path.Join(OutputsDirectory, "kubeconfigs/clusters/main.yaml")

	OutputPathJWKSDocument = path.Join(
		OutputsDirectory,
		"workload-identity/openid-provider/jwks.json",
	)
)

// UseTemporaryDirectory sets the workspace used for this process. Call it
// after the config source has been resolved, before any Git operations create
// repository paths or known_hosts data.
func UseTemporaryDirectory(directory string) {
	TempDirectory = directory
	OutputPathKnownHostsFile = path.Join(directory, "known_hosts")
}

// UseOutputsHome re-roots every output path under home: the cluster's
// directory from clusterdir.Home (~/.config/clusteraid/<cluster>) when the
// config lives under the per-user root, or the operator's own
// --configs-directory — their choice of location applies to outputs too.
// Called at most once per run, as soon as setup.Prepare has resolved the
// home; the working-directory-relative defaults above only ever serve a
// run that fails before then, or one with no per-user config directory.
//
// The re-rooted layout also drops the "outputs/" and "clusters/" levels:
// the tree is already per-cluster, so they no longer separate anything.
func UseOutputsHome(home string) {
	OutputsDirectory = home
	OutputLogsDirectory = path.Join(home, "logs")
	OutputPathManagementClusterK3DConfig = path.Join(home, "k3d.config.yaml")
	OutputPathLocalK0sctlConfig = path.Join(home, "k0sctl.yaml")
	OutputPathManagementClusterHostKubeconfig = path.Join(
		home,
		"kubeconfigs/management/host.yaml",
	)
	OutputPathManagementClusterContainerKubeconfig = path.Join(
		home,
		"kubeconfigs/management/container.yaml",
	)
	OutputPathManagementClusterLANKubeconfig = path.Join(home, "kubeconfigs/management/lan.yaml")
	OutputPathMainClusterKubeconfig = path.Join(home, "kubeconfigs/main.yaml")
	OutputPathJWKSDocument = path.Join(home, "workload-identity/openid-provider/jwks.json")
}

// ArgoCD.
const (
	ReleaseNameArgoCD = "argocd"

	ArgoCDProjectKubeAid   = "kubeaid"
	ArgoCDRoleKubeAidAgent = "kubeaid-agent"

	// Apps.
	ArgoCDAppArgoCD             = "argocd"
	ArgoCDAppRoot               = "root"
	ArgoCDAppSealedSecrets      = "sealed-secrets"
	ArgoCDAppCapiCluster        = "capi-cluster"
	ArgoCDAppClusterAPIOperator = "cluster-api-operator"
	ArgoCDAppHetznerRobot       = "hetzner-robot"
	ArgoCDAppClusterAutoscaler  = "cluster-autoscaler"
	ArgoCDAppVelero             = "velero"
	ArgoCDAppKubePrometheus     = "kube-prometheus"
	ArgoCDAppSnapshotController = "snapshot-controller"
	ArgoCDAppCilium             = "cilium"
	ArgoCDAppAzureDiskCSIDriver = "azuredisk-csi-driver"
	ArgoCDAppHCloudCSIDriver    = "hcloud-csi-driver"
	ArgoCDAppRookCeph           = "rook-ceph"
	ArgoCDAppLocalPVProvisioner = "localpv-provisioner"
	ArgoCDAppCCMHCloud          = "ccm-hcloud"
	ArgoCDAppCCMHetzner         = "ccm-hetzner"
	ArgoCDAppTraefik            = "traefik"
	ArgoCDAppCrossplane         = "crossplane"
	ArgoCDAppCrossplaneProvider = "crossplane-provider"
	ArgoCDAppInfrastructure     = "infrastructure"

	ArgoCDProjectRolePolicyFmt = "p, proj:%s:%s, %s, %s, %s/*, %s" // Inputs: project-name, role-name, resource, action, project-name, effect
	ArgoCDLabelKeyManagedBy    = "kubeaid.io/managed-by"

	ArgoCDRBACEffectAllow = "allow"
	ArgoCDRBACEffectDeny  = "deny"

	ArgoCDProjectRoleSecretName = "argocd-project-role-kubeaid-agent"
)

// Sealed Secrets.
const (
	ReleaseNameSealedSecrets    = "sealed-secrets"
	SealedSecretsControllerName = ReleaseNameSealedSecrets + "-controller"

	CRONJobNameBackupSealedSecrets = "backup-sealed-secrets"
)

// Azure
const (
	BlobContainerNameOIDCProvider = "oidc-provider"

	AzureBlobNameOpenIDConfiguration = ".well-known/openid-configuration"
	AzureBlobNameJWKSDocument        = "openid/v1/jwks"

	// NOTE : You can view all the Azure built-in roles here :
	//        https://learn.microsoft.com/en-us/azure/role-based-access-control/built-in-roles.

	// Grants full access to manage all resources, but does not allow you to assign roles in Azure
	// RBAC, manage assignments in Azure Blueprints, or share image galleries.
	AzureRoleIDContributor = "b24988ac-6180-42a0-ab88-20f7382dd24c"
	// Provides full access to Azure Storage blob containers and data, including assigning POSIX
	// access control.
	AzureRoleIDStorageBlobDataOwner = "b7e6dc6d-f1e8-4753-8033-0f276bb0955b"

	AzureResponseStatusCodeResourceAlreadyExists = 409

	// API group and version of the Composite Resource (XR) Claims rendered into the infrastructure
	// ArgoCD App. They're served by the XRDs in KubeAid's crossplane-provider chart.
	AzureXRClaimAPIGroup   = "azure.kubeaid.org"
	AzureXRClaimAPIVersion = "v1alpha1"
)

// Hetzner
const (
	HetznerModeBareMetal = "bare-metal"
	HetznerModeHCloud    = "hcloud"
	HetznerModeHybrid    = "hybrid"

	HetznerRobotWebServiceAPI = "https://robot-ws.your-server.de"

	HetznerNetworkCIDR       = "10.0.0.0/16"
	HCloudServersSubnetCIDR  = "10.0.0.0/24"
	HetznerVSwitchSubnetCIDR = "10.0.1.0/24"

	HCloudServerImageUbuntu2604 = "ubuntu-26.04"

	HCloudLocationHel1 = "hel1"
	HCloudLocationFsn1 = "fsn1"
	HCloudLocationNbg1 = "nbg1"
	HCloudLocationAsh  = "ash"

	HCloudLBTypeLB11 = "lb11"

	// Hetzner Bare Metal Server (HBMS) rescue-boot via Hetzner Robot (HRobot).
	HRobotResetTypeHardware = "hw"
	// HRobotRescueOSLinux is the `os` value POSTed to /boot/{id}/rescue to
	// arm the Linux rescue system. clusteraid only needs the server
	// SSH-reachable so it can scan disks (lsblk) for the storage plan; CAPH
	// does the real OS install later. Rescue is a full Debian environment
	// with lsblk already present and boots in 1-2 min instead of the 8-15 min
	// a throwaway installimage run costs.
	HRobotRescueOSLinux        = "linux"
	HBMSRescueBootPollInterval = 20 * time.Second
	// HBMSResetSettleMaxWaitTime bounds how long we wait for a host to drop
	// off the network after the reset is accepted. The hardware reset is
	// asynchronous — Robot returns 200 as soon as it is queued, while the
	// host stays up and pingable for a few more seconds. Without observing
	// the down edge, the first reachability poll answers against the
	// pre-reboot OS and we declare the rescue boot finished before it began.
	HBMSResetSettleMaxWaitTime = 2 * time.Minute
	// HBMSResetSettlePollInterval is the TCP-probe cadence used while waiting
	// for that down edge. Tighter than the boot poll: the window between the
	// reset landing and the host going dark is short, and missing it costs a
	// false "already reachable".
	HBMSResetSettlePollInterval = 5 * time.Second
	// HBMSRescueBootMaxWaitTime is the per-server upper bound the post-reset
	// SSH probe waits for the rescue system to come up. A rescue boot is just
	// a hardware reset (1-3 min) into a ramdisk Debian that starts sshd — far
	// faster than an installimage run. 20 min is kept as a generous ceiling
	// that absorbs the slow tail (POST reset queued behind Robot API
	// throttling, a sluggish BMC, or a host mid-POST) with margin to spare —
	// dying while a reset is still pending is worse than waiting a few extra
	// minutes. Don't unbump without a corresponding investigation note.
	HBMSRescueBootMaxWaitTime = 5 * time.Minute

	// Attaching bare-metal servers to a vSwitch is asynchronous on
	// Hetzner's side. POST /vswitch/{id}/server takes an array of
	// server IDs and applies them in one atomic update; while that
	// update runs each server sits in "in process" and the vSwitch
	// rejects any further POST with 409 VSWITCH_IN_PROCESS.
	//
	// We GET the vSwitch, POST every server not yet "ready", then poll
	// GET until all requested servers report "ready" — "in process"
	// means keep waiting, "failed" means re-POST that server. This is
	// a genuine wait-until-attached, not fire-and-forget.
	HRobotVSwitchInProcessErrorCode    = "VSWITCH_IN_PROCESS"
	HRobotVSwitchServerStatusReady     = "ready"
	HRobotVSwitchServerStatusInProcess = "in process"
	HRobotVSwitchServerStatusFailed    = "failed"
	HBMSVSwitchAttachPollInterval      = 10 * time.Second
	// A vSwitch attach usually settles in well under a minute, but the
	// tail can be slow; 10 min leaves ample margin without hanging the
	// bootstrap forever if Robot never brings a server to "ready".
	HBMSVSwitchAttachMaxWaitTime = 10 * time.Minute

	// HRobotNoRetryTimeout bounds the single attempt made by the no-retry
	// Robot client (POST /failover/{ip} and POST /reset/{id}). Both are
	// accepted immediately and executed slowly server-side — a Failover IP
	// switch takes 90-110s (see
	// https://docs.hetzner.com/robot/dedicated-server/ip/failover/), and
	// the reset endpoint routinely answers slower than the shared client's
	// 20s. A client-side abort on either is actively harmful, because the
	// request has already been accepted: a retried switch lands a 409 while
	// Robot is still applying it (the "unexpected status 409" the bootstrap
	// used to die on), and a retried reset presses the button again on a
	// host that is mid-POST. Sized for the longer of the two.
	HRobotNoRetryTimeout       = 3 * time.Minute
	HRobotFailoverPollInterval = 15 * time.Second
	// 5 min covers the 90-110s switch plus a queued second switch
	// (Robot serialises them per IP) without hanging the bootstrap.
	HRobotFailoverMaxWaitTime = 5 * time.Minute
)

// HCloudNATGatewayLocations is the ordered list of HCloud locations
// clusteraid tries when placing the NAT gateway server. cx23 is a
// cost-optimized / limited-availability type (Intel/AMD x86), so
// stock can be uneven per datacenter; fall through to the next
// location when Hetzner returns resource_unavailable.
var HCloudNATGatewayLocations = []string{
	HCloudLocationHel1,
	HCloudLocationFsn1,
	HCloudLocationNbg1,
}

const (
	// Namespaces.
	NamespaceArgoCD        = "argocd"
	NamespaceObmondo       = "obmondo"
	NamespaceVelero        = "velero"
	NamespaceSealedSecrets = "sealed-secrets"
	NamespaceCrossPlane    = "crossplane"
	NamespaceCilium        = "cilium"
	NamespaceCiliumTest    = "cilium-test"
	NamespaceKeycloak      = "keycloakx"
	NamespaceCloudNativePG = "cnpg-operator"
	NamespaceNetBird       = "netbird"
	NamespaceTraefik       = "traefik"
	NamespaceKubeSystem    = "kube-system"
	NamespaceCertManager   = "cert-manager"

	// SecretNameCloudCredentials is the Secret the HCloud Cloud
	// Controller Manager, HCloud CSI driver, and Cluster Autoscaler
	// all read for their Hetzner API token. clusteraid pre-creates it
	// directly on the main cluster during bootstrap so the CCM can
	// start before sealed-secrets-controller is up — see
	// pkg/core/hcloud_credentials.go for the chicken-and-egg this
	// breaks. The same SealedSecret is also rendered into
	// kubeaid-config so the cluster state remains declaratively
	// captured for DR.
	SecretNameCloudCredentials = "cloud-credentials"

	// AnnotationSealedSecretsManaged, set to "true" on a Secret, lets
	// sealed-secrets-controller take ownership of a Secret it did not
	// create.
	AnnotationSealedSecretsManaged = "sealedsecrets.bitnami.com/managed"

	// keycloakx Service inside NamespaceKeycloak. clusteraid
	// port-forwards to this Service during bootstrap to call the
	// admin API, mirroring the existing argocd-server pattern.
	ServiceNameKeycloakx = "keycloakx-http"
	ServicePortKeycloakx = 80

	// ArgoCDAppKeycloakx is the name of the keycloakx ArgoCD App
	// clusteraid waits for Healthy before calling the admin API.
	ArgoCDAppKeycloakx = "keycloakx"

	// ArgoCDAppNetbird is the name of the netbird ArgoCD App.
	ArgoCDAppNetbird = "netbird"

	// ArgoCDAppCertManager is the name of the cert-manager ArgoCD App.
	ArgoCDAppCertManager = "cert-manager"

	// ArgoCDAppCloudNativePG is the name of the cloudnative-pg
	// (CNPG) ArgoCD App. It installs the operator + the
	// postgresql.cnpg.io/v1 Cluster/Pooler CRDs that keycloakx
	// (in managed mode, for keycloak-pgsql) and netbird (for
	// netbird-pgsql) both instantiate during their own sync, so
	// the bootstrap syncs it ahead of those apps.
	ArgoCDAppCloudNativePG = "cloudnative-pg"

	// Keycloak admin Secret keys. Names match what the keycloakx
	// chart's pre-install hook reads.
	SecretNameKeycloakAdmin   = "keycloak-admin"
	SecretKeyKeycloakUsername = "username"
	SecretKeyKeycloakPassword = "KEYCLOAK_PASSWORD"
	KeycloakAdminUsername     = "admin"

	// netbird Secret. Holds every plaintext credential the NetBird
	// Helm chart envFroms: the OIDC client ID/secret pair pointing
	// at the netbird-backend Keycloak client, the symmetric AES key
	// the Mgmt server uses to encrypt its datastore, the Relay
	// shared secret, and the static turn user/password Coturn and
	// Mgmt agree on. clusteraid read-or-generates each random key
	// against the cluster-side Secret so re-runs don't drift.
	SecretNameNetBird             = "netbird"
	SecretKeyNetBirdIDPClientID   = "idpClientID"
	SecretKeyNetBirdIDPMgmtID     = "idpClientMgmtID"
	SecretKeyNetBirdIDPMgmtSecret = "idpClientMgmtSecret"
	SecretKeyNetBirdIDPSAUser     = "idpServiceAccountUser"
	SecretKeyNetBirdDatastoreKey  = "datastoreEncryptionKey"
	SecretKeyNetBirdRelayPassword = "relayPassword"
	SecretKeyNetBirdStunServer    = "stunServer"
	SecretKeyNetBirdTurnServer    = "turnServer"
	SecretKeyNetBirdTurnUser      = "turnServerUser"
	SecretKeyNetBirdTurnPassword  = "turnServerPassword"
	SecretKeyNetBirdPostgresDSN   = "postgresDSN"
	NetBirdClientID               = "netbird-client"
	NetBirdBackendClientID        = "netbird-backend"

	// netbird-turn-credentials Secret. Coturn server reads this for
	// its own TURN auth via existingSecret in the chart values; the
	// password must match SecretKeyNetBirdTurnPassword above so
	// Mgmt's hand-back to clients lines up with what Coturn actually
	// authenticates against.
	SecretNameNetBirdTurnCredentials = "netbird-turn-credentials"
	SecretKeyNetBirdTurnCredsUser    = "username"
	SecretKeyNetBirdTurnCredsPwd     = "password"

	// 32 bytes -> 256-bit AES key after base64 decode. Matches the
	// length of NetBird Mgmt's datastoreEncryptionKey field.
	NetBirdDatastoreKeyByteLen = 32

	// Service Accounts.
	ServiceAccountCAPZ          = "capz-manager"
	ServiceAccountASO           = "azureserviceoperator-default"
	ServiceAccountVelero        = "velero"
	ServiceAccountSealedSecrets = "sealed-secrets"
)

const PEMBlockTypeOpenSSHPrivateKey = "OPENSSH PRIVATE KEY"

// Cluster types.
const (
	ClusterTypeManagement = "management"
	ClusterTypeMain       = "main"

	ClusterTypeVPN      = "vpn"
	ClusterTypeWorkload = "workload"

	// Keycloak modes for cluster.type=vpn clusters.
	//   managed:  clusteraid installs Keycloak via the keycloakx
	//             chart on this cluster, generates the admin
	//             password, and runs the gocloak realm reconciler.
	//   external: operator's existing Keycloak; clusteraid only
	//             configures kube-apiserver / NetBird Mgmt to trust
	//             it. The realm + clients must be set up by hand
	//             (see argocd-helm-charts/netbird/README.md, "Keycloak
	//             realm prerequisites") before bootstrap.
	KeycloakModeManaged  = "managed"
	KeycloakModeExternal = "external"
)

// Miscellaneous.
const (
	RepoURLObmondoKubeAid = "https://github.com/Obmondo/KubeAid"

	// Public HTTPS URL for KubeAid — used by ArgoCD (read-only, no deploy key needed).
	KubeAidPublicHTTPSURL = "https://github.com/Obmondo/KubeAid.git"

	// GitHub API URL for listing KubeAid releases (used to pick latest-1).
	KubeAidReleasesAPIURL = "https://api.github.com/repos/Obmondo/KubeAid/releases"

	// Local docker image tag clusteraid builds on first
	// buildKubePrometheus invocation. Holds the small jsonnet
	// toolchain (jsonnet, jb, gojsontoyaml) that runs build.sh
	// without requiring those binaries on the host. Tag is
	// stable; the image is built from the embedded Dockerfile in
	// pkg/core, so docker layer caching makes repeat builds free.
	KubePromBuilderImage = "clusteraid/kube-prom-builder:latest"

	GzippedFilenameSuffix = ".gz"
)

// Time durations
const (
	OneDay   = 24 * time.Hour
	OneMonth = 30 * OneDay
)

// Git related.
const (
	CommitAuthorName  = "ClusterAid"
	CommitAuthorEmail = "info@obmondo.com"
)

// Docker related.
const (
	DockerSocketPath         = "/var/run/docker.sock"
	DockerDefaultNetworkName = "default"
)

// K3s related.
const (
	// Cluster API runs in the K3d management cluster until 'clusterctl move', so this must be a
	// management cluster version KubeAid's Cluster API supports.
	ManagementClusterK3sVersion = "v1.37.3-k3s1"
)

// K8s version related
const (
	// The oldest K8s version ClusterAid supports, for every command. `cluster bootstrap` also
	// refuses end-of-life versions, which can be newer.
	MinSupportedK8sVersion = "v1.35"

	// Whatever is the latest K8s version, that becomes the max supported K8s version.
	// We get the latest K8s version from the K8s release API.
	K8sReleaseAPIURL = "https://dl.k8s.io/release/stable.txt"

	// URL pattern for fetching the latest patch of a specific minor version.
	// Use fmt.Sprintf with the minor version number, e.g. fmt.Sprintf(K8sStableMinorURLFmt, 34)
	// yields "https://dl.k8s.io/release/stable-1.34.txt".
	K8sStableMinorURLFmt = "https://dl.k8s.io/release/stable-1.%d.txt"

	// For the Bare Metal provider though, the story is a bit different.
	// We're using KubeOne v1.14. And you can see the K8s versions officially supported by KubeOne
	// here : https://docs.kubermatic.com/kubeone/v1.14/architecture/compatibility/supported-versions.
	// That range, from MinSupportedK8sVersion up, becomes the range of K8s version supported by
	// ClusterAid.
	// NOTE : The Bare Metal (KubeOne) provider is deprecated. KubeOne stays on v1.14, so this
	//        range is frozen.
	MinKubeOneSupportedK8sVersion = "v1.35"
	MaxKubeOneSupportedK8sVersion = "v1.36"
)

// Kubernetes -> KubePrometheus compatibility matrix.
// This makes it easy to select a default KubePrometheus version for a given K8s version.
// REFER : https://github.com/prometheus-operator/kube-prometheus?tab=readme-ov-file#compatibility.
var KubernetesKubePrometheusVersionCompatibilityMatrix = map[string][]string{
	"v1.32": {"v0.16.0"},
	"v1.33": {"v0.16.0", "v0.17.0", "v0.18.0"},
	"v1.34": {"v0.16.0", "v0.17.0", "v0.18.0"},
	"v1.35": {"v0.17.0", "v0.18.0", "v0.19.0"},
	"v1.36": {"v0.18.0", "v0.19.0"},
	"v1.37": {"v0.19.0"},
}

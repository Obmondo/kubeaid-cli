// Copyright 2025 Obmondo
// SPDX-License-Identifier: Apache-2.0

package parser

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode"

	gogit "github.com/go-git/go-git/v5"
	gogitConfig "github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	gogitMemory "github.com/go-git/go-git/v5/storage/memory"
	labelsPkg "github.com/siderolabs/talos/pkg/machinery/labels"
	"golang.org/x/crypto/ssh"
	"k8c.io/kubeone/pkg/executor"
	kubeonessh "k8c.io/kubeone/pkg/ssh"
	"k8s.io/apimachinery/pkg/util/version"

	"github.com/Obmondo/clusteraid/pkg/cert"
	"github.com/Obmondo/clusteraid/pkg/config"
	"github.com/Obmondo/clusteraid/pkg/config/validate"
	"github.com/Obmondo/clusteraid/pkg/constants"
	"github.com/Obmondo/clusteraid/pkg/globals"
	repourl "github.com/Obmondo/clusteraid/pkg/repository/url"
	"github.com/Obmondo/clusteraid/pkg/utils"
	"github.com/Obmondo/clusteraid/pkg/utils/logger"
	"github.com/Obmondo/clusteraid/pkg/utils/ui"
)

// operatorOutput is where warnOperator prints.
var operatorOutput io.Writer = os.Stderr

// warnOperator logs msg at WARN and prints it too : outside debug mode, stdout only carries ERROR
// records.
func warnOperator(ctx context.Context, msg string) {
	slog.WarnContext(ctx, msg)
	_, _ = fmt.Fprintln(operatorOutput, ui.Warning("WARN :"), msg)
}

// validateConfigs validates the parsed general and secrets config.
func validateConfigs(ctx context.Context) error {
	generalConfig := config.ParsedGeneralConfig
	secretsConfig := config.ParsedSecretsConfig
	cloudProviderName := globals.CloudProviderName

	// Before any check that can fail, so the notice is always shown.
	if cloudProviderName == constants.CloudProviderBareMetal {
		warnOperator(ctx, fmt.Sprintf(
			"The Bare Metal (KubeOne) provider is deprecated : it won't support K8s versions newer than %s",
			constants.MaxKubeOneSupportedK8sVersion,
		))
	}

	if err := validateConfigFields(
		ctx,
		generalConfig,
		secretsConfig,
		cloudProviderName,
		os.Stat,
	); err != nil {
		return err
	}

	if err := validateK8sVersion(ctx, generalConfig.Cluster.K8sVersion); err != nil {
		return fmt.Errorf("validating K8s version: %w", err)
	}

	if generalConfig.KubePrometheus != nil && generalConfig.KubePrometheus.Version != "" {
		if err := validateKubePrometheusVersion(
			ctx,
			generalConfig.KubePrometheus.Version,
			generalConfig.Cluster.K8sVersion,
		); err != nil {
			return fmt.Errorf("validating KubePrometheus version: %w", err)
		}
	}

	switch cloudProviderName {
	case constants.CloudProviderAWS:
		return validateAWSConfig()
	case constants.CloudProviderAzure:
		return validateAzureConfig()
	case constants.CloudProviderHetzner:
		return validateHetznerConfig(ctx)
	case constants.CloudProviderBareMetal:
		return validateBareMetalConfig()
	case constants.CloudProviderBYOH:
		return validateBYOHConfig(ctx)
	case constants.CloudProviderLocal:
		return validateLocalConfig(generalConfig.Cloud.Local, generalConfig.Cluster.K8sVersion, hostOS)
	}
	return nil
}

// hostOS is the OS clusteraid runs on. Tests replace it.
var hostOS = runtime.GOOS

// k0s installs on the machine clusteraid runs on, and k0s runs on Linux only. It releases each
// minor version from .1.
func validateLocalConfig(local *config.LocalConfig, k8sVersion, goos string) error {
	if local.Distribution != constants.LocalDistributionK0s {
		return nil
	}
	if goos != "linux" {
		return fmt.Errorf("k0s runs on Linux only, and this machine runs %s: set cloud.local.distribution to k3d", goos)
	}
	if parsed, err := version.ParseSemantic(k8sVersion); err == nil && parsed.Patch() == 0 {
		return fmt.Errorf("k0s releases each minor version from .1, so there's no k0s for %s: "+
			"set cluster.k8sVersion to v%d.%d.1 or later", k8sVersion, parsed.Major(), parsed.Minor())
	}
	return nil
}

type statFunc func(string) (os.FileInfo, error)

func validateConfigFields(
	ctx context.Context,
	generalConfig *config.GeneralConfig,
	secretsConfig *config.SecretsConfig,
	cloudProviderName string,
	stat statFunc,
) error {
	validators := []func() error{
		func() error { return validateClusterName(generalConfig.Cluster.Name) },
		func() error { return validateClusterType(generalConfig.Cluster.Type, cloudProviderName) },
		validateHCloudControlPlaneLoadBalancerEndpointNotIP,
		func() error { return validateLANAddress(generalConfig.Cloud.Local) },
		func() error { return validateConfigStructTags(generalConfig, secretsConfig) },
		func() error {
			if err := validateKeycloakConfig(); err != nil {
				return fmt.Errorf("validating cluster.keycloak: %w", err)
			}
			return nil
		},
		func() error {
			return validateKubeAidForkVersion(ctx, generalConfig.Forks.KubeaidFork, cloudProviderName)
		},
		func() error { return validateKubeaidConfigRepoURL(generalConfig.Forks.KubeaidConfigFork.URL) },
		func() error {
			return validateSeparateGitKeys(ctx, generalConfig.Git, generalConfig.Cluster.ArgoCD.DeployKeys.KubeaidConfig)
		},
		func() error { return validateAdditionalUsers(generalConfig.Cluster.AdditionalUsers) },
		func() error { return validateKnownHostsEntries(ctx, generalConfig.Git.KnownHosts) },
		func() error { return validateObmondoMonitoring(generalConfig.Obmondo, stat) },
		func() error { return validateACMEDNS01(generalConfig.Cluster, secretsConfig.ACME) },
	}

	for _, validator := range validators {
		if err := validator(); err != nil {
			return err
		}
	}

	return nil
}

func validateKubeaidConfigRepoURL(repoURL string) error {
	if repourl.UsingHTTPBasedProtocol(repoURL) {
		return fmt.Errorf("forkURLs.kubeaidConfig.url is %s: use the repo's SSH URL, like git@github.com:you/kubeaid-config.git. "+
			"clusteraid pushes to it over SSH only", repoURL)
	}
	return nil
}

// RejectSharedGitKey makes a push key that is also ArgoCD's key fail validation. Only `cluster bootstrap`
// sets it : the other commands warn, so a cluster made with one key can still be upgraded, recovered or deleted.
var RejectSharedGitKey bool

// ArgoCD's key goes into the cluster and must stay read-only, so it can't also be the push key.
func validateSeparateGitKeys(ctx context.Context, gitConfig config.GitConfig, argoCDKey config.SSHKeyPairConfig) error {
	if gitConfig.SSHKeyPairConfig == nil || gitConfig.UseSSHAgent || gitConfig.PrivateKeyFilePath == "" {
		return nil
	}
	if !utils.SamePath(gitConfig.PrivateKeyFilePath, argoCDKey.PrivateKeyFilePath) {
		return nil
	}
	shared := fmt.Sprintf("git.privateKeyFilePath and cluster.argoCD.deployKeys.kubeaidConfig.privateKeyFilePath "+
		"are both %s. ArgoCD's key goes into the cluster and must be read-only", gitConfig.PrivateKeyFilePath)
	if RejectSharedGitKey {
		return errors.New(shared + ", so push with a separate key")
	}
	warnOperator(ctx, shared+". Proceeding, but push with a separate key : `cluster bootstrap` refuses this")
	return nil
}

// validateACMEDNS01 enforces the cross-field requirements of the
// DNS-01 ClusterIssuer: the block needs an ACME account email to
// register with, and the Cloudflare API token the solver authenticates
// with (sealed into cert-manager/cloudflare-api-token). Validated at
// parse time so a half-configured issuer fails here instead of as a
// CertificateRequest stuck Pending on the cluster. Provider values are
// constrained by the struct's oneof tag.
func validateACMEDNS01(cluster config.ClusterConfig, acmeCreds *config.ACMECredentials) error {
	if cluster.ACMEDNS01 == nil {
		return nil
	}

	if cluster.ACMEEmail == "" {
		return errors.New(
			"cluster.acmeEmail is required when cluster.acmeDNS01 is set — it registers the Let's Encrypt account the DNS-01 issuer uses",
		)
	}

	if acmeCreds == nil || acmeCreds.CloudflareAPIToken == "" {
		return errors.New(
			"secrets.yaml: acme.cloudflareApiToken is required when cluster.acmeDNS01 is set — the DNS-01 solver creates TXT challenge records with it (needs Zone:Read + DNS:Edit on the solved zones)",
		)
	}

	return nil
}

// validateClusterName rejects dots — the name is spliced into DNS labels
// like the NetBird peer FQDN `k8s-<name>` and HCloud/Robot resource
// names.
//
// Deliberately narrower than the interactive prompt's clusterName
// validator (pkg/config/validate.ClusterName, which also enforces
// RFC-1123 shape and a 63-char limit): this check runs on every `cluster`
// subcommand via ParseConfigFiles, including sync/upgrade/delete against
// an already-bootstrapped cluster, not just fresh config. Tightening it
// to match the prompt needs verifying against every existing
// kubeaid-config-<customer> general.yaml first — a name that fails the
// stricter rule but is already running would break routine operations
// on that cluster, not just reject a new one.
func validateClusterName(clusterName string) error {
	if strings.Contains(clusterName, ".") {
		return errors.New("cluster name cannot contain any dots")
	}
	return nil
}

func validateClusterType(clusterType, cloudProviderName string) error {
	if clusterType == constants.ClusterTypeVPN && cloudProviderName != constants.CloudProviderHetzner {
		return errors.New("cluster type VPN is supported only for the Hetzner provider as of now")
	}
	return nil
}

// validateConfigStructTags delegates to pkg/configvalidate, which owns the
// struct-tag validation so it can be reached without this package.
func validateConfigStructTags(
	generalConfig *config.GeneralConfig,
	secretsConfig *config.SecretsConfig,
) error {
	return validate.StructTags(generalConfig, secretsConfig)
}

// commitHashPattern matches a git commit hash — either the full 40
// hex chars (SHA-1) or a 64-char SHA-256 once git ever moves us
// there. We reject these as kubeaid-fork pin values so the rest of
// the codebase can rely on `version` being a tag or branch only.
// That assumption unlocks shallow clones (Depth: 1 +
// ReferenceName: refs/tags/<v> or refs/heads/<v>) — kubeaid-fork is
// read-only on our side, we never walk its history, no reason to
// download more than the tagged tree.
//
// Commit-hash pinning was a dev-setup convenience that nobody uses
// in production. Removing it cuts ~hundreds of MB off first-time
// kubeaid-fork clones and lets re-run fetches scope to the one ref
// the operator actually pinned.
var commitHashPattern = regexp.MustCompile(`^[a-fA-F0-9]{40}$|^[a-fA-F0-9]{64}$`)

// validateKubeAidForkVersion enforces the rules on cluster.forks.kubeaid.version:
//
//   - Required for non-local providers.
//   - Cannot be the literal "latest" — operators who want the latest
//     tag should run `clusteraid setup` (which auto-detects the latest
//     stable release via the GitHub releases API and writes a concrete
//     tag to general.yaml). A floating "latest" pin in committed config
//     means the same general.yaml produces a different cluster on
//     different days; not the contract we want.
//   - Cannot be a commit hash — see commitHashPattern docstring above.
//   - For HTTPS-form fork URLs, must resolve to an existing tag or
//     branch on the remote. We probe via remote.ListContext at validate
//     time so a typo'd version fails fast — before clusteraid has done
//     any irreversible work like provisioning Hetzner infra. SSH-form
//     URLs skip the probe (would need auth setup + a YubiKey touch at
//     validation time, both unwelcome before the bootstrap proper).
//
// Empty version (allowed for the local provider) skips all checks.
func validateKubeAidForkVersion(ctx context.Context, kubeAidFork config.KubeAidForkConfig, cloudProviderName string) error {
	version := kubeAidFork.Version
	if cloudProviderName != constants.CloudProviderLocal && version == "" {
		return errors.New("forkURLs.kubeaid.version is required for non-local providers")
	}
	if version == "" {
		return nil
	}
	if strings.EqualFold(version, "latest") {
		return errors.New(
			`KubeAid fork version "latest" is not accepted; use a concrete tag (run "clusteraid setup" to autofill the latest stable release tag) or a branch name`,
		)
	}
	if commitHashPattern.MatchString(version) {
		return fmt.Errorf(
			"KubeAid version %q looks like a commit hash; pinning to a commit is no longer supported. Use a tag (e.g. v0.21.5) or a branch name (e.g. main); if you need a specific commit, tag it upstream first",
			version,
		)
	}
	if repourl.UsingHTTPBasedProtocol(kubeAidFork.URL) {
		if err := probeKubeAidForkVersionExists(ctx, kubeAidFork.URL, version); err != nil {
			return err
		}
	}
	return nil
}

// probeKubeAidForkVersionExists ls-remotes the given HTTPS URL and
// returns an error when version isn't a tag or branch on the remote.
// Catches typos and non-existent versions before the bootstrap touches
// any infra. Public-repo HTTPS only — no auth. SSH callers don't reach
// this function.
func probeKubeAidForkVersionExists(ctx context.Context, url, version string) error {
	probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	remote := gogit.NewRemote(gogitMemory.NewStorage(), &gogitConfig.RemoteConfig{
		Name: gogit.DefaultRemoteName,
		URLs: []string{url},
	})
	refs, err := remote.ListContext(probeCtx, &gogit.ListOptions{})
	if err != nil {
		return fmt.Errorf(
			"probing %s for KubeAid version %q: %w (network issue, or version refers to a private repo on an HTTPS URL)",
			url, version, err,
		)
	}

	wantTag := plumbing.NewTagReferenceName(version)
	wantBranch := plumbing.NewBranchReferenceName(version)
	for _, ref := range refs {
		if ref.Name() == wantTag || ref.Name() == wantBranch {
			return nil
		}
	}
	return fmt.Errorf(
		"KubeAid version %q not found as a tag or branch on %s — check for typos, or push the tag upstream first",
		version, url,
	)
}

func validateAdditionalUsers(additionalUsers []config.UserConfig) error {
	for _, additionalUser := range additionalUsers {
		if additionalUser.Name == "ubuntu" {
			return errors.New("additional user name cannot be ubuntu")
		}
		if _, _, _, _, err := ssh.ParseAuthorizedKey([]byte(additionalUser.SSHPublicKey)); err != nil {
			return fmt.Errorf(
				"SSH public key is invalid for additional user %q: %w",
				additionalUser.Name,
				err,
			)
		}
	}
	return nil
}

func validateObmondoMonitoring(
	obmondo *config.ObmondoConfig,
	stat statFunc,
) error {
	if obmondo == nil {
		return nil
	}

	// obmondo.monitoring no longer requires a certificate. It asks for
	// kube-prometheus, which an opensource user is entitled to — the
	// Obmondo-side wiring (client cert secret, alertmanager push, the
	// KubeAid Agent app) keys off the certificate being present instead,
	// see config.ObmondoIntegrationEnabled.
	//
	// What is still validated is that the pair is coherent: half a pair is
	// always a mistake, and a path that points at nothing would otherwise
	// surface as an unreadable file midway through rendering.
	certSet := obmondo.CertPath != ""
	keySet := obmondo.KeyPath != ""

	switch {
	case certSet && !keySet:
		return errors.New(
			"obmondo.certPath is set but obmondo.keyPath is empty, " +
				"the private key paired with the certificate is required",
		)

	case keySet && !certSet:
		return errors.New(
			"obmondo.keyPath is set but obmondo.certPath is empty, " +
				"the certificate paired with the private key is required",
		)

	case !certSet && !keySet:
		return nil
	}

	if _, err := stat(obmondo.CertPath); err != nil {
		return fmt.Errorf("obmondo.certPath does not exist: %w", err)
	}
	if _, err := stat(obmondo.KeyPath); err != nil {
		return fmt.Errorf("obmondo.keyPath does not exist: %w", err)
	}

	// Parsed once here rather than at every render site: templates.go reads
	// the CN out of this file to stamp into cluster-vars, so a file that is
	// present but is not a certificate would otherwise surface midway
	// through rendering instead of while the operator is still looking at
	// their config.
	if _, err := cert.ReadCN(obmondo.CertPath); err != nil {
		return fmt.Errorf("obmondo.certPath is not a readable X.509 certificate: %w", err)
	}

	return nil
}

func validateK8sVersion(ctx context.Context, k8sVersion string) error {
	if !strings.HasPrefix(k8sVersion, "v") {
		return errors.New("K8s version must start with 'v' (for e.g.: v1.35.0)")
	}

	semver, err := version.ParseSemantic(k8sVersion)
	if err != nil {
		return fmt.Errorf("parsing K8s semantic version %q: %w", k8sVersion, err)
	}

	parsedK8sVersion, err := version.ParseMajorMinor(
		fmt.Sprintf("v%d.%d", semver.Major(), semver.Minor()),
	)
	if err != nil {
		return fmt.Errorf("parsing K8s major.minor version %q: %w", k8sVersion, err)
	}

	minSupported, err := version.ParseMajorMinor(constants.MinSupportedK8sVersion)
	if err != nil {
		return fmt.Errorf("parsing min supported K8s version: %w", err)
	}
	if parsedK8sVersion.LessThan(minSupported) {
		return fmt.Errorf("K8s version must be %s or newer, not %s", constants.MinSupportedK8sVersion, k8sVersion)
	}

	if err := checkK8sNotReleased(k8sVersion); err != nil {
		return fmt.Errorf("K8s version is not released: %w", err)
	}

	if globals.CloudProviderName == constants.CloudProviderBareMetal {
		parsedMin, err := version.ParseMajorMinor(constants.MinKubeOneSupportedK8sVersion)
		if err != nil {
			return fmt.Errorf("parsing min KubeOne supported K8s version: %w", err)
		}
		parsedMax, err := version.ParseMajorMinor(constants.MaxKubeOneSupportedK8sVersion)
		if err != nil {
			return fmt.Errorf("parsing max KubeOne supported K8s version: %w", err)
		}

		inRange := parsedK8sVersion.AtLeast(parsedMin) &&
			(parsedK8sVersion.LessThan(parsedMax) || parsedK8sVersion.EqualTo(parsedMax))
		if !inRange {
			return fmt.Errorf(
				"K8s version must be in the range (inclusive) : %s - %s for the Bare Metal (KubeOne) provider",
				constants.MinKubeOneSupportedK8sVersion,
				constants.MaxKubeOneSupportedK8sVersion,
			)
		}
	}

	if err := checkK8sLifecycle(ctx, k8sVersion); err != nil {
		return fmt.Errorf("K8s version is not supported: %w", err)
	}
	return nil
}

func validateAWSConfig() error {
	if config.ParsedSecretsConfig.AWS == nil {
		return errors.New("AWS credentials not provided")
	}

	awsConfig := config.ParsedGeneralConfig.Cloud.AWS

	validateControlPlaneFlavour := validateAWSSelfManagedConfig
	if awsConfig.EKS {
		validateControlPlaneFlavour = validateAWSEKSConfig
	}
	if err := validateControlPlaneFlavour(awsConfig); err != nil {
		return err
	}

	for _, awsAutoScalableNodeGroup := range awsConfig.NodeGroups {
		if err := validateAutoScalableNodeGroup(
			&awsAutoScalableNodeGroup.AutoScalableNodeGroup,
		); err != nil {
			return err
		}
	}
	return nil
}

// validateAWSEKSConfig enforces the cross-field rules of an EKS cluster : AWS
// owns the control plane (multi-AZ by design, no replicas / instance type /
// AMI to pick), worker AMIs are resolved by CAPA via
// ami.eksLookupType: AmazonLinux2023, and workers stay keyless (use SSM
// Session Manager for debugging). AL2023 node bootstrapping (NodeadmConfig)
// needs Kubernetes >= v1.33, which MinSupportedK8sVersion already ensures.
func validateAWSEKSConfig(awsConfig *config.AWSConfig) error {
	if awsConfig.ControlPlane != nil {
		return errors.New(
			"cloud.aws.controlPlane must not be set when cloud.aws.eks is true — AWS manages the EKS control plane",
		)
	}
	if awsConfig.SSHKeyName != "" {
		return errors.New(
			"cloud.aws.sshKeyName must not be set when cloud.aws.eks is true — EKS workers stay keyless (use SSM Session Manager for node access)",
		)
	}
	for _, nodeGroup := range awsConfig.NodeGroups {
		if nodeGroup.AMI != nil {
			return fmt.Errorf(
				"cloud.aws.nodeGroups[%s].ami must not be set when cloud.aws.eks is true — CAPA resolves the EKS optimized AL2023 AMI itself",
				nodeGroup.Name,
			)
		}
		if nodeGroup.SSHKeyName != "" {
			return fmt.Errorf(
				"cloud.aws.nodeGroups[%s].sshKeyName must not be set when cloud.aws.eks is true — EKS workers stay keyless",
				nodeGroup.Name,
			)
		}
	}
	if len(awsConfig.NodeGroups) == 0 {
		return errors.New(
			"at least one node-group is required when cloud.aws.eks is true — an EKS cluster has no control-plane nodes to schedule workloads on",
		)
	}

	return nil
}

// validateAWSSelfManagedConfig enforces the fields a kubeadm based (self
// managed control plane) AWS cluster needs — previously struct-tag enforced,
// moved here because they must stay unset for EKS.
func validateAWSSelfManagedConfig(awsConfig *config.AWSConfig) error {
	if awsConfig.ControlPlane == nil {
		return errors.New("cloud.aws.controlPlane is required (unless cloud.aws.eks is true)")
	}
	if awsConfig.SSHKeyName == "" {
		return errors.New("cloud.aws.sshKeyName is required (unless cloud.aws.eks is true)")
	}
	for _, nodeGroup := range awsConfig.NodeGroups {
		if nodeGroup.AMI == nil || nodeGroup.AMI.ID == "" {
			return fmt.Errorf("cloud.aws.nodeGroups[%s].ami.id is required (unless cloud.aws.eks is true)", nodeGroup.Name)
		}
		if nodeGroup.SSHKeyName == "" {
			return fmt.Errorf("cloud.aws.nodeGroups[%s].sshKeyName is required (unless cloud.aws.eks is true)", nodeGroup.Name)
		}
	}
	return nil
}

func validateAzureConfig() error {
	if config.ParsedSecretsConfig.Azure == nil {
		return errors.New("azure credentials not provided")
	}

	azureConfig := config.ParsedGeneralConfig.Cloud.Azure

	validateControlPlaneFlavour := validateAzureSelfManagedConfig
	if azureConfig.AKS {
		validateControlPlaneFlavour = validateAzureAKSConfig
	}
	if err := validateControlPlaneFlavour(azureConfig); err != nil {
		return err
	}

	for _, azureAutoScalableNodeGroup := range azureConfig.NodeGroups {
		if err := validateAutoScalableNodeGroup(
			&azureAutoScalableNodeGroup.AutoScalableNodeGroup,
		); err != nil {
			return err
		}
	}
	return nil
}

// aksAgentPoolNamePattern matches a valid AKS (Linux) agent-pool name : 1-12
// characters, lowercase alphanumeric, starting with a letter. Azure rejects
// anything else at ManagedCluster creation time — validating here fails the
// config fast instead of erroring against the Azure API mid-bootstrap.
var aksAgentPoolNamePattern = regexp.MustCompile(`^[a-z][a-z0-9]{0,11}$`)

// validateAzureAKSConfig enforces the cross-field rules of an AKS cluster :
// Azure owns the control plane and the node images (no replicas / VM size /
// image to pick, keyless nodes), and CAPZ authenticates with the AAD service
// principal directly — so the whole workload-identity machinery (storage
// account hosting the OIDC provider, UAMIs, issuer key pair) stays unset.
// Workers are AKS agent pools, whose names Azure constrains.
func validateAzureAKSConfig(azureConfig *config.AzureConfig) error {
	if azureConfig.ControlPlane != nil {
		return errors.New(
			"cloud.azure.controlPlane must not be set when cloud.azure.aks is true — Azure manages the AKS control plane",
		)
	}
	if azureConfig.SSHPublicKey != "" {
		return errors.New(
			"cloud.azure.sshPublicKey must not be set when cloud.azure.aks is true — AKS nodes stay keyless (use `az aks command invoke` for node access)",
		)
	}
	if azureConfig.CanonicalUbuntuImage != nil {
		return errors.New(
			"cloud.azure.canonicalUbuntuImage must not be set when cloud.azure.aks is true — AKS manages the node images itself",
		)
	}
	if azureConfig.StorageAccount != "" {
		return errors.New(
			"cloud.azure.storageAccount must not be set when cloud.azure.aks is true — it only hosts the self-managed workload-identity OIDC provider",
		)
	}
	if azureConfig.WorkloadIdentity != nil {
		return errors.New(
			"cloud.azure.workloadIdentity must not be set when cloud.azure.aks is true — CAPZ authenticates with the AAD service principal directly (AKS's own OIDC issuer will back workload identity later)",
		)
	}
	if azureConfig.AADApplication != nil {
		return errors.New(
			"cloud.azure.aadApplication must not be set when cloud.azure.aks is true — it only feeds the self-managed workload-identity role assignments",
		)
	}
	if config.ParsedGeneralConfig.Cloud.DisasterRecovery != nil {
		return errors.New(
			"cloud.disasterRecovery isn't supported when cloud.azure.aks is true yet — Azure DR provisioning rides the workload-identity machinery AKS clusters skip",
		)
	}

	if len(azureConfig.NodeGroups) == 0 {
		return errors.New(
			"at least one node-group is required when cloud.azure.aks is true — an AKS cluster needs a System agent pool and has no control-plane nodes to schedule workloads on",
		)
	}
	for _, nodeGroup := range azureConfig.NodeGroups {
		if !aksAgentPoolNamePattern.MatchString(nodeGroup.Name) {
			return fmt.Errorf(
				"cloud.azure.nodeGroups[%s].name is not a valid AKS agent-pool name — 1-12 lowercase alphanumeric characters, starting with a letter",
				nodeGroup.Name,
			)
		}
	}
	return nil
}

// validateAzureSelfManagedConfig enforces the fields a kubeadm based (self
// managed control plane) Azure cluster needs — previously struct-tag enforced,
// moved here because they must stay unset for AKS.
func validateAzureSelfManagedConfig(azureConfig *config.AzureConfig) error {
	if azureConfig.ControlPlane == nil {
		return errors.New("cloud.azure.controlPlane is required (unless cloud.azure.aks is true)")
	}
	if azureConfig.SSHPublicKey == "" {
		return errors.New("cloud.azure.sshPublicKey is required (unless cloud.azure.aks is true)")
	}
	if azureConfig.CanonicalUbuntuImage == nil {
		return errors.New("cloud.azure.canonicalUbuntuImage is required (unless cloud.azure.aks is true)")
	}
	if azureConfig.StorageAccount == "" {
		return errors.New("cloud.azure.storageAccount is required (unless cloud.azure.aks is true)")
	}
	if azureConfig.WorkloadIdentity == nil {
		return errors.New("cloud.azure.workloadIdentity is required (unless cloud.azure.aks is true)")
	}
	if azureConfig.AADApplication == nil {
		return errors.New("cloud.azure.aadApplication is required (unless cloud.azure.aks is true)")
	}
	return nil
}

func validateHetznerConfig(ctx context.Context) error {
	if config.ParsedSecretsConfig.Hetzner == nil {
		return errors.New("hetzner credentials not provided")
	}

	// HCloud API token is required for every Hetzner mode, including
	// pure bare-metal: the cloud-credentials Secret now renders it
	// unconditionally because CAPH's getAndValidateHCloudToken()
	// rejects an empty/missing hcloud key in every controller's
	// Reconcile() (including HetznerBareMetalMachine — even though
	// the bare-metal reconcile path only touches Robot API), AND
	// clusteraid's vSwitch-to-HCloud-Network bridging at bootstrap
	// uses the same token. Earlier revisions allowed an empty value
	// here for bare-metal under the assumption that bare-metal never
	// touched HCloud — that assumption is wrong.
	if config.ParsedSecretsConfig.Hetzner.APIToken == "" {
		return errors.New("secrets.yaml: hetzner.apiToken is required for every cloud.hetzner.mode (hcloud, hybrid, bare-metal)")
	}

	if config.ParsedGeneralConfig.Cluster.Type == constants.ClusterTypeVPN {
		if config.ParsedGeneralConfig.Cloud.Hetzner.Mode != constants.HetznerModeHCloud {
			return errors.New(
				"VPN cluster can only exist in HCloud — set Hetzner mode to hcloud",
			)
		}
		config.ParsedGeneralConfig.Cloud.Hetzner.HCloudVPNCluster = nil
	}

	if config.UsingHCloud() {
		if err := validateHCloudConfig(); err != nil {
			return err
		}
		if err := validateHCloudSingleNodePublic(ctx); err != nil {
			return err
		}
	}
	if config.UsingHetznerBareMetal() {
		if err := validateHetznerBareMetalConfig(); err != nil {
			return err
		}
		// AllowPublic is parsed and validated but not rendered into the Cilium
		// host-firewall policy — its world-facing ports come from
		// hostNetworkPolicy.publicPorts (default [80, 443]). Warn so operators
		// don't silently misconfigure.
		bm := config.ParsedGeneralConfig.Cloud.Hetzner.BareMetal
		if bm != nil && len(bm.Firewall.AllowPublic) > 0 {
			slog.WarnContext(
				ctx,
				"firewall.allowPublic is set but not rendered into the Cilium "+
					"host-firewall policy; add the ports to "+
					"hostNetworkPolicy.publicPorts in the cilium chart values "+
					"overlay instead",
				slog.Int("count", len(bm.Firewall.AllowPublic)),
			)
		}
	}
	return nil
}

func validateHCloudConfig() error {
	hetznerConfig := config.ParsedGeneralConfig.Cloud.Hetzner

	if hetznerConfig.HCloud == nil {
		return errors.New("HCloud specific details not provided")
	}
	// hetzner.apiToken presence is enforced unconditionally in
	// validateHetznerConfig — no per-mode check needed here anymore.
	if config.ControlPlaneInHCloud() && hetznerConfig.ControlPlane.HCloud == nil {
		return errors.New("HCloud specific control-plane details not provided")
	}
	if err := validateHCloudControlPlaneLoadBalancerEndpointNotIP(); err != nil {
		return err
	}

	for _, hCloudNodeGroup := range hetznerConfig.NodeGroups.HCloud {
		if err := validateAutoScalableNodeGroup(&hCloudNodeGroup.AutoScalableNodeGroup); err != nil {
			return err
		}
	}
	return nil
}

func validateHCloudControlPlaneLoadBalancerEndpointNotIP() error {
	hetznerConfig := config.ParsedGeneralConfig.Cloud.Hetzner
	if hetznerConfig == nil || hetznerConfig.ControlPlane.HCloud == nil {
		return nil
	}

	endpoint := hetznerConfig.ControlPlane.HCloud.LoadBalancer.Endpoint
	if endpoint != "" && net.ParseIP(endpoint) != nil {
		return errors.New("control-plane HCloud load-balancer Endpoint must be a DNS name, not an IP address")
	}
	return nil
}

// Runs before the struct tags, which only say the lan_address tag failed, not why.
func validateLANAddress(local *config.LocalConfig) error {
	if local == nil || local.LANAddress == "" {
		return nil
	}
	if err := validate.LANAddress(local.LANAddress); err != nil {
		return fmt.Errorf("validating cloud.local.lanAddress: %w", err)
	}
	return nil
}

// validateHCloudSingleNodePublic checks the single-node public control-plane
// topology's two requirements: loadBalancer.endpoint set (there is no LB, and
// CAPH needs the apiserver endpoint at manifest-render time, before the node's
// IP exists) and a CP machineType with >= 8 GB RAM (the one node runs the
// whole cluster). No-op for other topologies.
func validateHCloudSingleNodePublic(ctx context.Context) error {
	if !config.HCloudSingleNodePublic() {
		return nil
	}

	if config.ParsedGeneralConfig.Cloud.Hetzner.ControlPlane.HCloud.LoadBalancer.Endpoint == "" {
		return errors.New(
			"a single-node HCloud cluster has no control-plane load balancer, so " +
				"cloud.hetzner.controlPlane.hcloud.loadBalancer.endpoint must be set to the api DNS " +
				"name you will point at the control-plane node's public IP",
		)
	}

	machineType := config.ParsedGeneralConfig.Cloud.Hetzner.ControlPlane.HCloud.MachineType
	specs, err := globals.CloudProvider.GetVMSpecs(ctx, machineType)
	if err != nil {
		return fmt.Errorf("checking control-plane machineType %q memory: %w", machineType, err)
	}
	if specs.Memory < 8 {
		return fmt.Errorf(
			"a single-node HCloud cluster runs entirely on the one node, so its "+
				"machineType needs >= 8 GB RAM; %q has %d GB", machineType, specs.Memory,
		)
	}

	return nil
}

func validateHetznerBareMetalConfig() error {
	if config.ParsedSecretsConfig.Hetzner.Robot == nil {
		return errors.New("hetzner robot user and password not provided")
	}

	hetznerConfig := config.ParsedGeneralConfig.Cloud.Hetzner

	if hetznerConfig.BareMetal == nil {
		return errors.New("hetzner bare metal specific details not provided")
	}

	if hetznerConfig.Mode == constants.HetznerModeHybrid && hetznerConfig.BareMetal.VSwitch == nil {
		return errors.New("VSwitch details not provided")
	}

	if config.ControlPlaneInHetznerBareMetal() && hetznerConfig.ControlPlane.BareMetal == nil {
		return errors.New("hetzner bare metal specific control-plane details not provided")
	}

	for _, hetznerBaremetalNodeGroup := range hetznerConfig.NodeGroups.BareMetal {
		if err := validateNodeGroup(&hetznerBaremetalNodeGroup.NodeGroup); err != nil {
			return err
		}
	}
	return nil
}

func validateBareMetalConfig() error {
	bareMetalConfig := config.ParsedGeneralConfig.Cloud.BareMetal

	// NOTE : The struct tag validation doesn't catch this - 'required' passes for an empty
	//        (non-nil) slice, which is exactly what 'hosts: []' parses to.
	if len(bareMetalConfig.ControlPlane.Hosts) == 0 {
		return errors.New(
			"no control-plane hosts found under cloud.bare-metal.controlPlane.hosts : at least one is required",
		)
	}

	for _, host := range allBareMetalHosts() {
		if err := validateBareMetalHostAddresses(host); err != nil {
			return err
		}
	}
	return nil
}

// ValidateBareMetalServerPreRequisites SSHes into every Bare Metal host and verifies the
// KubeOne pre-requisites : lowercase hostname, the Docker APT repository installed the way
// KubeOne expects, and the socat / conntrack / pigz packages. Every failure names the server
// it happened on. No-op for other providers.
func ValidateBareMetalServerPreRequisites(ctx context.Context) error {
	if globals.CloudProviderName != constants.CloudProviderBareMetal {
		return nil
	}

	connector := kubeonessh.NewConnector(ctx)

	for _, host := range allBareMetalHosts() {
		if err := validateBareMetalServer(ctx, host, connector); err != nil {
			return fmt.Errorf("server %s : %w", bareMetalHostDisplayAddress(host), err)
		}
	}
	return nil
}

// allBareMetalHosts returns the control-plane hosts followed by every node-group host.
func allBareMetalHosts() []*config.BareMetalHost {
	bareMetalConfig := config.ParsedGeneralConfig.Cloud.BareMetal

	hosts := []*config.BareMetalHost{}
	hosts = append(hosts, bareMetalConfig.ControlPlane.Hosts...)
	for _, nodeGroup := range bareMetalConfig.NodeGroups {
		hosts = append(hosts, nodeGroup.Hosts...)
	}
	return hosts
}

// bareMetalHostDisplayAddress renders the host's identity for error messages.
func bareMetalHostDisplayAddress(host *config.BareMetalHost) string {
	switch {
	case host.PublicAddress != nil:
		return *host.PublicAddress
	case host.PrivateAddress != nil:
		return *host.PrivateAddress
	default:
		return "<no address>"
	}
}

// validateBareMetalHostAddresses is the pure-config part : an address must be present, and a
// provided private IP must parse.
func validateBareMetalHostAddresses(host *config.BareMetalHost) error {
	if host.PublicAddress == nil && host.PrivateAddress == nil {
		return errors.New("neither public, nor private IP address provided for a Bare Metal host")
	}

	if host.PrivateAddress != nil {
		if parsedPrivateIP := net.ParseIP(*host.PrivateAddress); parsedPrivateIP == nil {
			return fmt.Errorf(
				"invalid private IP address %q provided for Bare Metal host",
				*host.PrivateAddress,
			)
		}
	}
	return nil
}

func validateAutoScalableNodeGroup(
	autoScalableNodeGroup *config.AutoScalableNodeGroup,
) error {
	if err := validateNodeGroup(&autoScalableNodeGroup.NodeGroup); err != nil {
		return err
	}
	if autoScalableNodeGroup.MinSize > autoScalableNodeGroup.Maxsize {
		return fmt.Errorf(
			"node-group %q: replica count should be <= its max-size",
			autoScalableNodeGroup.Name,
		)
	}
	return nil
}

func validateNodeGroup(nodeGroup *config.NodeGroup) error {
	return validateLabelsAndTaints(nodeGroup.Name, nodeGroup.Labels, nodeGroup.Taints)
}

func validateBareMetalServer(
	ctx context.Context, host *config.BareMetalHost, connector *kubeonessh.Connector,
) error {
	bareMetalConfig := config.ParsedGeneralConfig.Cloud.BareMetal

	var sshAddresses []string
	if host.PublicAddress != nil {
		sshAddresses = append(sshAddresses, *host.PublicAddress)
	}
	if host.PrivateAddress != nil {
		sshAddresses = append(sshAddresses, *host.PrivateAddress)
	}

	slog.InfoContext(
		ctx, "Ensuring that the server meets the pre-requisites",
		slog.Any("addresses", sshAddresses),
	)

	privateKey := ""
	switch {
	case host.SSH != nil && host.SSH.SSHKeyPairConfig != nil:
		privateKey = host.SSH.PrivateKey
	case bareMetalConfig.SSH.SSHKeyPairConfig != nil:
		privateKey = bareMetalConfig.SSH.PrivateKey
	default:
	}

	var connection executor.Interface
	for _, address := range sshAddresses {
		ctx = logger.AppendSlogAttributesToCtx(ctx, []slog.Attr{
			slog.String("address", address),
		})

		opts := kubeonessh.Opts{
			Context:    ctx,
			Hostname:   address,
			Port:       22,
			Username:   "root",
			PrivateKey: []byte(privateKey),
			Timeout:    time.Second * 10,
		}
		if len(privateKey) == 0 {
			opts.AgentSocket = os.Getenv(constants.EnvNameSSHAuthSock)
		}

		var err error
		connection, err = kubeonessh.NewConnection(connector, opts)
		if err == nil {
			slog.InfoContext(ctx, "SSH connection established")
			break
		}
		slog.WarnContext(ctx, "SSH connection failed, trying next address", logger.Error(err))
	}

	if connection == nil {
		return errors.New("failed to SSH into server using any address")
	}
	defer connection.Close()

	slog.DebugContext(ctx, "Opened an SSH connection to the server")

	hostname, _, _, err := connection.Exec("cat /etc/hostname")
	if err != nil {
		return fmt.Errorf("determining server hostname: %w", err)
	}
	for _, letter := range hostname {
		if unicode.IsUpper(letter) {
			return fmt.Errorf(
				"server's hostname %q must not contain any uppercase letters",
				hostname,
			)
		}
	}

	dockerCheckCmd := "[ ! -f /etc/apt/sources.list.d/docker.sources ] && [ ! -f /etc/apt/keyrings/docker.asc ]"
	if _, _, _, err := connection.Exec(dockerCheckCmd); err != nil {
		return fmt.Errorf(`docker APT repository not installed using KubeOne's commands.
Please install the Docker APT repository using commands which KubeOne use :

  		sudo apt-get update
			sudo apt-get install -y apt-transport-https ca-certificates curl lsb-release
			sudo install -m 0755 -d /etc/apt/keyrings
			sudo rm -f /etc/apt/keyrings/docker.gpg
			curl -fsSL https://download.docker.com/linux/$(lsb_release -si | tr '[:upper:]' '[:lower:]')/gpg | sudo gpg --dearmor -o /etc/apt/keyrings/docker.gpg
			sudo chmod a+r /etc/apt/keyrings/docker.gpg

			echo "deb [signed-by=/etc/apt/keyrings/docker.gpg] https://download.docker.com/linux/$(lsb_release -si | tr '[:upper:]' '[:lower:]') $(lsb_release -cs) stable" | sudo tee /etc/apt/sources.list.d/docker.list
			sudo apt-get update

REFER : https://github.com/kubermatic/kubeone/blob/225825f44bf38f4c5eca33c76343aed9319413ca/pkg/scripts/render.go#L55.

And remove /etc/apt/sources.list.d/docker.sources and /etc/apt/keyrings/docker.asc: %w`, err)
	}

	packages := []string{"socat", "conntrack", "pigz"}
	for _, p := range packages {
		if _, _, _, err := connection.Exec(fmt.Sprintf("command -v %s >/dev/null 2>&1", p)); err != nil {
			return fmt.Errorf(
				"required package %q is missing. Install it with : apt-get install -y %s",
				p, strings.Join(packages, " "),
			)
		}
	}
	return nil
}

// validNodeGroupLabelDomains lists the label-key prefixes ClusterAPI allows
// to be propagated from MachinePool to Node.
// REFER : https://cluster-api.sigs.k8s.io/developer/architecture/controllers/metadata-propagation#machine.
var validNodeGroupLabelDomains = []string{
	"node.cluster.x-k8s.io/",
	"node-role.kubernetes.io/",
	"node-restriction.kubernetes.io/",
}

// validateLabelsAndTaints validates node-group labels and taints.
func validateLabelsAndTaints(
	nodeGroupName string,
	labels map[string]string,
	taints []*config.Taint,
) error {
	if err := labelsPkg.Validate(labels); err != nil {
		return fmt.Errorf(
			"MachinePool labels validation failed for node-group %q: %w",
			nodeGroupName, err,
		)
	}

	for key := range labels {
		isValid := false
		for _, prefix := range validNodeGroupLabelDomains {
			if strings.HasPrefix(key, prefix) {
				isValid = true
				break
			}
		}
		if !isValid {
			return fmt.Errorf(
				"NodeGroup label key %q should belong to one of these domains: %v",
				key, validNodeGroupLabelDomains,
			)
		}
	}

	taintsAsKVPairs := map[string]string{}
	for _, taint := range taints {
		taintsAsKVPairs[taint.Key] = fmt.Sprintf("%s:%s", taint.Value, taint.Effect)
	}
	if err := labelsPkg.ValidateTaints(taintsAsKVPairs); err != nil {
		return fmt.Errorf(
			"NodeGroup taints validation failed for node-group %q: %w",
			nodeGroupName, err,
		)
	}
	return nil
}

func validateKubePrometheusVersion(ctx context.Context, kubePrometheusVersion, k8sVersion string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !strings.HasPrefix(kubePrometheusVersion, "v") {
		return errors.New("KubePrometheus version must start with 'v' (for e.g.: v0.15.0)")
	}

	parsedKubePrometheusVersion, err := version.ParseGeneric(kubePrometheusVersion)
	if err != nil {
		return fmt.Errorf("failed parsing KubePrometheus semantic version: %w", err)
	}

	parsedK8sVersion, err := version.ParseGeneric(k8sVersion)
	if err != nil {
		return fmt.Errorf("failed parsing Kubernetes semantic version: %w", err)
	}

	k8sMajorMinorVersion := fmt.Sprintf("v%d.%d", parsedK8sVersion.Major(), parsedK8sVersion.Minor())
	compatibleKubePrometheusVersions, ok := constants.KubernetesKubePrometheusVersionCompatibilityMatrix[k8sMajorMinorVersion]
	if !ok {
		return fmt.Errorf(
			"unsupported Kubernetes version %s for KubePrometheus compatibility matrix",
			k8sMajorMinorVersion,
		)
	}

	var sentinelErr error
	supported := slices.ContainsFunc(
		compatibleKubePrometheusVersions,
		func(compatibleVersion string) bool {
			if sentinelErr != nil {
				return false
			}
			parsedCompatibleVersion, err := version.ParseGeneric(compatibleVersion)
			if err != nil {
				sentinelErr = fmt.Errorf(
					"failed parsing KubePrometheus semantic version %q from compatibility matrix: %w",
					compatibleVersion, err,
				)
				return false
			}
			return parsedCompatibleVersion.Major() == parsedKubePrometheusVersion.Major() &&
				parsedCompatibleVersion.Minor() == parsedKubePrometheusVersion.Minor()
		},
	)
	if sentinelErr != nil {
		return sentinelErr
	}
	if !supported {
		return errors.New(`KubePrometheus and K8s versions aren't officially compatible. See:
    https://github.com/prometheus-operator/kube-prometheus?tab=readme-ov-file#compatibility`)
	}
	return nil
}

// validateKnownHostsEntries returns an error describing the first invalid
// entry, or nil if every entry parses as a valid SSH known_hosts line.
// One entry = one line; multi-line block scalars are rejected so the user
// splits them into separate slice elements (otherwise ParseKnownHosts would
// only check the first line and silently pass garbage after it).
func validateKnownHostsEntries(ctx context.Context, entries []string) error {
	for i, entry := range entries {
		trimmed := strings.TrimSpace(entry)
		if trimmed == "" {
			return fmt.Errorf("git.knownHosts entry %d is empty", i)
		}
		if strings.Contains(trimmed, "\n") {
			return fmt.Errorf(
				"git.knownHosts entry %d contains multiple lines — "+
					"split each host into its own list element",
				i,
			)
		}
		if _, _, _, _, _, err := ssh.ParseKnownHosts([]byte(trimmed + "\n")); err != nil {
			return fmt.Errorf("git.knownHosts entry %d (%q) is invalid: %w", i, trimmed, err)
		}
		slog.DebugContext(
			ctx, "git.knownHosts entry validated",
			slog.Int("index", i),
			slog.String("entry", trimmed),
		)
	}
	return nil
}

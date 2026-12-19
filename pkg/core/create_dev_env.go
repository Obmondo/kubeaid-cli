// Copyright 2025 Obmondo
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"slices"
	"strings"

	"github.com/go-git/go-git/v5/plumbing/transport"
	"golang.org/x/crypto/ssh/agent"

	"github.com/Obmondo/clusteraid/pkg/cloud/aws"
	"github.com/Obmondo/clusteraid/pkg/config"
	"github.com/Obmondo/clusteraid/pkg/constants"
	"github.com/Obmondo/clusteraid/pkg/globals"
	"github.com/Obmondo/clusteraid/pkg/utils"
	"github.com/Obmondo/clusteraid/pkg/utils/assert"
	gitUtils "github.com/Obmondo/clusteraid/pkg/utils/git"
	"github.com/Obmondo/clusteraid/pkg/utils/githubapp"
	"github.com/Obmondo/clusteraid/pkg/utils/kubernetes"
	"github.com/Obmondo/clusteraid/pkg/utils/kubernetes/k0s"
	"github.com/Obmondo/clusteraid/pkg/utils/kubernetes/k3d"
	"github.com/Obmondo/clusteraid/pkg/utils/progress"
	"github.com/Obmondo/clusteraid/pkg/utils/ui"
)

type CreateDevEnvArgs struct {
	ManagementClusterName string

	SkipMonitoringSetup,
	SkipPRWorkflow,

	IsPartOfDisasterRecovery bool

	// GitAccessChecked is set by BootstrapCluster, which checks the keys before it creates anything.
	GitAccessChecked bool

	// ClosingPanelFollows is set by BootstrapCluster when it ends with the
	// next-steps panel, which covers how to reach ArgoCD. Left false by
	// 'devenv create', which has no such panel.
	ClosingPanelFollows bool
}

func CreateDevEnv(ctx context.Context, args *CreateDevEnvArgs) {
	bar := progress.FromCtx(ctx)

	// Fail fast when Docker is missing : the K3D management cluster needs the daemon, and so
	// does the containerized KubePrometheus build. Only Bare Metal and Local k0s, with monitoring
	// setup skipped, go Docker-free.
	if needsDocker(globals.CloudProviderName, args.SkipMonitoringSetup) {
		message := "Docker is required for cluster bootstrap"
		if config.LocalK0sEnabled() {
			message = "Docker builds kube-prometheus: install Docker, or bootstrap with --" + constants.FlagNameSkipMonitoringSetup
		}
		assert.AssertErrNil(ctx, utils.EnsureDockerDaemonReachable(ctx), message)
	}
	if needsK3s(globals.CloudProviderName) {
		err := utils.EnsureDockerCanRunK3s(ctx)
		assert.AssertErrNil(ctx, err, "Docker can't run the K3D cluster")
	}

	gitAuthMethod := gitUtils.GetGitAuthMethod(ctx)
	if !args.GitAccessChecked {
		checkGitAccess(ctx)
	}

	// Any cloud specific tasks.
	switch globals.CloudProviderName {
	case constants.CloudProviderAWS:
		err := aws.SetAWSSpecificEnvs(ctx)
		assert.AssertErrNil(ctx, err, "Failed setting AWS specific environment variables")

		err = aws.CreateIAMCloudFormationStack(ctx)
		assert.AssertErrNil(ctx, err, "Failed creating IAM CloudFormation stack")
	}

	// Ensure that the KubeAid Config repo is cloned locally.
	_ = gitUtils.CloneRepo(ctx, config.ParsedGeneralConfig.Forks.KubeaidConfigFork.URL, gitAuthMethod)
	bar.Substep("Cloned kubeaid-config repo")

	// When using the Bare Metal provider, no management cluster is needed.
	// We just need to create the KubeOne config file.
	if globals.CloudProviderName == constants.CloudProviderBareMetal {
		SetupKubeAidConfig(ctx, SetupKubeAidConfigArgs{
			CreateDevEnvArgs: args,
			GitAuthMethod:    gitAuthMethod,
		})

		return
	}

	// Set KUBECONFIG env and create the K3D management cluster.
	managementClusterKubeconfigPath, err := kubernetes.GetManagementClusterKubeconfigPath(ctx)
	assert.AssertErrNil(ctx, err, "Failed getting management cluster kubeconfig path")
	utils.MustSetEnv(constants.EnvNameKubeconfig, managementClusterKubeconfigPath)

	// Ensure that the K3D management cluster is created. For the Local
	// provider, this is the user's cluster. It keeps the management name
	// and paths, so existing clusters keep working. Local k0s installs
	// k0s on this machine instead, its kubeconfig on the same path.
	if config.LocalK0sEnabled() {
		warnAboutK3DCluster(ctx, resolveManagementClusterName(args.ManagementClusterName))
		k0sVersion, err := k0s.Release(ctx)
		assert.AssertErrNil(ctx, err, "No k0s release for cluster.k8sVersion")
		err = applyLocalK0sFn(ctx, k0sVersion)
		assert.AssertErrNil(ctx, err, "Failed installing k0s on this machine")
	} else {
		if globals.CloudProviderName == constants.CloudProviderLocal && k0sInstalledFn() {
			printWarning(ctx, "k0s still runs on this machine, unused by this K3D cluster",
				"Delete it if you don't need it: "+ui.Command("sudo k0s reset")+", then reboot")
		}
		clusterName := resolveManagementClusterName(args.ManagementClusterName)
		err = k3d.CreateK3DCluster(ctx, clusterName)
		assert.AssertErrNil(ctx, err, "Failed creating K3D cluster")
	}

	managementClusterClient, err := kubernetes.CreateKubernetesClient(ctx, managementClusterKubeconfigPath)
	assert.AssertErrNil(ctx, err, "Failed constructing Kubernetes cluster client")

	// Setup the management cluster. SetupCluster emits its own
	// substeps (Sealed Secrets install, kubeaid-config render +
	// PR-merge confirmation, ArgoCD install, per-app sync) so this
	// outer block doesn't need a single rolled-up "Installed
	// ArgoCD + sealed-secrets" trailer — the granular substeps tell
	// the operator exactly which long-running step is in flight.
	SetupCluster(ctx, SetupClusterArgs{
		CreateDevEnvArgs: args,
		ClusterType:      constants.ClusterTypeManagement,
		ClusterClient:    managementClusterClient,
		GitAuthMethod:    gitAuthMethod,
	})
}

// warnAboutK3DCluster says when the K3D cluster K3D would use for this config runs : with k0s, the
// kubeconfig path it had is k0s's, and 'cluster delete' removes k0s only.
func warnAboutK3DCluster(ctx context.Context, name string) {
	// Without Docker, there's no K3D cluster.
	if exists, err := k3dClusterExistsFn(ctx, name); err != nil || !exists {
		return
	}
	printWarning(ctx, "K3D cluster "+name+" still runs, unused by this k0s cluster",
		"Delete it if you don't need it: "+ui.Command("k3d cluster delete "+name))
}

// printWarning prints a warning under the current step, as config check does : only the glyph in
// the warning colour, then a detail line, if any, indented.
func printWarning(ctx context.Context, headline, detail string) {
	bar := progress.FromCtx(ctx)
	bar.Println(os.Stderr, checkWarnStyle.Render("  ⚠ ")+headline)
	if detail != "" {
		bar.Println(os.Stderr, "    "+detail)
	}
}

// resolveManagementClusterName returns the name to use for the local k3d bootstrap cluster.
//
// When the operator supplies --management-cluster-name explicitly, that value is used unchanged.
// When the flag is omitted (empty string), the name is derived from the target cluster name in
// general.yaml, scoping the k3d cluster to this bootstrap target. This prevents a second run —
// or a bootstrap of a different target cluster — from silently reusing a stale k3d cluster
// carrying the previous run's Cluster API state, Sealed Secrets keys, and ArgoCD registrations.
func resolveManagementClusterName(explicit string) string {
	if explicit != "" {
		return explicit
	}
	return fmt.Sprintf("%s%s",
		constants.ManagementClusterNamePrefix,
		config.ParsedGeneralConfig.Cluster.Name,
	)
}

// checkGitAccess stops the run when ArgoCD can't read kubeaid-config or clusteraid can't push to it.
func checkGitAccess(ctx context.Context) transport.AuthMethod {
	gitAuthMethod := gitUtils.GetGitAuthMethod(ctx)
	checkArgoCDDeployKey(ctx)
	checkPushAccess(ctx, gitAuthMethod)
	return gitAuthMethod
}

// Without this check, a missing deploy key shows up only after the PR is merged, as an ArgoCD sync that never finishes.
// On GitHub, a key the server refuses is added, and a key that can push is made read-only. config check
// runs the same checks, but changes nothing.
func checkArgoCDDeployKey(ctx context.Context) {
	repoURL := config.ParsedGeneralConfig.Forks.KubeaidConfigFork.URL
	deployKey := &config.ParsedGeneralConfig.Cluster.ArgoCD.DeployKeys.KubeaidConfig
	auth, err := argoCDDeployKeyReadAccess(ctx)
	if keyRefused(err) && addKeyOnGitHub(ctx, repoURL, deployKey, "argocd", true) {
		auth, err = argoCDDeployKeyReadAccess(ctx)
	}
	assertAccess(ctx, err, slog.String("deploy-key", deployKey.PrivateKeyFilePath))
	bar := progress.FromCtx(ctx)
	bar.Substep("ArgoCD's deploy key can read kubeaid-config")

	// The key is sealed into the cluster, so one that can push gives the cluster write access to its own
	// GitOps repo. When clusteraid pushes with the same key, making it read-only would stop those pushes.
	if gitUtils.CheckCanPush(ctx, repoURL, auth) != nil {
		return
	}
	switch {
	case argoCDKeyIsPushKey(deployKey):
		printWarning(ctx, "ArgoCD's deploy key is also clusteraid's push key, so it stays writable",
			"The cluster stores this key and can write to kubeaid-config: use a separate push key.")
	case !makeReadOnlyOnGitHub(ctx, repoURL, deployKey):
		printWarning(ctx, "ArgoCD's deploy key can push to kubeaid-config",
			"The cluster stores this key: make it read-only in the repo's deploy key settings.")
	}
}

// argoCDKeyIsPushKey is true when clusteraid pushes with ArgoCD's key: the push key file is the same
// key, or pushes go through the SSH agent and it holds that key.
func argoCDKeyIsPushKey(deployKey *config.SSHKeyPairConfig) bool {
	argoCD := githubapp.KeyBlob(strings.TrimSpace(deployKey.PublicKey))
	gitConfig := config.ParsedGeneralConfig.Git
	if gitUtils.UsesSSHAgent(gitConfig) {
		return slices.ContainsFunc(agentPublicKeysFn(), func(key string) bool { return githubapp.KeyBlob(key) == argoCD })
	}
	return gitConfig.SSHKeyPairConfig != nil && githubapp.KeyBlob(strings.TrimSpace(gitConfig.PublicKey)) == argoCD
}

// agentPublicKeysFn lists the SSH agent's keys as authorized_keys lines. Tests replace it.
var agentPublicKeysFn = func() []string {
	conn, err := net.Dial("unix", os.Getenv(constants.EnvNameSSHAuthSock))
	if err != nil {
		return nil
	}
	defer func() { _ = conn.Close() }()
	keys, err := agent.NewClient(conn).List()
	if err != nil {
		return nil
	}
	lines := make([]string, 0, len(keys))
	for _, key := range keys {
		lines = append(lines, key.String())
	}
	return lines
}

// argoCDDeployKeyReadAccess returns ArgoCD's key, or an error saying what to do when it can't read kubeaid-config.
func argoCDDeployKeyReadAccess(ctx context.Context) (transport.AuthMethod, error) {
	repoURL := config.ParsedGeneralConfig.Forks.KubeaidConfigFork.URL
	deployKey := &config.ParsedGeneralConfig.Cluster.ArgoCD.DeployKeys.KubeaidConfig
	keyAdvice := "Add its public key to the repo as a deploy key, with write access off, then run this again: " +
		strings.TrimSpace(deployKey.PublicKey)

	auth, err := gitUtils.DeployKeyAuth(deployKey)
	if err == nil {
		err = gitUtils.CheckCanRead(ctx, repoURL, auth)
	}
	if err != nil {
		return nil, &accessError{
			message: "ArgoCD's deploy key can't read " + repoURL + ". " + explainAccessError(err, keyAdvice),
			err:     err,
		}
	}
	return auth, nil
}

// argoCDDeployKeyAccess is argoCDDeployKeyReadAccess for config check, which also
// reports whether the key can push: it's sealed into the cluster, so one that can
// push gives the cluster write access to its own GitOps repo.
func argoCDDeployKeyAccess(ctx context.Context) (canPush bool, err error) {
	auth, err := argoCDDeployKeyReadAccess(ctx)
	if err != nil {
		return false, err
	}
	return gitUtils.CheckCanPush(ctx, config.ParsedGeneralConfig.Forks.KubeaidConfigFork.URL, auth) == nil, nil
}

func argoCDKeyCanPushWarning() string {
	return "ArgoCD's deploy key can push to " + config.ParsedGeneralConfig.Forks.KubeaidConfigFork.URL +
		". It goes into the cluster, so turn its write access off in the repo's deploy key settings."
}

func checkPushAccess(ctx context.Context, gitAuthMethod transport.AuthMethod) {
	repoURL := config.ParsedGeneralConfig.Forks.KubeaidConfigFork.URL
	gitConfig := config.ParsedGeneralConfig.Git
	err := pushKeyAccess(ctx, gitAuthMethod)
	// An agent key may be on the operator's account already, and GitHub won't take it twice.
	// UsesSSHAgent first: SSHKeyPairConfig is nil when general.yaml's git block has neither key field.
	if keyRefused(err) && !gitUtils.UsesSSHAgent(gitConfig) &&
		addKeyOnGitHub(ctx, repoURL, gitConfig.SSHKeyPairConfig, "push", false) {
		err = pushKeyAccess(ctx, gitAuthMethod)
	}
	assertAccess(ctx, err)
	progress.FromCtx(ctx).Substep("clusteraid can push to kubeaid-config")
}

// pushKeyAccess returns an error saying what to do when clusteraid can't push to kubeaid-config.
func pushKeyAccess(ctx context.Context, gitAuthMethod transport.AuthMethod) error {
	repoURL := config.ParsedGeneralConfig.Forks.KubeaidConfigFork.URL
	gitConfig := config.ParsedGeneralConfig.Git

	message := "clusteraid can't push to " + repoURL + " with your SSH agent's keys. "
	keyAdvice := "Check one of them is on the repo or your account, with ssh -T, or use a push key file."
	if gitConfig.SSHKeyPairConfig != nil && !gitConfig.UseSSHAgent {
		message = "clusteraid can't push to " + repoURL + " with " + gitConfig.PrivateKeyFilePath + ". "
		keyAdvice = "Add its public key to the repo as a deploy key, with write access on, then run this again: " +
			strings.TrimSpace(gitConfig.PublicKey)
	}
	if err := gitUtils.CheckCanPush(ctx, repoURL, gitAuthMethod); err != nil {
		return &accessError{message: message + explainAccessError(err, keyAdvice), err: err}
	}
	return nil
}

// accessError reads as the advice, and keeps git's own error for the log and errors.Is.
type accessError struct {
	message string
	err     error
}

func (e *accessError) Error() string { return e.message }
func (e *accessError) Unwrap() error { return e.err }

// assertAccess stops the run on an access error, logging the advice as the message and git's error beside it.
func assertAccess(ctx context.Context, err error, attributes ...any) {
	var accessErr *accessError
	if errors.As(err, &accessErr) {
		assert.AssertErrNil(ctx, accessErr.err, accessErr.message, attributes...)
	}
	assert.AssertErrNil(ctx, err, "Failed checking access to kubeaid-config", attributes...)
}

// makeReadOnlyOnGitHub replaces ArgoCD's deploy key with a read-only copy on GitHub. It's false when
// it couldn't, for example when the key is on the operator's account rather than the repo.
func makeReadOnlyOnGitHub(ctx context.Context, repoURL string, deployKey *config.SSHKeyPairConfig) bool {
	if !githubapp.Enabled(repoURL) {
		return false
	}
	title := config.DeployKeyTitle(deployKey.PrivateKeyFilePath, config.ParsedGeneralConfig.Cluster.Name, "argocd")
	result, err := githubapp.EnsureDeployKey(ctx, repoURL, title, strings.TrimSpace(deployKey.PublicKey), true)
	if err != nil {
		slog.WarnContext(ctx, "Couldn't make ArgoCD's deploy key read-only on GitHub", slog.Any("error", err))
		// GitHub may have deleted the writable key and then refused the read-only one: stop if it's gone.
		_, readErr := argoCDDeployKeyReadAccess(ctx)
		assertAccess(ctx, readErr, slog.String("deploy-key", deployKey.PrivateKeyFilePath))
		return false
	}
	if result != githubapp.KeyReplaced {
		return false
	}
	progress.FromCtx(ctx).Substep("Made ArgoCD's deploy key " + title + " read-only on GitHub")
	return true
}

// keyRefused tells a key the server refused from errors a new deploy key can't fix: an unknown host
// key or no network. Same order of checks as explainAccessError.
func keyRefused(err error) bool {
	if err == nil {
		return false
	}
	// An access error reads as advice: the cause is git's own error inside it.
	var accessErr *accessError
	if errors.As(err, &accessErr) {
		err = accessErr.err
	}
	message := strings.ToLower(err.Error())
	var networkErr net.Error
	switch {
	case strings.Contains(message, "knownhosts"), strings.Contains(message, "host key"):
		return false
	case strings.Contains(message, "unable to authenticate"):
		return true
	case errors.As(err, &networkErr), strings.Contains(message, "ssh: handshake failed"):
		return false
	default:
		return true
	}
}

// addKeyOnGitHub adds the key to the repo through the clusteraid GitHub App. It's false when the
// repo isn't on github.com, the build has no app, or GitHub said no, and the caller then gives the
// manual steps as before.
func addKeyOnGitHub(ctx context.Context, repoURL string, key *config.SSHKeyPairConfig, use string, readOnly bool) bool {
	title := config.DeployKeyTitle(key.PrivateKeyFilePath, config.ParsedGeneralConfig.Cluster.Name, use)
	result, err := githubapp.EnsureDeployKey(ctx, repoURL, title, strings.TrimSpace(key.PublicKey), readOnly)
	switch {
	case err == nil && result == githubapp.KeyReplaced:
		progress.FromCtx(ctx).Substep("Fixed the access of deploy key " + title + " on GitHub")
		return true
	case err == nil && result == githubapp.KeyAdded:
		progress.FromCtx(ctx).Substep("Added deploy key " + title + " on GitHub")
		return true
	// The key is on the repo already, so a new check would fail the same way.
	case err == nil, errors.Is(err, githubapp.ErrNotGitHub), errors.Is(err, githubapp.ErrNotConfigured),
		errors.Is(err, githubapp.ErrNoLogin):
	default:
		slog.WarnContext(ctx, "Couldn't add the deploy key on GitHub", slog.String("key", title), slog.Any("error", err))
		bar := progress.FromCtx(ctx)
		bar.Pause()
		fmt.Fprintln(os.Stderr, ui.Warning("  ⚠ "+err.Error()))
		bar.Resume()
	}
	return false
}

// explainAccessError tells a refused key apart from a wrong URL, an unknown host key or a network problem.
func explainAccessError(err error, keyAdvice string) string {
	if err == nil {
		return ""
	}
	message := strings.ToLower(err.Error())
	var networkErr net.Error
	switch {
	case errors.Is(err, transport.ErrRepositoryNotFound):
		return "The server says the repo doesn't exist. Check forkURLs.kubeaidConfig.url. " +
			"GitHub says this too when the key belongs to another repo. " + keyAdvice
	case errors.Is(err, transport.ErrAuthenticationRequired),
		errors.Is(err, transport.ErrAuthorizationFailed),
		strings.Contains(message, "unable to authenticate"),
		strings.Contains(message, "read only"),
		strings.Contains(message, "permission denied"):
		return keyAdvice
	case strings.Contains(message, "knownhosts"), strings.Contains(message, "host key"):
		return "The server's host key isn't in git.knownHosts, or doesn't match it. Add it with ssh-keyscan <host>."
	case errors.As(err, &networkErr), strings.Contains(message, "ssh: handshake failed"):
		return "clusteraid couldn't reach the Git server. Check your network and the host in forkURLs.kubeaidConfig.url."
	case strings.Contains(message, "unexpected eof"):
		return "The server closed the connection, which usually means it refused the key. " + keyAdvice
	default:
		// The server answered no. Gitea's answer reads "invalid pkt-len found", GitLab's "unknown error: ...".
		return "The server refused the key, or has no repo at forkURLs.kubeaidConfig.url. " + keyAdvice
	}
}

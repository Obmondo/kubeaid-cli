// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

// Package k0s writes the k0sctl config of a Local k0s cluster, the one k0sctl installs on the
// machine clusteraid runs on, and the kubeconfigs to reach it.
package k0s

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/k0sproject/k0sctl/pkg/apis/k0sctl.k0sproject.io/v1beta1"
	"golang.org/x/term"
	"gopkg.in/yaml.v2"
	"k8s.io/apimachinery/pkg/util/version"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/Obmondo/clusteraid/pkg/config"
	"github.com/Obmondo/clusteraid/pkg/constants"
	"github.com/Obmondo/clusteraid/pkg/utils"
	"github.com/Obmondo/clusteraid/pkg/utils/progress"
	templateUtils "github.com/Obmondo/clusteraid/pkg/utils/templates"
)

//go:embed templates/*
var templates embed.FS

const templateNameK0sctlConfig = "templates/k0sctl.yaml.tmpl"

// APIAddress is where this machine reaches the k0s API. k0s serves it on every interface.
const APIAddress = "https://127.0.0.1:6443"

type k0sctlConfigValues struct {
	Name, Version, LANAddress string

	// Set only when this machine's addresses are inside k0s's default CIDRs.
	ServiceCIDR, PodCIDR string
}

// k0s's default service and pod CIDRs come first. When this machine's addresses are inside one,
// the kubelet's serving certificate is never approved, and logs, exec and port-forward fail : the
// next free one is used instead.
var (
	serviceCIDRs = []string{"10.96.0.0/12", "172.31.0.0/16", "192.168.252.0/22"}
	podCIDRs     = []string{"10.244.0.0/16", "172.30.0.0/16", "192.168.248.0/22"}
)

// hostNetworksFn returns the networks of this machine's addresses. Tests replace it.
var hostNetworksFn = func() ([]*net.IPNet, error) {
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	var networks []*net.IPNet
	for _, address := range addresses {
		if network, ok := address.(*net.IPNet); ok && !network.IP.IsLoopback() {
			networks = append(networks, network)
		}
	}
	return networks, nil
}

// freeCIDR returns the first of candidates that overlaps none of networks, or "" for the first,
// k0s's default.
func freeCIDR(candidates []string, networks []*net.IPNet) (string, error) {
	for i, candidate := range candidates {
		_, cidr, err := net.ParseCIDR(candidate)
		if err != nil {
			return "", err
		}
		if !slices.ContainsFunc(networks, func(network *net.IPNet) bool {
			return cidr.Contains(network.IP) || network.Contains(cidr.IP)
		}) {
			if i == 0 {
				return "", nil
			}
			return candidate, nil
		}
	}
	return "", fmt.Errorf("this machine's addresses overlap all of %s: k0s needs one of them free", strings.Join(candidates, ", "))
}

// releaseURL is where k0s publishes its releases. Tests replace it.
var releaseURL = "https://github.com/k0sproject/k0s/releases/tag/"

// Release returns the k0s version for cluster.k8sVersion: its newest k0s build, as k0s rebuilds a
// patch as +k0s.1, +k0s.2 for fixes of its own. k0s releases every Kubernetes patch, a few days
// after upstream : a patch it hasn't released yet is an error naming it. Config validation already
// refused a .0, which k0s doesn't release. When GitHub can't
// be reached, k0sctl's download says what's wrong.
func Release(ctx context.Context) (string, error) {
	k8sVersion := config.ParsedGeneralConfig.Cluster.K8sVersion
	k0sVersion := k8sVersion + "+k0s.0"

	found, err := released(ctx, k0sVersion)
	if err != nil {
		slog.WarnContext(ctx, "Couldn't check that k0s has released the Kubernetes version",
			slog.String("k0sVersion", k0sVersion), slog.Any("err", err))
		return k0sVersion, nil
	}
	if !found {
		return "", fmt.Errorf("k0s hasn't released %s yet: it releases each Kubernetes patch a few days after "+
			"upstream. Set cluster.k8sVersion to an earlier patch", k0sVersion)
	}

	for build := 1; ; build++ {
		next := fmt.Sprintf("%s+k0s.%d", k8sVersion, build)
		if found, err := released(ctx, next); err != nil || !found {
			return k0sVersion, nil
		}
		k0sVersion = next
	}
}

// NewestReleasedPatch returns k8sVersion when k0s has released it, else the newest patch of its
// minor version k0s has. When GitHub can't be reached, or k0s has none, it returns k8sVersion.
func NewestReleasedPatch(ctx context.Context, k8sVersion string) string {
	parsed, err := version.ParseSemantic(k8sVersion)
	if err != nil {
		return k8sVersion
	}
	for patch := parsed.Patch(); patch >= 1; patch-- {
		candidate := fmt.Sprintf("v%d.%d.%d", parsed.Major(), parsed.Minor(), patch)
		found, err := released(ctx, candidate+"+k0s.0")
		if err != nil {
			return k8sVersion
		}
		if found {
			return candidate
		}
	}
	return k8sVersion
}

// released reports whether k0s has released k0sVersion, from its release page on GitHub.
func released(ctx context.Context, k0sVersion string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodHead, releaseURL+k0sVersion, http.NoBody)
	if err != nil {
		return false, err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return false, err
	}
	_ = response.Body.Close()
	switch {
	case response.StatusCode == http.StatusNotFound:
		return false, nil
	case response.StatusCode < http.StatusBadRequest:
		return true, nil
	}
	return false, fmt.Errorf("GitHub answered %s", response.Status)
}

// WriteConfig writes the k0sctl config that installs k0s k0sVersion on this machine, then reads
// it back the way k0sctl does. installed says k0s is on this machine already.
func WriteConfig(ctx context.Context, k0sVersion string, installed bool) (*v1beta1.Cluster, error) {
	values := k0sctlConfigValues{
		Name:       config.ParsedGeneralConfig.Cluster.Name,
		Version:    k0sVersion,
		LANAddress: config.ParsedGeneralConfig.Cloud.Local.LANAddress,
	}
	if err := pickCIDRs(&values, installed); err != nil {
		return nil, err
	}
	content := templateUtils.ParseAndExecuteTemplate(ctx, &templates, templateNameK0sctlConfig, values)

	path := constants.OutputPathLocalK0sctlConfig
	if err := utils.CreateIntermediateDirsForFile(path); err != nil {
		return nil, fmt.Errorf("creating intermediate dirs for k0sctl config: %w", err)
	}
	if err := os.WriteFile(path, content, 0o600); err != nil {
		return nil, fmt.Errorf("writing k0sctl config to %s: %w", path, err)
	}
	return parseConfig(content, path)
}

// pickCIDRs sets the CIDRs of a new install. An installed cluster can't change them, and its own
// pod network is on this machine by then : it keeps the ones its k0sctl config has. A k0sctl
// config left from a cluster that's gone, or an install that failed before k0s was on the machine,
// doesn't count : the machine may have joined a network inside its CIDRs since.
func pickCIDRs(values *k0sctlConfigValues, installed bool) error {
	if installed {
		previous, err := ReadConfig()
		if err != nil {
			return err
		}
		if previous != nil {
			values.ServiceCIDR, _ = previous.Spec.K0s.Config.Dig("spec", "network", "serviceCIDR").(string)
			values.PodCIDR, _ = previous.Spec.K0s.Config.Dig("spec", "network", "podCIDR").(string)
			return nil
		}
	}

	networks, err := hostNetworksFn()
	if err != nil {
		return fmt.Errorf("listing this machine's addresses: %w", err)
	}
	if values.ServiceCIDR, err = freeCIDR(serviceCIDRs, networks); err != nil {
		return err
	}
	values.PodCIDR, err = freeCIDR(podCIDRs, networks)
	return err
}

// ReadConfig reads the k0sctl config a bootstrap wrote, or returns nil when there's none.
func ReadConfig() (*v1beta1.Cluster, error) {
	path := constants.OutputPathLocalK0sctlConfig
	content, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading k0sctl config %s: %w", path, err)
	}
	return parseConfig(content, path)
}

func parseConfig(content []byte, path string) (*v1beta1.Cluster, error) {
	// k0sctl's types unmarshal with yaml.v2, which also sets their defaults.
	cluster := &v1beta1.Cluster{}
	if err := yaml.UnmarshalStrict(content, cluster); err != nil {
		return nil, fmt.Errorf("parsing k0sctl config %s: %w", path, err)
	}
	cluster.Origin = path
	if err := cluster.Resolve(filepath.Dir(path)); err != nil {
		return nil, fmt.Errorf("resolving k0sctl config %s: %w", path, err)
	}
	if err := cluster.Validate(); err != nil {
		return nil, fmt.Errorf("validating k0sctl config %s: %w", path, err)
	}
	return cluster, nil
}

// WriteKubeconfigs writes the admin kubeconfig k0sctl fetched, whose API address is APIAddress,
// for this machine, and with a LAN address, a copy for other machines.
func WriteKubeconfigs(kubeconfig []byte) error {
	kubeConfig, err := clientcmd.Load(kubeconfig)
	if err != nil {
		return fmt.Errorf("parsing k0s kubeconfig: %w", err)
	}

	hostPath := constants.OutputPathManagementClusterHostKubeconfig
	if err := utils.CreateIntermediateDirsForFile(hostPath); err != nil {
		return fmt.Errorf("creating intermediate dirs for k0s kubeconfig: %w", err)
	}
	if err := clientcmd.WriteToFile(*kubeConfig, hostPath); err != nil {
		return fmt.Errorf("writing k0s kubeconfig to %s: %w", hostPath, err)
	}

	lanPath := constants.OutputPathManagementClusterLANKubeconfig
	lanAddress := config.ParsedGeneralConfig.Cloud.Local.LANAddress
	if lanAddress == "" {
		if err := os.Remove(lanPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("removing old LAN kubeconfig: %w", err)
		}
		return nil
	}

	for _, cluster := range kubeConfig.Clusters {
		cluster.Server = "https://" + net.JoinHostPort(lanAddress, "6443")
	}
	if err := clientcmd.WriteToFile(*kubeConfig, lanPath); err != nil {
		return fmt.Errorf("writing LAN kubeconfig to %s: %w", lanPath, err)
	}
	return nil
}

// inotifyLimits are what containerd needs : with the usual default of 128 instances, a desktop
// with an IDE and Docker running has none left, and containerd starts without its CRI plugin, so
// the node never registers. kind asks for the same.
var inotifyLimits = []struct {
	key string
	min int
}{
	{"fs.inotify.max_user_instances", 8192},
	{"fs.inotify.max_user_watches", 524288},
}

// Where the kernel's settings and the ones applied at boot live. Tests replace them.
var (
	procSysDir     = "/proc/sys"
	SysctlConfPath = "/etc/sysctl.d/99-clusteraid-k0s.conf"
)

// inotifySettings returns key=value for every inotify limit, at the higher of its current value
// and what containerd needs, and whether any was below that. All of them, every time : the file
// it goes into is rewritten whole, and a limit raised on an earlier run must stay in it.
func inotifySettings() (settings []string, low bool, err error) {
	for _, limit := range inotifyLimits {
		path := filepath.Join(procSysDir, strings.ReplaceAll(limit.key, ".", "/"))
		content, err := os.ReadFile(path)
		if err != nil {
			return nil, false, fmt.Errorf("reading %s: %w", limit.key, err)
		}
		current, err := strconv.Atoi(strings.TrimSpace(string(content)))
		if err != nil {
			return nil, false, fmt.Errorf("parsing %s: %w", limit.key, err)
		}
		low = low || current < limit.min
		settings = append(settings, fmt.Sprintf("%s=%d", limit.key, max(current, limit.min)))
	}
	return settings, low, nil
}

// EnsureInotifyLimits raises the inotify limits containerd needs, now and at boot, and says
// whether it raised any.
func EnsureInotifyLimits(ctx context.Context) (bool, error) {
	settings, low, err := inotifySettings()
	if err != nil || !low {
		return false, err
	}
	if err := asRoot(ctx, "", append([]string{"sysctl", "-q", "-w"}, settings...)...); err != nil {
		return false, fmt.Errorf("raising the inotify limits containerd needs: %w", err)
	}
	conf := "# k0s's containerd runs out of inotify instances below these. Written by clusteraid.\n" +
		strings.Join(settings, "\n") + "\n"
	if err := asRoot(ctx, conf, "tee", SysctlConfPath); err != nil {
		return false, fmt.Errorf("writing %s: %w", SysctlConfPath, err)
	}
	return true, nil
}

// asRoot runs a command as root, with stdin as its input : directly as root, else with sudo,
// which EnsureSudo has asked for the password of.
func asRoot(ctx context.Context, stdin string, args ...string) error {
	if os.Geteuid() != 0 {
		args = append([]string{"sudo", "-n"}, args...)
	}
	command := exec.CommandContext(ctx, args[0], args[1:]...) //nolint:gosec // fixed commands
	command.Stdin = strings.NewReader(stdin)
	if output, err := command.CombinedOutput(); err != nil {
		return fmt.Errorf("%s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(output)))
	}
	return nil
}

// EnsureSudo lets k0sctl run its commands as root : k0sctl's sudo never asks for a password, so
// when one is needed, sudo asks for it now, on one line under the step. As root, there's nothing
// to do.
func EnsureSudo(ctx context.Context) error {
	if os.Geteuid() == 0 {
		return nil
	}
	if _, err := exec.LookPath("sudo"); err != nil {
		return errors.New("k0s installs as root, and this machine has no sudo: install sudo, or run clusteraid as root")
	}
	if exec.CommandContext(ctx, "sudo", "-n", "true").Run() == nil {
		return nil
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return errors.New("k0s installs as root, and sudo needs your password, but there's no terminal to ask on: " +
			"run clusteraid in a terminal, or let your user run sudo without a password")
	}

	bar := progress.FromCtx(ctx)
	bar.PauseForInput()
	defer bar.Resume()

	sudo := exec.CommandContext(ctx, "sudo", "-v", "-p", "  sudo password for %u, k0s installs as root: ")
	sudo.Stdin, sudo.Stdout, sudo.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := sudo.Run(); err != nil {
		return fmt.Errorf("sudo didn't take the password (%w): k0s installs as root", err)
	}
	return nil
}

// KeepSudo refreshes sudo's cached password every few minutes until ctx is done : k0sctl's sudo
// never asks, and a slow k0s download can outlast sudo's cache, usually 15 minutes. As root,
// there's nothing to do.
func KeepSudo(ctx context.Context) {
	if os.Geteuid() == 0 {
		return
	}
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(4 * time.Minute):
				_ = exec.CommandContext(ctx, "sudo", "-n", "-v").Run()
			}
		}
	}()
}

// k0sPorts are the ports k0s listens on : the API, k0s's join API, konnectivity, etcd and the
// kubelet.
var k0sPorts = []int{6443, 9443, 8132, 2380, 10250}

// CheckPortsFree says which port k0s needs is taken, often by another Kubernetes on this machine.
func CheckPortsFree() error {
	for _, port := range k0sPorts {
		listener, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
		if err != nil {
			return fmt.Errorf("port %d is taken, probably by another Kubernetes on this machine (k3s, microk8s, kind), "+
				"and k0s needs it: 'sudo ss -ltnp sport = :%d' shows what uses it. Stop that, or use local-k3d", port, port)
		}
		_ = listener.Close()
	}
	return nil
}

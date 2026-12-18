// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package prompt

import (
	"net"
	"strings"

	"github.com/charmbracelet/huh"

	"github.com/Obmondo/clusteraid/pkg/utils/ui"
)

const (
	localAPIAccessThisMachine = "this-machine"
	localAPIAccessLAN         = "lan"
)

type localPrompter struct{}

func newLocalProvider() *localPrompter {
	return &localPrompter{}
}

func (p *localPrompter) SummaryLines(cfg *PromptedConfig) []string {
	// k0s's API listens on every interface, like any Kubernetes node's : only the kubeconfigs differ.
	if isLocalK0s(cfg) {
		if cfg.LocalLANAddress == "" {
			return []string{"  API access:    port 6443 on every interface, kubeconfig for this machine"}
		}
		return []string{"  API access:    port 6443 on every interface, kubeconfigs for this machine and the LAN, at " + cfg.LocalLANAddress}
	}
	if cfg.LocalLANAddress == "" {
		return []string{"  API access:    only this machine"}
	}
	return []string{"  API access:    this machine and the LAN, at " + cfg.LocalLANAddress}
}

func (p *localPrompter) RunCredentialsForm(cfg *PromptedConfig, _ *autoDetectedConfig) error {
	// A copy, so Ctrl+C doesn't save the detected address as an answer.
	address := cfg.LocalLANAddress
	access := localAPIAccessLAN
	if address == "" {
		access = localAPIAccessThisMachine
		address = detectLANAddress()
	}

	docs := docsLink("setup/local-k3d.md#reach-the-cluster-from-your-lan")
	title := "Who should reach the cluster's API?"
	// k0s's API listens on every interface either way : the question is who gets a kubeconfig.
	if isLocalK0s(cfg) {
		docs = docsLink("setup/local-k0s.md#reach-the-cluster-from-your-lan")
		title = "Who gets a kubeconfig for the cluster?"
	}

	err := ui.NewForm(
		huh.NewGroup(
			huh.NewSelect[string]().
				Title(title).
				Options(
					huh.NewOption("Only this machine", localAPIAccessThisMachine),
					huh.NewOption("This machine and others on the LAN", localAPIAccessLAN),
				).
				Value(&access),
		).Description(docs),
		huh.NewGroup(
			huh.NewInput().
				Title("LAN address of this machine:").
				Description("The IPv4 address or hostname other machines reach this one on. Use a hostname or a "+
					"fixed IP: if the IP changes, other machines lose access. On a VPN, check this isn't the VPN's address.").
				Value(&address).
				Validate(IPv4OrHostname),
		).WithHideFunc(func() bool { return access != localAPIAccessLAN }),
	).Run()
	if err != nil {
		return err
	}

	if access != localAPIAccessLAN {
		cfg.LocalLANAddress = ""
		return nil
	}
	cfg.LocalLANAddress = strings.TrimSpace(address)
	return nil
}

// detectLANAddress prefills the LAN address question.
func detectLANAddress() string {
	interfaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	var candidates []interfaceAddrs
	for _, iface := range interfaces {
		addrs, err := iface.Addrs()
		if err == nil {
			candidates = append(candidates, interfaceAddrs{iface: iface, addrs: addrs})
		}
	}
	return pickLANAddress(defaultRouteIP(), candidates)
}

type interfaceAddrs struct {
	iface net.Interface
	addrs []net.Addr
}

// The default route's IP, unless a full-tunnel VPN owns it; else the first private IPv4 on Ethernet or Wi-Fi.
func pickLANAddress(defaultIP net.IP, candidates []interfaceAddrs) string {
	var fallback string
	for _, candidate := range candidates {
		if !isLANInterface(candidate.iface) {
			continue
		}
		for _, addr := range candidate.addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok || ipNet.IP.To4() == nil {
				continue
			}
			if ipNet.IP.Equal(defaultIP) {
				return defaultIP.String()
			}
			if fallback == "" && ipNet.IP.IsPrivate() {
				fallback = ipNet.IP.String()
			}
		}
	}
	return fallback
}

// Tunnels have no broadcast flag. Container and VM bridges do, so they're skipped by name.
func isLANInterface(iface net.Interface) bool {
	if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 || iface.Flags&net.FlagBroadcast == 0 {
		return false
	}
	for _, prefix := range []string{"docker", "br-", "veth", "virbr", "cni", "flannel", "vmnet", "vboxnet"} {
		if strings.HasPrefix(iface.Name, prefix) {
			return false
		}
	}
	return true
}

func defaultRouteIP() net.IP {
	// Dialing UDP sends nothing, it only picks the default route.
	conn, err := net.Dial("udp4", "192.0.2.1:9")
	if err != nil {
		return nil
	}
	defer func() { _ = conn.Close() }()

	addr, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok {
		return nil
	}
	return addr.IP
}

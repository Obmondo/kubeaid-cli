// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package prompt

import (
	"net"

	"github.com/charmbracelet/huh"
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
	if cfg.LocalLANAddress == "" {
		return []string{"  API access:    only this machine"}
	}
	return []string{"  API access:    this machine and the LAN, at " + cfg.LocalLANAddress}
}

func (p *localPrompter) RunCredentialsForm(cfg *PromptedConfig, _ *autoDetectedConfig) error {
	access := localAPIAccessThisMachine
	if cfg.LocalLANAddress != "" {
		access = localAPIAccessLAN
	} else {
		cfg.LocalLANAddress = detectLANAddress()
	}

	err := huh.NewForm(
		huh.NewGroup(
			huh.NewSelect[string]().
				Title("Who should reach the cluster's API?").
				Options(
					huh.NewOption("Only this machine", localAPIAccessThisMachine),
					huh.NewOption("This machine and others on the LAN", localAPIAccessLAN),
				).
				Value(&access),
		).Title("Local cluster access").Description("Step 3/4"),
		huh.NewGroup(
			huh.NewInput().
				Title("LAN address of this machine:").
				Description("The IPv4 address or hostname other machines reach this one on. "+
					"Use a hostname or a fixed IP: if the IP changes, the kubeconfig stops working.").
				Value(&cfg.LocalLANAddress).
				Validate(IPv4OrHostname),
		).WithHideFunc(func() bool { return access != localAPIAccessLAN }),
	).Run()
	if err != nil {
		return err
	}

	if access != localAPIAccessLAN {
		cfg.LocalLANAddress = ""
	}
	return nil
}

func detectLANAddress() string {
	// Dialing UDP sends nothing, it only picks the default route.
	conn, err := net.Dial("udp4", "192.0.2.1:9")
	if err != nil {
		return ""
	}
	defer func() { _ = conn.Close() }()

	addr, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok {
		return ""
	}
	return addr.IP.String()
}

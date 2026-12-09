// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package prompt

import (
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPickLANAddress(t *testing.T) {
	lan := net.FlagUp | net.FlagBroadcast
	ipNet := func(ip string) net.Addr { return &net.IPNet{IP: net.ParseIP(ip).To4(), Mask: net.CIDRMask(24, 32)} }
	wifi := interfaceAddrs{iface: net.Interface{Name: "wlp2s0", Flags: lan}, addrs: []net.Addr{ipNet("192.168.1.251")}}
	docker := interfaceAddrs{iface: net.Interface{Name: "docker0", Flags: lan}, addrs: []net.Addr{ipNet("172.17.0.1")}}
	// WireGuard, Tailscale and NetBird tunnels are point-to-point, without broadcast.
	tunnel := interfaceAddrs{iface: net.Interface{Name: "wt0", Flags: net.FlagUp | net.FlagPointToPoint}, addrs: []net.Addr{ipNet("100.64.0.5")}}

	assert.Equal(t, "192.168.1.251", pickLANAddress(net.ParseIP("192.168.1.251"), []interfaceAddrs{docker, wifi}))
	assert.Equal(t, "192.168.1.251", pickLANAddress(net.ParseIP("100.64.0.5"), []interfaceAddrs{tunnel, docker, wifi}),
		"a full-tunnel VPN owns the default route")
	assert.Empty(t, pickLANAddress(net.ParseIP("100.64.0.5"), []interfaceAddrs{tunnel, docker}))
}

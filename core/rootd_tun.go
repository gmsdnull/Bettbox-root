//go:build bettboxd

package main

import (
	"io"
	"net"
	"net/netip"

	C "github.com/metacubex/mihomo/constant"
	LC "github.com/metacubex/mihomo/listener/config"
	"github.com/metacubex/mihomo/listener/sing_tun"
	"github.com/metacubex/mihomo/tunnel"
)

const (
	rootTunDevice = "bbx0"
	rootTunMTU    = 9000
	// Addresses live in the fake-IP subnet Mihomo already reserves, so a
	// profile cannot steer the device address through its own DNS block.
	rootTunInet4 = "198.18.0.1/30"
	rootTunInet6 = "fdfe:dcba:9876::1/126"
)

// Capture addresses and routing stay owned by the module. MTU and the TUN
// engine may be changed only through the validated Root network settings API.
func rootTunOptions() LC.Tun {
	return LC.Tun{
		Enable:              true,
		Device:              rootTunDevice,
		Stack:               C.TunGvisor,
		MTU:                 rootTunMTU,
		AutoRoute:           false,
		AutoDetectInterface: false,
		StrictRoute:         false,
		Inet4Address:        []netip.Prefix{netip.MustParsePrefix(rootTunInet4)},
		Inet6Address:        []netip.Prefix{netip.MustParsePrefix(rootTunInet6)},
	}
}

func (d *rootDaemon) tunOptions() LC.Tun {
	options := rootTunOptions()
	if d.networkOptions.MTU != 0 {
		options.MTU = d.networkOptions.MTU
	}
	switch d.networkOptions.Stack {
	case "system":
		options.Stack = C.TunSystem
	case "mixed":
		options.Stack = C.TunMixed
	}
	return options
}

func (d *rootDaemon) openTun() (io.Closer, error) {
	if _, err := net.InterfaceByName(rootTunDevice); err == nil {
		return nil, rootError("network_conflict", "Bettbox TUN device name is already in use")
	}
	l, err := sing_tun.New(d.tunOptions(), newRootTransparentTunnel(d.rt.dnsContext, &d.rt.dns, tunnel.Tunnel))
	if err != nil {
		return nil, rootError("core_failed", "cannot create the Bettbox TUN device")
	}
	return l, nil
}

//go:build android && bettboxd

package main

import (
	"context"
	"net"
	"time"

	"github.com/metacubex/mihomo/component/dialer"
	"github.com/metacubex/mihomo/dns"
)

func rootStartSystemDNS(ctx context.Context, d *rootDaemon) {
	// System DNS clients use the default direct dialer. Set Root's bypass mark
	// before restore/provider hydration can issue DNS or open outbound sockets.
	dialer.DefaultRoutingMark.Store(rootBypassMark)
	rootStartSystemDNSWatcher(ctx, func(ctx context.Context) (rootSystemDNSSnapshot, error) {
		return rootSampleSystemDNS(ctx, rootReadPolicyCommand)
	}, func(snapshot rootSystemDNSSnapshot) {
		servers := make([]string, 0, len(snapshot.Servers))
		for _, address := range snapshot.Servers {
			servers = append(servers, net.JoinHostPort(address, "53"))
		}
		dns.UpdateSystemDNS(servers)
		d.signalNetworkRecovery()
	}, d.dnsRefresh, 15*time.Second)
}

//go:build android && bettboxd

package main

import (
	"context"
	"net"
	"time"

	"github.com/metacubex/mihomo/component/dialer"
	"github.com/metacubex/mihomo/dns"
)

func rootStartSystemDNS(ctx context.Context) {
	// System DNS clients use the default direct dialer. Set Root's bypass mark
	// before restore/provider hydration can issue DNS or open outbound sockets.
	dialer.DefaultRoutingMark.Store(rootBypassMark)
	rootStartSystemDNSWatcher(ctx, func(ctx context.Context) ([]string, error) {
		return rootSampleSystemDNS(ctx, rootReadPolicyCommand)
	}, func(addresses []string) {
		servers := make([]string, 0, len(addresses))
		for _, address := range addresses {
			servers = append(servers, net.JoinHostPort(address, "53"))
		}
		dns.UpdateSystemDNS(servers)
	}, 15*time.Second)
}

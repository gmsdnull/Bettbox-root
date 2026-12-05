//go:build bettboxd

package main

import (
	"log"

	"github.com/metacubex/mihomo/component/iface"
	"github.com/metacubex/mihomo/component/resolver"
	"github.com/metacubex/mihomo/tunnel"
)

// Run only under d.op, after configuration hydration. Clear ordinary DNS
// answers, including the process-wide system resolver, but retain Fake-IP maps
// because Android applications may still hold those addresses.
var rootRuntimeResetNetwork = func() {
	iface.FlushCache()
	handleCloseConnections()
	closeIdleOutbounds(tunnel.Proxies(), tunnel.Providers())
	for _, current := range []resolver.Resolver{resolver.DefaultResolver, resolver.SystemResolver} {
		if current != nil {
			current.ClearCache()
			current.ResetConnection()
		}
	}
}

// The DNS sampler publishes immutable clients, then queues work for the daemon
// operation loop; it must not read or mutate the active Mihomo configuration.
func (d *rootDaemon) signalNetworkRecovery() {
	d.networkRecovery.Add(1)
	select {
	case d.policy.wake <- struct{}{}:
	default:
	}
}

func (d *rootDaemon) refreshSystemDNS() {
	select {
	case d.dnsRefresh <- struct{}{}:
	default:
	}
}

func (d *rootDaemon) resetNetworkState(reason string) {
	generation := d.networkRecovery.Load()
	rootRuntimeResetNetwork()
	d.rt.networkGeneration = generation
	log.Printf("network recovery: %s", reason)
}

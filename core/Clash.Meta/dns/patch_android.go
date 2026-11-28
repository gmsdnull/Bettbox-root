//go:build android

package dns

import (
	"sync/atomic"

	"github.com/metacubex/mihomo/component/resolver"
)

type systemDNSClients struct{ clients []dnsClient }

// Published slices are immutable. Readers retain their snapshot while a new
// network's clients are constructed and atomically replace the current set.
var systemResolver atomic.Pointer[systemDNSClients]

func FlushCacheWithDefaultResolver() {
	resolver.ClearCache()
	resolver.ResetConnection()
}

func UpdateSystemDNS(addr []string) {
	if len(addr) == 0 {
		systemResolver.Store(nil)
		return
	}

	ns := make([]NameServer, 0, len(addr))
	for _, d := range addr {
		ns = append(ns, NameServer{Addr: d})
	}

	systemResolver.Store(&systemDNSClients{clients: transform(ns, nil)})
}

func (c *systemClient) getDnsClients() ([]dnsClient, error) {
	if snapshot := systemResolver.Load(); snapshot != nil {
		return snapshot.clients, nil
	}
	return nil, nil
}

func (c *systemClient) ResetConnection() {
	clients, _ := c.getDnsClients()
	for _, r := range clients {
		r.ResetConnection()
	}
}

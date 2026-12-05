package dns

import (
	"net"
	"testing"
	"time"
)

func TestResolverResetPolicyTransports(t *testing.T) {
	for _, kind := range []string{"domain policy", "proxy policy", "direct follows policy"} {
		t.Run(kind, func(t *testing.T) {
			policy := []Policy{{Domain: "+.resume.test", NameServers: []NameServer{{Net: "tls", Addr: "127.0.0.1:853"}}}}
			config := Config{Main: []NameServer{{Addr: "127.0.0.1:53"}}, Policy: policy}
			if kind == "proxy policy" {
				config.Policy = nil
				config.ProxyServer = []NameServer{{Addr: "127.0.0.1:54"}}
				config.ProxyServerPolicy = policy
			}
			if kind == "direct follows policy" {
				config.DirectServer = []NameServer{{Addr: "127.0.0.1:55"}}
				config.DirectFollowPolicy = true
			}
			resolvers := NewResolver(config)
			target := resolvers.Resolver
			if kind == "proxy policy" {
				target = resolvers.ProxyResolver
			} else if kind == "direct follows policy" {
				target = resolvers.DirectResolver
			}
			clients := target.policy[0].Match("wake.resume.test")
			if len(clients) != 1 {
				t.Fatalf("policy matched %d clients", len(clients))
			}
			client, ok := clients[0].(*dnsOverTLS)
			if !ok {
				t.Fatalf("policy transport: %T", clients[0])
			}
			old, peer := net.Pipe()
			t.Cleanup(func() { _ = old.Close(); _ = peer.Close(); _ = client.Close() })
			client.connections.PushBack(old)
			target.ResetConnection()
			client.access.Lock()
			remaining := client.connections.Len()
			client.access.Unlock()
			if remaining != 0 {
				t.Fatalf("network recovery retained %d stale policy-only DoT connections", remaining)
			}
			_ = peer.SetReadDeadline(time.Now().Add(time.Second))
			if _, err := peer.Read(make([]byte, 1)); err == nil {
				t.Fatal("old DNS transport remained open")
			} else if timeout, ok := err.(net.Error); ok && timeout.Timeout() {
				t.Fatal("old DNS transport was not closed")
			}
		})
	}
}

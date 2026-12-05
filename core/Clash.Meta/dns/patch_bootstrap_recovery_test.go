package dns

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
	"time"

	D "github.com/miekg/dns"
)

func TestResolverClearCacheRefreshesBootstrap(t *testing.T) {
	for _, view := range []string{"all", "main", "proxy", "direct"} {
		t.Run(view, func(t *testing.T) {
			conn, err := net.ListenPacket("udp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			var address atomic.Uint32
			address.Store(1)
			server := &D.Server{PacketConn: conn, Handler: D.HandlerFunc(func(w D.ResponseWriter, req *D.Msg) {
				reply := new(D.Msg)
				reply.SetReply(req)
				reply.Answer = []D.RR{&D.A{
					Hdr: D.RR_Header{Name: req.Question[0].Name, Rrtype: D.TypeA, Class: D.ClassINET, Ttl: 600},
					A:   net.IPv4(192, 0, 2, byte(address.Load())),
				}}
				_ = w.WriteMsg(reply)
			})}
			done := make(chan error, 1)
			go func() { done <- server.ActivateAndServe() }()
			t.Cleanup(func() {
				_ = server.Shutdown()
				_ = conn.Close()
				if err := <-done; err != nil {
					t.Errorf("DNS fixture: %v", err)
				}
			})

			upstream := []NameServer{{Net: "tls", Addr: "bootstrap.resume.test:853"}}
			resolvers := NewResolver(Config{
				Default:      []NameServer{{Addr: conn.LocalAddr().String()}},
				Main:         upstream,
				ProxyServer:  upstream,
				DirectServer: upstream,
			})
			bootstrap := resolvers.Resolver.defaultResolver
			query := func(want string) {
				t.Helper()
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				request := new(D.Msg)
				request.SetQuestion("bootstrap.resume.test.", D.TypeA)
				reply, err := bootstrap.ExchangeContext(ctx, request)
				if err != nil {
					t.Fatal(err)
				}
				if len(reply.Answer) != 1 {
					t.Fatalf("bootstrap answers: %v", reply.Answer)
				}
				if got := reply.Answer[0].(*D.A).A.String(); got != want {
					t.Fatalf("bootstrap address = %s, want %s after network recovery", got, want)
				}
			}
			query("192.0.2.1")
			address.Store(2)
			query("192.0.2.1") // The old address has a valid TTL until network recovery.
			switch view {
			case "all":
				resolvers.ClearCache()
			case "main":
				resolvers.Resolver.ClearCache()
			case "proxy":
				resolvers.ProxyResolver.ClearCache()
			case "direct":
				resolvers.DirectResolver.ClearCache()
			}
			query("192.0.2.2")
		})
	}
}

package main

import (
	"context"
	"fmt"
	"net/netip"
	"testing"
	"time"

	"github.com/metacubex/mihomo/adapter/provider"
	"github.com/metacubex/mihomo/config"
	C "github.com/metacubex/mihomo/constant"
	P "github.com/metacubex/mihomo/constant/provider"
	"github.com/metacubex/mihomo/tunnel"
)

func TestProxyDialersReplaceClearAndRestore(t *testing.T) {
	for _, front := range []string{"hk1", ""} {
		raw := parsePatchProfile(t, nodesProfile)
		raw.Proxy[1]["dialer-proxy"] = "香港"
		if err := patchProxyDialers(raw, map[string]string{"us1": front}); err != nil {
			t.Fatal(err)
		}
		if raw.Proxy[1]["dialer-proxy"] != front {
			t.Fatalf("override lost: %v", raw.Proxy[1])
		}
		if _, err := config.ParseRawConfig(raw); err != nil {
			t.Fatal(err)
		}
	}
	raw := parsePatchProfile(t, nodesProfile)
	raw.Proxy[1]["dialer-proxy"] = "香港"
	if err := patchProxyDialers(raw, nil); err != nil {
		t.Fatal(err)
	}
	if raw.Proxy[1]["dialer-proxy"] != "香港" {
		t.Fatal("inherit changed subscription")
	}
}

func TestProxyDialersRejectCycles(t *testing.T) {
	for _, choices := range []map[string]string{
		{"hk1": "hk1"}, {"hk1": "us1", "us1": "hk1"}, {"hk1": "香港"},
	} {
		if err := patchProxyDialers(parsePatchProfile(t, nodesProfile), choices); err == nil {
			t.Fatalf("accepted cycle: %v", choices)
		}
	}
	raw := parsePatchProfile(t, nodesProfile)
	if err := patchProxyDialers(raw, map[string]string{"us1": "absent"}); err != nil {
		t.Fatal(err)
	}
	if _, err := config.ParseRawConfig(raw); err == nil {
		t.Fatal("missing front accepted without a provider")
	}
}

func TestProxyDialersProviderRefreshAndNames(t *testing.T) {
	name := "B\t\"\\机场"
	front := "A\t\"\\机场"
	raw := parsePatchProfile(t, "proxy-providers:\n  remote:\n    type: http\n    url: https://example.test/sub\n    path: ./chain-test.yaml\n    override: {additional-prefix: 'P-', udp: true}\nproxy-groups: []\nrules: []\n")
	if err := patchProxyDialers(raw, map[string]string{"P-" + name: front}); err != nil {
		t.Fatal(err)
	}
	pd, err := provider.ParseProxyProvider("remote", raw.ProxyProvider["remote"], tunnel.Tunnel)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if c, ok := pd.(interface{ Close() error }); ok {
			_ = c.Close()
		}
	}()
	set := pd.(*provider.ProxySetProvider)
	for _, port := range []int{1080, 2080} {
		data := fmt.Sprintf("{\"proxies\":[{\"name\":%q,\"type\":\"socks5\",\"server\":\"127.0.0.1\",\"port\":%d}]}", name, port)
		_, _, err := set.SideUpdate([]byte(data))
		if err != nil {
			t.Fatal(err)
		}
		proxies := set.Proxies()
		if len(proxies) != 1 || proxies[0].Name() != "P-"+name || proxies[0].ProxyInfo().DialerProxy != front {
			t.Fatalf("refresh lost override: %v", proxies)
		}
	}
}

func TestProxyDialersProviderChainTraffic(t *testing.T) {
	front, landing := newSocksRelay(t), newSocksRelay(t)
	// Both hops are original nodes of one provider, with no library copy.
	raw := parsePatchProfile(t, fmt.Sprintf(`proxy-providers:
  same-sub:
    type: inline
    payload:
      - {name: A, type: socks5, server: 127.0.0.1, port: %d}
      - {name: B, type: socks5, server: 127.0.0.1, port: %d}
proxy-groups:
  - {name: Out, type: select, use: [same-sub]}
rules: ["MATCH,Out"]
`, front.port(), landing.port()))
	if err := patchProxyDialers(raw, map[string]string{"B": "A"}); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.ParseRawConfig(raw)
	if err != nil {
		t.Fatal(err)
	}
	tunnel.UpdateProxies(cfg.Proxies, cfg.Providers)
	t.Cleanup(func() { tunnel.UpdateProxies(map[string]C.Proxy{}, map[string]P.ProxyProvider{}) })
	var node C.Proxy
	for _, p := range cfg.Providers["same-sub"].Proxies() {
		if p.Name() == "B" {
			node = p
		}
	}
	if node == nil {
		t.Fatal("provider B not loaded")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	conn, _ := node.DialContext(ctx, &C.Metadata{NetWork: C.TCP, Type: C.INNER, DstIP: netip.MustParseAddr("127.0.0.1"), DstPort: 1})
	if conn != nil {
		_ = conn.Close()
	}
	if len(front.seen()) != 1 || len(landing.seen()) != 1 {
		t.Fatalf("chain was bypassed: front=%v landing=%v", front.seen(), landing.seen())
	}
}

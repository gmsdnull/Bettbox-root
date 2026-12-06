package proxydialer

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"slices"

	C "github.com/metacubex/mihomo/constant"
	P "github.com/metacubex/mihomo/constant/provider"
)

type Tunnel interface {
	C.Tunnel
	Proxies() map[string]C.Proxy
}

type byNameProxyDialer struct {
	proxyName string
	tunnel    C.Tunnel
}

type dialerPathKey struct{}

func (d byNameProxyDialer) resolve(ctx context.Context) (context.Context, C.Proxy, error) {
	tunnel, _ := d.tunnel.(Tunnel)
	if tunnel == nil {
		return ctx, nil, fmt.Errorf("tunnel is invalid, must be proxydialer.Tunnel, but got: %T", d.tunnel)
	}
	path, _ := ctx.Value(dialerPathKey{}).([]string)
	if slices.Contains(path, d.proxyName) {
		return ctx, nil, fmt.Errorf("circular dialer-proxy dependency at %q", d.proxyName)
	}
	ctx = context.WithValue(ctx, dialerPathKey{}, append(slices.Clone(path), d.proxyName))
	if proxy, ok := tunnel.Proxies()[d.proxyName]; ok {
		return ctx, proxy, nil
	}
	if source, ok := d.tunnel.(interface {
		Providers() map[string]P.ProxyProvider
	}); ok {
		var found C.Proxy
		for _, provider := range source.Providers() {
			for _, proxy := range provider.Proxies() {
				if proxy.Name() == d.proxyName {
					if found != nil && found != proxy {
						return ctx, nil, fmt.Errorf("front proxy name %q is ambiguous across providers", d.proxyName)
					}
					found = proxy
				}
			}
		}
		if found != nil {
			return ctx, found, nil
		}
	}
	return ctx, nil, fmt.Errorf("proxyName[%s] not found", d.proxyName)
}

func (d byNameProxyDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	ctx, proxy, err := d.resolve(ctx)
	if err != nil {
		return nil, err
	}
	return New(proxy, true).DialContext(ctx, network, address)
}

func (d byNameProxyDialer) ListenPacket(ctx context.Context, network, address string, rAddrPort netip.AddrPort) (net.PacketConn, error) {
	ctx, proxy, err := d.resolve(ctx)
	if err != nil {
		return nil, err
	}
	return New(proxy, true).ListenPacket(ctx, network, address, rAddrPort)
}

func NewByName(proxyName string, tunnel C.Tunnel) C.Dialer {
	return byNameProxyDialer{proxyName: proxyName, tunnel: tunnel}
}

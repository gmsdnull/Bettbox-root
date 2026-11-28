//go:build bettboxd

package main

import (
	"context"
	"net"
	"net/netip"
	"sync/atomic"
	"time"

	"github.com/metacubex/mihomo/component/resolver"
	C "github.com/metacubex/mihomo/constant"
	P "github.com/metacubex/mihomo/constant/provider"
	"github.com/metacubex/mihomo/listener/tproxy"
	D "github.com/miekg/dns"
)

const rootTransparentDNSTimeout = 5 * time.Second

var rootTransparentDNSWriteBackTPROXY = tproxy.WriteBackDirect

// rootTransparentTunnel handles captured DNS before it can reach normal proxy
// routing. Both TPROXY and TUN keep the original destination in their metadata.
// The provider methods are forwarded as well because sing-tun requires the
// provider view of the Mihomo tunnel during construction.
type rootTransparentProvider struct{ P.Tunnel }

type rootTransparentTunnel struct {
	C.Tunnel
	rootTransparentProvider
	ctx context.Context
	dns *atomic.Pointer[rootDNSService]
}

func newRootTransparentTunnel(ctx context.Context, dns *atomic.Pointer[rootDNSService], next C.Tunnel) rootTransparentTunnel {
	if ctx == nil {
		ctx = context.Background()
	}
	var provider P.Tunnel
	if candidate, ok := next.(P.Tunnel); ok {
		provider = candidate
	}
	return rootTransparentTunnel{
		Tunnel:                  next,
		rootTransparentProvider: rootTransparentProvider{Tunnel: provider},
		ctx:                     ctx,
		dns:                     dns,
	}
}

func (t rootTransparentTunnel) HandleTCPConn(conn net.Conn, m *C.Metadata) {
	if m.DstIP.Unmap().IsLoopback() && m.DstPort == rootTPort {
		_ = conn.Close()
		return
	}
	if m.DstPort != 53 {
		t.Tunnel.HandleTCPConn(conn, m)
		return
	}
	if t.ctx.Err() != nil {
		_ = conn.Close()
		return
	}
	go t.serveDNSConn(conn)
}

func (t rootTransparentTunnel) HandleUDPPacket(p C.UDPPacket, m *C.Metadata) {
	if m.DstIP.Unmap().IsLoopback() && m.DstPort == rootTPort {
		p.Drop()
		return
	}
	if m.DstPort != 53 {
		t.Tunnel.HandleUDPPacket(p, m)
		return
	}
	// Snapshot the destination before handing ownership to the worker. TPROXY's
	// WriteBack requires an explicit *net.UDPAddr, including for IPv6 replies.
	source := net.UDPAddrFromAddrPort(netip.AddrPortFrom(m.DstIP.Unmap(), 53))
	go t.serveDNSPacket(p, source, m.Type == C.TPROXY)
}

func (t rootTransparentTunnel) serveDNSConn(conn net.Conn) {
	defer conn.Close()
	stop := context.AfterFunc(t.ctx, func() { _ = conn.Close() })
	defer stop()

	dnsConn := &D.Conn{Conn: conn}
	for t.ctx.Err() == nil {
		if err := conn.SetReadDeadline(time.Now().Add(rootTransparentDNSTimeout)); err != nil {
			return
		}
		query, err := dnsConn.ReadMsg()
		if err != nil || query.Response || len(query.Question) == 0 {
			return
		}

		ctx, cancel := context.WithTimeout(t.ctx, rootTransparentDNSTimeout)
		msg := t.resolveDNS(ctx, query)
		if t.ctx.Err() != nil || ctx.Err() != nil {
			cancel()
			return
		}
		// The write must fit within the same query budget as resolution.
		deadline, _ := ctx.Deadline()
		err = conn.SetWriteDeadline(deadline)
		if err == nil {
			err = dnsConn.WriteMsg(msg)
		}
		cancel()
		if err != nil {
			return
		}
	}
}

func (t rootTransparentTunnel) serveDNSPacket(p C.UDPPacket, source *net.UDPAddr, transparent bool) {
	// The captured packet owns its pooled payload until this worker completes.
	defer p.Drop()
	if t.ctx.Err() != nil || source.IP == nil {
		return
	}
	query := new(D.Msg)
	if err := query.Unpack(p.Data()); err != nil || query.Response || len(query.Question) == 0 {
		return
	}

	ctx, cancel := context.WithTimeout(t.ctx, rootTransparentDNSTimeout)
	defer cancel()
	msg := t.resolveDNS(ctx, query)
	if t.ctx.Err() != nil {
		return
	}
	// A resolver may retain its response, so truncate a private copy.
	msg = msg.Copy()
	msg.Truncate(resolver.RequestUDPSize(query))
	payload, err := msg.Pack()
	if err != nil || t.ctx.Err() != nil {
		return
	}
	if transparent {
		_, _ = rootTransparentDNSWriteBackTPROXY(p, payload, source)
	} else {
		_, _ = p.WriteBack(payload, source)
	}
}
func (t rootTransparentTunnel) resolveDNS(ctx context.Context, query *D.Msg) *D.Msg {
	var msg *D.Msg
	var err error
	if t.dns != nil && ctx.Err() == nil {
		if current := t.dns.Load(); current != nil && current.service != nil {
			msg, err = current.service.ServeMsg(ctx, query)
		}
	}
	if msg == nil || err != nil || ctx.Err() != nil {
		msg = new(D.Msg)
		msg.SetRcode(query, D.RcodeServerFailure)
	}
	return msg
}

var (
	_ C.Tunnel = rootTransparentTunnel{}
	_ P.Tunnel = rootTransparentTunnel{}
)

//go:build bettboxd

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os/exec"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"core/toolbox"
	"github.com/metacubex/mihomo/adapter/inbound"
	"github.com/metacubex/mihomo/component/resolver"
	"github.com/metacubex/mihomo/config"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/hub/executor"
	"github.com/metacubex/mihomo/listener/mixed"
	"github.com/metacubex/mihomo/listener/tproxy"
	"github.com/metacubex/mihomo/tunnel"
	D "github.com/miekg/dns"
)

const rootProxyPort = 17980
const rootTPort = 17981
const rootDNSPort = 17982

// Host-test seams keep policy/lifecycle tests away from real capture actions.
var rootRuntimeOpen = (*rootDaemon).openRuntime
var rootRuntimeFirewall = (*rootDaemon).firewall

type rootDNSService struct{ service resolver.Service }

type rootTransparentTunnel struct{ C.Tunnel }

func (t rootTransparentTunnel) HandleTCPConn(conn net.Conn, m *C.Metadata) {
	if m.DstIP.Unmap().IsLoopback() && m.DstPort == rootTPort {
		_ = conn.Close()
		return
	}
	t.Tunnel.HandleTCPConn(conn, m)
}

func (t rootTransparentTunnel) HandleUDPPacket(p C.UDPPacket, m *C.Metadata) {
	if m.DstIP.Unmap().IsLoopback() && m.DstPort == rootTPort {
		p.Drop()
		return
	}
	t.Tunnel.HandleUDPPacket(p, m)
}

type rootRuntime struct {
	listeners    []io.Closer
	dns          atomic.Pointer[rootDNSService]
	failed       atomic.Bool
	ready        bool
	networkReady bool
	since        int64
	prepared     *rootPrepared
}

func (d *rootDaemon) firewall(verb string) error {
	if d.network == "" {
		return nil
	}
	if verb != "down" {
		if err := d.writeNetworkPolicy(); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	mode := rootNetworkTPROXY
	if verb != "down" {
		mode = d.networkMode()
	}
	cmd := exec.CommandContext(ctx, "/system/bin/sh", d.network, verb, d.home, mode)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if len(msg) > 384 {
			msg = msg[:384]
		}
		if msg == "" {
			msg = fmt.Sprintf("network %s failed", verb)
		}
		return rootError("network_failed", msg)
	}
	return nil
}

func (d *rootDaemon) updateCore(p *rootPrepared, s rootIntent) (err error) {
	// Resume the old provider objects before replacing them. The policy gate
	// reapplies confirmed Doze to the new objects after the transaction.
	if err := d.setDozeSuspended(false); err != nil {
		return err
	}
	runLock.Lock()
	defer runLock.Unlock()
	defer func() {
		if recover() != nil {
			err = rootError("core_failed", "Mihomo failed to apply configuration")
		}
	}()
	cancelDelayBatches()
	if runtime.GOOS != "android" {
		p.cfg.General.RoutingMark = 0
	}
	old := d.rt.prepared
	// Keep installed transparent sockets bound during a configuration update.
	// Temporarily suspend tunnel dispatch, then publish the new resolver only
	// after provider initialization has completed.
	applyErr := executor.ApplyManagedConfig(p.cfg)
	currentConfig = p.cfg
	currentRawConfig = residentRawConfig(p.raw)
	externalProviders = getExternalProvidersRaw()
	d.rt.prepared = p
	if old != nil && old != p {
		closeIdleOutbounds(old.cfg.Proxies, old.cfg.Providers)
		closeStaleWireGuards(old.cfg.Proxies, old.cfg.Providers)
		closeRootProviders(old.cfg)
	}
	resetGroupShapes()
	resetDelayState()
	rootSelect(p.cfg, s)
	if svc := resolver.DefaultService; svc != nil && applyErr == nil {
		d.rt.dns.Store(&rootDNSService{service: svc})
	} else {
		d.rt.dns.Store(nil)
	}
	if applyErr != nil {
		return rootError("provider_failed", applyErr.Error())
	}
	return nil
}

func closeRootProviders(c *config.Config) {
	closeProvider := func(p any) {
		switch p := p.(type) {
		case io.Closer:
			_ = p.Close()
		case interface{ Close() }:
			p.Close()
		}
	}
	for _, p := range c.Providers {
		closeProvider(p)
	}
	for _, p := range c.RuleProviders {
		closeProvider(p)
	}
}

func (d *rootDaemon) openRuntime() (err error) {
	if d.rt.ready && !d.rt.failed.Load() {
		return nil
	}
	d.closeRuntimeSockets()
	d.rt.failed.Store(false)
	defer func() {
		if err != nil {
			d.closeRuntimeSockets()
		}
	}()
	if d.network == "" {
		inbound.SetAllowedIPs([]netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")})
		l, err := mixed.New(fmt.Sprint("127.0.0.1:", rootProxyPort), tunnel.Tunnel)
		if err != nil {
			return rootError("core_failed", "cannot bind explicit loopback proxy")
		}
		d.rt.listeners = append(d.rt.listeners, l)
	} else if d.networkMode() == rootNetworkTUN {
		if d.rt.dns.Load() == nil {
			return rootError("core_failed", "no DNS service for transparent interception")
		}
		tunListener, err := d.openTun()
		if err != nil {
			return err
		}
		d.rt.listeners = append(d.rt.listeners, tunListener)
		// DNS keeps flowing through the same redirect as TPROXY mode, so both
		// modes share one tested resolver path.
		for _, host := range []string{"127.0.0.1", "::1"} {
			if err = d.openDNS(host); err != nil {
				return err
			}
		}
	} else {
		if d.rt.dns.Load() == nil {
			return rootError("core_failed", "no DNS service for transparent interception")
		}
		for _, host := range []string{"127.0.0.1", "::1"} {
			tp := net.JoinHostPort(host, fmt.Sprint(rootTPort))
			t, err := tproxy.NewMarked(tp, rootBypassMark, rootTransparentTunnel{tunnel.Tunnel})
			if err != nil {
				return rootError("core_failed", "cannot listen on transparent TCP socket for "+host)
			}
			d.rt.listeners = append(d.rt.listeners, t)
			u, err := tproxy.NewUDP(tp, rootTransparentTunnel{tunnel.Tunnel})
			if err != nil {
				return rootError("core_failed", "cannot listen on transparent UDP socket for "+host)
			}
			d.rt.listeners = append(d.rt.listeners, u)
			if err = d.openDNS(host); err != nil {
				return err
			}
		}
	}
	d.rt.ready = true
	d.rt.since = time.Now().UnixMilli()
	runLock.Lock()
	isRunning = true
	runLock.Unlock()
	return nil
}

// networkMode reports the capture strategy actually in force: the explicit
// loopback proxy when the module did not hand over a network script.
func (d *rootDaemon) networkMode() string {
	if d.network == "" {
		return "explicit"
	}
	if d.intent.Network == rootNetworkTUN {
		return rootNetworkTUN
	}
	return rootNetworkTPROXY
}

func (d *rootDaemon) openDNS(host string) error {
	addr := net.JoinHostPort(host, fmt.Sprint(rootDNSPort))
	t, err := net.Listen("tcp", addr)
	if err != nil {
		return rootError("core_failed", "cannot bind DNS TCP socket for "+host)
	}
	u, err := net.ListenPacket("udp", addr)
	if err != nil {
		_ = t.Close()
		return rootError("core_failed", "cannot bind DNS UDP socket for "+host)
	}
	h := D.HandlerFunc(func(w D.ResponseWriter, query *D.Msg) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var msg *D.Msg
		if dns := d.rt.dns.Load(); dns != nil {
			msg, _ = dns.service.ServeMsg(ctx, query)
		}
		if msg == nil {
			msg = new(D.Msg)
			msg.SetRcode(query, D.RcodeServerFailure)
		}
		if _, udp := w.RemoteAddr().(*net.UDPAddr); udp {
			msg.Truncate(resolver.RequestUDPSize(query))
		}
		_ = w.WriteMsg(msg)
	})
	d.rt.listeners = append(d.rt.listeners, t, u)
	for _, s := range []*D.Server{{Listener: t, Handler: h}, {PacketConn: u, Handler: h}} {
		go func(server *D.Server) {
			if err := server.ActivateAndServe(); err != nil && !errors.Is(err, net.ErrClosed) {
				d.rt.failed.Store(true)
			}
		}(s)
	}
	return nil
}

func (d *rootDaemon) closeRuntimeSockets() {
	for _, l := range d.rt.listeners {
		_ = l.Close()
	}
	d.rt.listeners = nil
	d.rt.ready, d.rt.since = false, 0
	runLock.Lock()
	isRunning = false
	runLock.Unlock()
}

func (d *rootDaemon) stopRuntime() error {
	d.policy.idleSince = time.Time{}
	resumeErr := d.setDozeSuspended(false)
	if err := rootRuntimeFirewall(d, "down"); err != nil {
		return err
	}
	d.rt.networkReady = false
	d.closeRuntimeSockets()
	cancelDelayBatches()
	handleCloseConnections()
	resolver.StoreFakePoolState()
	toolbox.FlushTrafficStats()
	return resumeErr
}

func (d *rootDaemon) startRuntime() error {
	return d.startRuntimeFor(d.intent)
}

func (d *rootDaemon) startRuntimeFor(intent rootIntent) error {
	if d.policy.ctx != nil && d.policy.ctx.Err() != nil {
		return rootError("stopping", "Bettbox daemon is stopping")
	}
	if d.smartPolicyBlocked(intent.DesiredRunning) || !intent.DesiredRunning {
		return d.enforceRuntimePolicy(intent.DesiredRunning)
	}
	if err := rootRuntimeOpen(d); err != nil {
		return err
	}
	if d.network != "" {
		if err := rootRuntimeFirewall(d, "up"); err != nil {
			return err
		}
		d.rt.networkReady = true
	}
	d.policy.resumePending = false
	return d.updateDoze(intent.DesiredRunning)
}

// Runs only under the daemon operation lock. A netd reset can remove jumps or
// rules; repair once per continuous failure and fail open if it fails again.
func (d *rootDaemon) checkRuntime() {
	if err := d.reconcileRuntimePolicy(); err != nil {
		d.record(err)
		return
	}
	if !d.intent.DesiredRunning {
		return
	}
	if !d.rt.ready {
		return
	}
	if d.rt.failed.Load() {
		d.record(rootError("core_failed", "DNS listener stopped unexpectedly"))
		if err := d.stopRuntime(); err != nil {
			d.record(err)
		}
		return
	}
	if d.network == "" {
		return
	}
	if err := rootRuntimeFirewall(d, "status"); err != nil {
		d.rt.networkReady = false
		if err := rootRuntimeFirewall(d, "up"); err != nil {
			d.record(err)
			if err := d.stopRuntime(); err != nil {
				d.record(err)
			}
			return
		}
		resolver.ResetConnection()
	}
	d.rt.networkReady = true
}

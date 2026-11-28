//go:build bettboxd

package main

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/metacubex/mihomo/component/resolver"
	C "github.com/metacubex/mihomo/constant"
	D "github.com/miekg/dns"
)

type rootTransparentDNSResolverFunc func(context.Context, *D.Msg) (*D.Msg, error)

func (f rootTransparentDNSResolverFunc) ServeMsg(ctx context.Context, query *D.Msg) (*D.Msg, error) {
	return f(ctx, query)
}

type rootTransparentDNSTCPCall struct {
	conn net.Conn
	meta *C.Metadata
}

type rootTransparentDNSUDPCall struct {
	packet C.UDPPacket
	meta   *C.Metadata
}

type rootTransparentDNSTestTunnel struct {
	tcp      chan rootTransparentDNSTCPCall
	udp      chan rootTransparentDNSUDPCall
	natCalls atomic.Int32
}

func newRootTransparentDNSTestTunnel() *rootTransparentDNSTestTunnel {
	return &rootTransparentDNSTestTunnel{
		tcp: make(chan rootTransparentDNSTCPCall, 8),
		udp: make(chan rootTransparentDNSUDPCall, 8),
	}
}

func (t *rootTransparentDNSTestTunnel) HandleTCPConn(conn net.Conn, meta *C.Metadata) {
	t.tcp <- rootTransparentDNSTCPCall{conn, meta}
}

func (t *rootTransparentDNSTestTunnel) HandleUDPPacket(packet C.UDPPacket, meta *C.Metadata) {
	t.udp <- rootTransparentDNSUDPCall{packet, meta}
}

func (t *rootTransparentDNSTestTunnel) NatTable() C.NatTable {
	t.natCalls.Add(1)
	return nil
}

type rootTransparentDNSUDPReply struct {
	payload []byte
	source  net.Addr
}

type rootTransparentDNSTestPacket struct {
	payload  []byte
	replies  chan rootTransparentDNSUDPReply
	dropped  chan struct{}
	drops    atomic.Int32
	writes   atomic.Int32
	writeErr error
}

func newRootTransparentDNSTestPacket(payload []byte) *rootTransparentDNSTestPacket {
	return &rootTransparentDNSTestPacket{
		payload: payload,
		replies: make(chan rootTransparentDNSUDPReply, 4),
		dropped: make(chan struct{}),
	}
}

func (p *rootTransparentDNSTestPacket) Data() []byte { return p.payload }

func (p *rootTransparentDNSTestPacket) WriteBack(payload []byte, source net.Addr) (int, error) {
	p.writes.Add(1)
	p.replies <- rootTransparentDNSUDPReply{append([]byte(nil), payload...), source}
	if p.writeErr != nil {
		return 0, p.writeErr
	}
	return len(payload), nil
}

func (p *rootTransparentDNSTestPacket) Drop() {
	if p.drops.Add(1) == 1 {
		close(p.dropped)
	}
}

func (p *rootTransparentDNSTestPacket) LocalAddr() net.Addr {
	return &net.UDPAddr{IP: net.ParseIP("192.0.2.10"), Port: 12345}
}

func rootTransparentDNSWait[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	select {
	case value := <-ch:
		return value
	case <-timer.C:
		t.Fatal("timed out waiting for transparent DNS worker")
		var zero T
		return zero
	}
}

func rootTransparentDNSState(service resolver.Service) *atomic.Pointer[rootDNSService] {
	state := new(atomic.Pointer[rootDNSService])
	if service != nil {
		state.Store(&rootDNSService{service: service})
	}
	return state
}

func rootTransparentDNSQuery(id uint16, qtype uint16) *D.Msg {
	query := new(D.Msg)
	query.SetQuestion("transparent.example.", qtype)
	query.Id = id
	return query
}

func rootTransparentDNSAnswer(query *D.Msg) *D.Msg {
	answer := new(D.Msg)
	answer.SetReply(query)
	header := D.RR_Header{Name: query.Question[0].Name, Rrtype: query.Question[0].Qtype, Class: D.ClassINET, Ttl: 60}
	if header.Rrtype == D.TypeAAAA {
		answer.Answer = []D.RR{&D.AAAA{Hdr: header, AAAA: net.ParseIP("2001:db8::42")}}
	} else {
		answer.Answer = []D.RR{&D.A{Hdr: header, A: net.ParseIP("192.0.2.42")}}
	}
	return answer
}

func rootTransparentDNSWire(t *testing.T, msg *D.Msg) []byte {
	t.Helper()
	payload, err := msg.Pack()
	if err != nil {
		t.Fatal(err)
	}
	return payload
}

func rootTransparentDNSAssertNoDelegation(t *testing.T, next *rootTransparentDNSTestTunnel) {
	t.Helper()
	if len(next.tcp) != 0 || len(next.udp) != 0 {
		t.Fatal("intercepted traffic reached the normal tunnel")
	}
}

func rootTransparentDNSAssertDropped(t *testing.T, p *rootTransparentDNSTestPacket, writes int32) {
	t.Helper()
	rootTransparentDNSWait(t, p.dropped)
	if p.drops.Load() != 1 || p.writes.Load() != writes {
		t.Fatalf("packet drops/writes = %d/%d, want 1/%d", p.drops.Load(), p.writes.Load(), writes)
	}
}

func rootTransparentDNSPipe(t *testing.T) (net.Conn, net.Conn) {
	t.Helper()
	client, server := net.Pipe()
	t.Cleanup(func() { _ = client.Close(); _ = server.Close() })
	if err := client.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	return client, server
}

func rootTransparentDNSStartTCP(t *testing.T, wrapper rootTransparentTunnel, conn net.Conn, meta *C.Metadata) {
	t.Helper()
	returned := make(chan struct{})
	go func() {
		wrapper.HandleTCPConn(conn, meta)
		close(returned)
	}()
	rootTransparentDNSWait(t, returned)
}

func rootTransparentDNSWriteTCP(t *testing.T, client net.Conn, query *D.Msg) {
	t.Helper()
	payload := rootTransparentDNSWire(t, query)
	frame := make([]byte, len(payload)+2)
	binary.BigEndian.PutUint16(frame, uint16(len(payload)))
	copy(frame[2:], payload)
	// Split the length field to ensure the reader handles TCP stream framing.
	for _, fragment := range [][]byte{frame[:1], frame[1:]} {
		if n, err := client.Write(fragment); err != nil || n != len(fragment) {
			t.Fatalf("write DNS frame: n=%d, err=%v", n, err)
		}
	}
}

func rootTransparentDNSReadTCP(t *testing.T, client net.Conn) *D.Msg {
	t.Helper()
	var prefix [2]byte
	if _, err := io.ReadFull(client, prefix[:]); err != nil {
		t.Fatalf("read DNS length prefix: %v", err)
	}
	payload := make([]byte, int(binary.BigEndian.Uint16(prefix[:])))
	if _, err := io.ReadFull(client, payload); err != nil {
		t.Fatalf("read framed DNS body: %v", err)
	}
	msg := new(D.Msg)
	if err := msg.Unpack(payload); err != nil {
		t.Fatalf("unpack framed DNS reply: %v", err)
	}
	return msg
}

func rootTransparentDNSAssertClosed(t *testing.T, client net.Conn) {
	t.Helper()
	var data [1]byte
	n, err := client.Read(data[:])
	if n != 0 || (!errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) && !errors.Is(err, io.ErrClosedPipe)) {
		t.Fatalf("connection was not closed: n=%d, err=%v", n, err)
	}
}

func TestRootTransparentDNSUDPReplySourceAndContent(t *testing.T) {
	var transparentWriteBacks atomic.Int32
	previousWriteBack := rootTransparentDNSWriteBackTPROXY
	rootTransparentDNSWriteBackTPROXY = func(packet C.UDPPacket, payload []byte, source *net.UDPAddr) (int, error) {
		transparentWriteBacks.Add(1)
		return packet.WriteBack(payload, source)
	}
	t.Cleanup(func() { rootTransparentDNSWriteBackTPROXY = previousWriteBack })
	for _, tc := range []struct {
		destination string
		qtype       uint16
	}{
		{"8.8.8.8", D.TypeA},
		{"2001:4860:4860::8888", D.TypeAAAA},
		{"127.0.0.1", D.TypeA},
		{"::1", D.TypeAAAA},
	} {
		t.Run(tc.destination, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			service := rootTransparentDNSResolverFunc(func(ctx context.Context, query *D.Msg) (*D.Msg, error) {
				deadline, ok := ctx.Deadline()
				if !ok || time.Until(deadline) <= 0 || time.Until(deadline) > 5*time.Second {
					t.Error("resolver did not receive a five-second query budget")
				}
				return rootTransparentDNSAnswer(query), nil
			})
			next := newRootTransparentDNSTestTunnel()
			wrapper := newRootTransparentTunnel(ctx, rootTransparentDNSState(service), next)
			query := rootTransparentDNSQuery(0x1234, tc.qtype)
			packet := newRootTransparentDNSTestPacket(rootTransparentDNSWire(t, query))
			destination := netip.MustParseAddr(tc.destination)
			wrapper.HandleUDPPacket(packet, &C.Metadata{Type: C.TPROXY, DstIP: destination, DstPort: 53})
			rootTransparentDNSAssertDropped(t, packet, 1)
			reply := rootTransparentDNSWait(t, packet.replies)
			source, ok := reply.source.(*net.UDPAddr)
			if !ok || source.AddrPort() != netip.AddrPortFrom(destination, 53) {
				t.Fatalf("reply source = %T %v, want %s:53", reply.source, reply.source, destination)
			}
			msg := new(D.Msg)
			if err := msg.Unpack(reply.payload); err != nil {
				t.Fatal(err)
			}
			if !msg.Response || msg.Id != query.Id || msg.Rcode != D.RcodeSuccess || len(msg.Question) != 1 || msg.Question[0] != query.Question[0] {
				t.Fatalf("unexpected DNS reply: %s", msg)
			}
			want := rootTransparentDNSAnswer(query)
			if len(msg.Answer) != 1 || msg.Answer[0].String() != want.Answer[0].String() {
				t.Fatalf("answer = %v, want %v", msg.Answer, want.Answer)
			}
			rootTransparentDNSAssertNoDelegation(t, next)
		})
	}
	if transparentWriteBacks.Load() != 4 {
		t.Fatalf("TPROXY direct UDP write-backs = %d, want 4", transparentWriteBacks.Load())
	}
}

func TestRootTransparentDNSMalformedUDPDrops(t *testing.T) {
	var calls atomic.Int32
	service := rootTransparentDNSResolverFunc(func(context.Context, *D.Msg) (*D.Msg, error) {
		calls.Add(1)
		return nil, errors.New("malformed packet reached resolver")
	})
	response := rootTransparentDNSAnswer(rootTransparentDNSQuery(1, D.TypeA))
	for name, payload := range map[string][]byte{
		"empty":            nil,
		"short header":     {0, 1, 2},
		"missing question": {0, 1, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0},
		"empty question":   rootTransparentDNSWire(t, new(D.Msg)),
		"response":         rootTransparentDNSWire(t, response),
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			next := newRootTransparentDNSTestTunnel()
			wrapper := newRootTransparentTunnel(ctx, rootTransparentDNSState(service), next)
			packet := newRootTransparentDNSTestPacket(payload)
			wrapper.HandleUDPPacket(packet, &C.Metadata{DstIP: netip.MustParseAddr("8.8.8.8"), DstPort: 53})
			rootTransparentDNSAssertDropped(t, packet, 0)
			rootTransparentDNSAssertNoDelegation(t, next)
		})
	}
	if calls.Load() != 0 {
		t.Fatalf("resolver called %d times for invalid packets", calls.Load())
	}
}

func TestRootTransparentDNSUDPServfail(t *testing.T) {
	nilService := rootTransparentDNSState(nil)
	nilService.Store(&rootDNSService{})
	for _, tc := range []struct {
		name  string
		state *atomic.Pointer[rootDNSService]
	}{
		{"no pointer", nil},
		{"no resolver", rootTransparentDNSState(nil)},
		{"nil service", nilService},
		{"resolver error", rootTransparentDNSState(rootTransparentDNSResolverFunc(func(context.Context, *D.Msg) (*D.Msg, error) {
			return nil, errors.New("resolution failed")
		}))},
		{"nil reply", rootTransparentDNSState(rootTransparentDNSResolverFunc(func(context.Context, *D.Msg) (*D.Msg, error) {
			return nil, nil
		}))},
		{"reply with error", rootTransparentDNSState(rootTransparentDNSResolverFunc(func(_ context.Context, query *D.Msg) (*D.Msg, error) {
			return rootTransparentDNSAnswer(query), errors.New("partial failure")
		}))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			next := newRootTransparentDNSTestTunnel()
			wrapper := newRootTransparentTunnel(ctx, tc.state, next)
			query := rootTransparentDNSQuery(222, D.TypeA)
			packet := newRootTransparentDNSTestPacket(rootTransparentDNSWire(t, query))
			wrapper.HandleUDPPacket(packet, &C.Metadata{DstIP: netip.MustParseAddr("8.8.8.8"), DstPort: 53})
			rootTransparentDNSAssertDropped(t, packet, 1)
			reply := rootTransparentDNSWait(t, packet.replies)
			msg := new(D.Msg)
			if err := msg.Unpack(reply.payload); err != nil {
				t.Fatal(err)
			}
			if !msg.Response || msg.Id != query.Id || msg.Rcode != D.RcodeServerFailure || len(msg.Answer) != 0 || len(msg.Question) != 1 || msg.Question[0] != query.Question[0] {
				t.Fatalf("expected SERVFAIL preserving the question, got %s", msg)
			}
			rootTransparentDNSAssertNoDelegation(t, next)
		})
	}
}

func TestRootTransparentDNSUDPSize(t *testing.T) {
	for _, size := range []uint16{0, 1232} {
		name := "plain DNS"
		if size != 0 {
			name = "EDNS"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			query := rootTransparentDNSQuery(333, D.TypeTXT)
			if size != 0 {
				query.SetEdns0(size, false)
			}
			answer := new(D.Msg)
			answer.SetReply(query)
			for i := 0; i < 24; i++ {
				answer.Answer = append(answer.Answer, &D.TXT{
					Hdr: D.RR_Header{Name: query.Question[0].Name, Rrtype: D.TypeTXT, Class: D.ClassINET, Ttl: 60},
					Txt: []string{strings.Repeat("x", 200)},
				})
			}
			service := rootTransparentDNSResolverFunc(func(context.Context, *D.Msg) (*D.Msg, error) { return answer, nil })
			next := newRootTransparentDNSTestTunnel()
			wrapper := newRootTransparentTunnel(ctx, rootTransparentDNSState(service), next)
			packet := newRootTransparentDNSTestPacket(rootTransparentDNSWire(t, query))
			wrapper.HandleUDPPacket(packet, &C.Metadata{DstIP: netip.MustParseAddr("2001:4860:4860::8888"), DstPort: 53})
			rootTransparentDNSAssertDropped(t, packet, 1)
			reply := rootTransparentDNSWait(t, packet.replies)
			if len(reply.payload) > resolver.RequestUDPSize(query) {
				t.Fatalf("UDP reply size = %d, limit = %d", len(reply.payload), resolver.RequestUDPSize(query))
			}
			msg := new(D.Msg)
			if err := msg.Unpack(reply.payload); err != nil {
				t.Fatal(err)
			}
			if !msg.Truncated || msg.Id != query.Id || len(msg.Answer) == 0 || len(msg.Answer) >= 24 {
				t.Fatalf("expected a truncated answer, got %s", msg)
			}
			if len(answer.Answer) != 24 || answer.Truncated {
				t.Fatal("truncation modified the resolver's retained answer")
			}
			rootTransparentDNSAssertNoDelegation(t, next)
		})
	}
}

func TestRootTransparentDNSUDPWriteFailureDrops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	next := newRootTransparentDNSTestTunnel()
	wrapper := newRootTransparentTunnel(ctx, rootTransparentDNSState(nil), next)
	packet := newRootTransparentDNSTestPacket(rootTransparentDNSWire(t, rootTransparentDNSQuery(444, D.TypeA)))
	packet.writeErr = errors.New("write failed")
	wrapper.HandleUDPPacket(packet, &C.Metadata{DstIP: netip.MustParseAddr("8.8.8.8"), DstPort: 53})
	rootTransparentDNSAssertDropped(t, packet, 1)
	rootTransparentDNSAssertNoDelegation(t, next)
}

func TestRootTransparentDNSTCPFramesAndResolverUpdates(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	contexts := make(chan context.Context, 4)
	service := rootTransparentDNSResolverFunc(func(ctx context.Context, query *D.Msg) (*D.Msg, error) {
		contexts <- ctx
		return rootTransparentDNSAnswer(query), nil
	})
	state := rootTransparentDNSState(service)
	next := newRootTransparentDNSTestTunnel()
	wrapper := newRootTransparentTunnel(ctx, state, next)
	client, server := rootTransparentDNSPipe(t)
	rootTransparentDNSStartTCP(t, wrapper, server, &C.Metadata{DstIP: netip.MustParseAddr("2001:4860:4860::8888"), DstPort: 53})
	for i := 0; i < 4; i++ {
		if i == 1 {
			state.Store(&rootDNSService{service: rootTransparentDNSResolverFunc(func(ctx context.Context, query *D.Msg) (*D.Msg, error) {
				contexts <- ctx
				msg := rootTransparentDNSAnswer(query)
				msg.Answer[0].(*D.A).A = net.ParseIP("192.0.2.43")
				return msg, nil
			})})
		} else if i == 2 {
			state.Store(&rootDNSService{service: rootTransparentDNSResolverFunc(func(context.Context, *D.Msg) (*D.Msg, error) {
				return nil, errors.New("resolver failed")
			})})
		} else if i == 3 {
			state.Store(nil)
		}
		query := rootTransparentDNSQuery(uint16(500+i), D.TypeA)
		rootTransparentDNSWriteTCP(t, client, query)
		msg := rootTransparentDNSReadTCP(t, client)
		if !msg.Response || msg.Id != query.Id || len(msg.Question) != 1 || msg.Question[0] != query.Question[0] {
			t.Fatalf("reply does not match query %d: %s", i, msg)
		}
		if i < 2 {
			want := "192.0.2.42"
			if i == 1 {
				want = "192.0.2.43"
			}
			if msg.Rcode != D.RcodeSuccess || len(msg.Answer) != 1 || msg.Answer[0].(*D.A).A.String() != want {
				t.Fatalf("query %d did not use the current resolver: %s", i, msg)
			}
			queryCtx := rootTransparentDNSWait(t, contexts)
			if _, ok := queryCtx.Deadline(); !ok {
				t.Fatal("TCP resolver context has no deadline")
			}
			rootTransparentDNSWait(t, queryCtx.Done())
		} else if msg.Rcode != D.RcodeServerFailure || len(msg.Answer) != 0 {
			t.Fatalf("query %d should return SERVFAIL: %s", i, msg)
		}
	}
	rootTransparentDNSAssertNoDelegation(t, next)
}

func TestRootTransparentDNSTCPMalformedFrameCloses(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	next := newRootTransparentDNSTestTunnel()
	wrapper := newRootTransparentTunnel(ctx, rootTransparentDNSState(nil), next)
	client, server := rootTransparentDNSPipe(t)
	rootTransparentDNSStartTCP(t, wrapper, server, &C.Metadata{DstIP: netip.MustParseAddr("8.8.8.8"), DstPort: 53})
	if _, err := client.Write([]byte{0, 1, 0}); err != nil {
		t.Fatal(err)
	}
	rootTransparentDNSAssertClosed(t, client)
	rootTransparentDNSAssertNoDelegation(t, next)
}

func TestRootTransparentDNSRuntimeCancelClosesTCP(t *testing.T) {
	for _, phase := range []string{"before accept", "idle", "resolving"} {
		t.Run(phase, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			entered := make(chan context.Context, 1)
			finished := make(chan error, 1)
			release := make(chan struct{})
			defer close(release)
			service := rootTransparentDNSResolverFunc(func(ctx context.Context, query *D.Msg) (*D.Msg, error) {
				entered <- ctx
				<-ctx.Done()
				finished <- ctx.Err()
				// Keep the resolver active while checking that cancellation closes
				// the socket independently of the resolver returning.
				<-release
				// Even a resolver returning success after cancellation must not reply.
				return rootTransparentDNSAnswer(query), nil
			})
			next := newRootTransparentDNSTestTunnel()
			wrapper := newRootTransparentTunnel(ctx, rootTransparentDNSState(service), next)
			client, server := rootTransparentDNSPipe(t)
			if phase == "before accept" {
				cancel()
			}
			rootTransparentDNSStartTCP(t, wrapper, server, &C.Metadata{DstIP: netip.MustParseAddr("8.8.8.8"), DstPort: 53})
			var queryCtx context.Context
			if phase == "resolving" {
				rootTransparentDNSWriteTCP(t, client, rootTransparentDNSQuery(600, D.TypeA))
				queryCtx = rootTransparentDNSWait(t, entered)
			}
			cancel()
			rootTransparentDNSAssertClosed(t, client)
			if queryCtx != nil {
				rootTransparentDNSWait(t, queryCtx.Done())
				if err := rootTransparentDNSWait(t, finished); !errors.Is(err, context.Canceled) {
					t.Fatalf("resolver cancellation = %v, want context.Canceled", err)
				}
			} else if len(entered) != 0 {
				t.Fatal("resolver called without a query")
			}
			rootTransparentDNSAssertNoDelegation(t, next)
		})
	}
}

func TestRootTransparentDNSRuntimeCancelDropsUDP(t *testing.T) {
	for _, phase := range []string{"before packet", "resolving"} {
		t.Run(phase, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			entered := make(chan context.Context, 1)
			finished := make(chan error, 1)
			service := rootTransparentDNSResolverFunc(func(ctx context.Context, query *D.Msg) (*D.Msg, error) {
				entered <- ctx
				<-ctx.Done()
				finished <- ctx.Err()
				return rootTransparentDNSAnswer(query), nil
			})
			next := newRootTransparentDNSTestTunnel()
			wrapper := newRootTransparentTunnel(ctx, rootTransparentDNSState(service), next)
			packet := newRootTransparentDNSTestPacket(rootTransparentDNSWire(t, rootTransparentDNSQuery(700, D.TypeA)))
			if phase == "before packet" {
				cancel()
			}
			returned := make(chan struct{})
			go func() {
				wrapper.HandleUDPPacket(packet, &C.Metadata{DstIP: netip.MustParseAddr("2001:4860:4860::8888"), DstPort: 53})
				close(returned)
			}()
			rootTransparentDNSWait(t, returned)
			if phase == "resolving" {
				queryCtx := rootTransparentDNSWait(t, entered)
				cancel()
				rootTransparentDNSWait(t, queryCtx.Done())
				if err := rootTransparentDNSWait(t, finished); !errors.Is(err, context.Canceled) {
					t.Fatalf("resolver cancellation = %v, want context.Canceled", err)
				}
			}
			rootTransparentDNSAssertDropped(t, packet, 0)
			if len(entered) != 0 {
				t.Fatal("cancelled packet reached resolver")
			}
			rootTransparentDNSAssertNoDelegation(t, next)
		})
	}
}

func TestRootTransparentDNSNonDNSDelegation(t *testing.T) {
	for _, tc := range []struct {
		ip   string
		port uint16
	}{
		{"192.0.2.1", 443},
		{"2001:db8::1", 443},
		{"127.0.0.1", 443},
		{"::1", 443},
		{"192.0.2.1", rootTPort},
	} {
		t.Run(net.JoinHostPort(tc.ip, "non-DNS"), func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			next := newRootTransparentDNSTestTunnel()
			wrapper := newRootTransparentTunnel(ctx, rootTransparentDNSState(nil), next)
			meta := &C.Metadata{DstIP: netip.MustParseAddr(tc.ip), DstPort: tc.port}
			_, server := rootTransparentDNSPipe(t)
			wrapper.HandleTCPConn(server, meta)
			call := rootTransparentDNSWait(t, next.tcp)
			if call.conn != server || call.meta != meta {
				t.Fatal("TCP delegation changed the connection or metadata")
			}
			packet := newRootTransparentDNSTestPacket([]byte("payload"))
			wrapper.HandleUDPPacket(packet, meta)
			udpCall := rootTransparentDNSWait(t, next.udp)
			if udpCall.packet != packet || udpCall.meta != meta || packet.drops.Load() != 0 || packet.writes.Load() != 0 {
				t.Fatal("UDP delegation changed the packet, metadata, or ownership")
			}
			if wrapper.NatTable() != nil || next.natCalls.Load() != 1 {
				t.Fatal("NatTable was not delegated to the original tunnel")
			}
		})
	}
}

func TestRootTransparentDNSLoopbackRecursionGuard(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "::1", "::ffff:127.0.0.1"} {
		t.Run(ip, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			next := newRootTransparentDNSTestTunnel()
			wrapper := newRootTransparentTunnel(ctx, rootTransparentDNSState(nil), next)
			meta := &C.Metadata{DstIP: netip.MustParseAddr(ip), DstPort: rootTPort}
			client, server := rootTransparentDNSPipe(t)
			wrapper.HandleTCPConn(server, meta)
			rootTransparentDNSAssertClosed(t, client)
			packet := newRootTransparentDNSTestPacket([]byte("must not be proxied"))
			wrapper.HandleUDPPacket(packet, meta)
			rootTransparentDNSAssertDropped(t, packet, 0)
			rootTransparentDNSAssertNoDelegation(t, next)
		})
	}
}

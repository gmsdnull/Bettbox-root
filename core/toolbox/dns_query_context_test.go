package toolbox

import (
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"

	D "github.com/miekg/dns"
)

func TestHandleDnsQueryContextCancelsUpstreamExchange(t *testing.T) {
	packet, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	seen := make(chan struct{}, 1)
	release := make(chan struct{})
	server := &D.Server{PacketConn: packet, Handler: D.HandlerFunc(func(writer D.ResponseWriter, request *D.Msg) {
		select {
		case seen <- struct{}{}:
		default:
		}
		<-release
		response := new(D.Msg)
		response.SetReply(request)
		_ = writer.WriteMsg(response)
	})}
	go func() { _ = server.ActivateAndServe() }()
	defer func() {
		close(release)
		_ = server.Shutdown()
	}()

	params, _ := json.Marshal(DnsQueryParams{
		Domain: "cancel.example.test",
		Type:   "A",
		Mode:   dnsQueryModeCustom,
		Server: "udp://" + packet.LocalAddr().String(),
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan string, 1)
	go func() { done <- HandleDnsQueryContext(ctx, string(params)) }()
	select {
	case <-seen:
	case <-time.After(time.Second):
		cancel()
		t.Fatal("DNS query did not reach the local fixture")
	}
	cancel()

	select {
	case raw := <-done:
		var result DnsQueryResult
		if err := json.Unmarshal([]byte(raw), &result); err != nil {
			t.Fatalf("decode DNS query result: %v", err)
		}
		if result.Error == "" {
			t.Fatalf("canceled DNS query returned success: %+v", result)
		}
	case <-time.After(time.Second):
		t.Fatal("DNS query did not return after its context was canceled")
	}
}

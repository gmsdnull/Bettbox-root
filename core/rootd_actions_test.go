//go:build bettboxd

package main

import (
	"context"
	"encoding/json"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"core/rootcontrol"
	"core/toolbox"
	D "github.com/miekg/dns"
)

func rootTestString(value string) json.RawMessage {
	encoded, _ := json.Marshal(value)
	return encoded
}

func TestRootPresentationCapabilities(t *testing.T) {
	capabilities := rootCapabilities()
	for _, method := range []string{"startSpeedTest", "probeSpeedTest", "getSpeedTestServers", "cancelSpeedTest", "startStunTest", "cancelStunTest", "routeTrace", "dnsQuery", "getCountryCode", "startLocalPing", "cancelLocalPing", "startIperfServer", "stopIperfServer", "startIperfClient", "cancelIperfClient", "testNode", "getTrafficStats", "clearTrafficStats", "getRequests", "startTrackRequests", "stopTrackRequests", "clearRequests", "updateGeoData", "updateExternalProvider", "sideLoadExternalProvider", "parseExternalProviderContent", "forceGc", "getMemory", "startToolProxy", "stopToolProxy", "getInterfaces"} {
		if !slices.Contains(capabilities, method) {
			t.Errorf("original presentation action missing: %s", method)
		}
	}
	for _, method := range []string{"initClash", "setupConfig", "updateConfig", "shutdown", "crash", "startTun", "startListener", "setState"} {
		if slices.Contains(capabilities, method) {
			t.Errorf("unsafe lifecycle action exposed: %s", method)
		}
	}
	seen := map[string]bool{}
	for _, method := range capabilities {
		if seen[method] {
			t.Errorf("duplicate capability: %s", method)
		}
		seen[method] = true
	}
}

func TestRootPresentationArgumentBoundaries(t *testing.T) {
	cases := []struct {
		name   string
		method Method
		data   json.RawMessage
		valid  bool
	}{
		{"request history", getRequestsMethod, nil, true},
		{"history rejects parameters", getRequestsMethod, json.RawMessage(`{}`), false},
		{"provider label", updateExternalProviderMethod, rootTestString("example"), true},
		{"provider label rejects control characters", updateExternalProviderMethod, rootTestString("bad\nname"), false},
		{"DNS object", dnsQueryMethod, rootTestString(`{"domain":"example.test","type":"A","mode":"custom","server":"127.0.0.1:53"}`), true},
		{"DNS rejects array", dnsQueryMethod, rootTestString(`[]`), false},
		{"DNS rejects missing object", dnsQueryMethod, rootTestString(`null`), false},
		{"tool payload limit", startSpeedTestMethod, rootTestString(`{"target":"` + strings.Repeat("x", 256*1024) + `"}`), false},
		{"country IP", getCountryCodeMethod, rootTestString("192.0.2.1"), true},
		{"country rejects path", getCountryCodeMethod, rootTestString("/data/adb/bettbox/state/token"), false},
		{"geo update", updateGeoDataMethod, rootTestString(`{"geo-type":"MMDB","geo-name":"geoip.metadb"}`), true},
		{"geo cannot overwrite credentials", updateGeoDataMethod, rootTestString(`{"geo-type":"MMDB","geo-name":"../state/token"}`), false},
		{"geo rejects mismatched type", updateGeoDataMethod, rootTestString(`{"geo-type":"ASN","geo-name":"GeoSite.dat"}`), false},
		{"sideload content", sideLoadExternalProviderMethod, rootTestString(`{"providerName":"example","data":"proxies: []"}`), true},
		{"sideload rejects path option", sideLoadExternalProviderMethod, rootTestString(`{"providerName":"example","data":"proxies: []","path":"/data/adb/state/token"}`), false},
		{"GC bool", forceGcMethod, json.RawMessage(`true`), true},
		{"GC free", forceGcMethod, rootTestString("free"), true},
		{"GC rejects object", forceGcMethod, json.RawMessage(`{}`), false},
		{"lifecycle denied", shutdownMethod, nil, false},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			_, err := rootActionData(test.method, test.data)
			if (err == nil) != test.valid {
				t.Fatalf("valid=%v, error=%v", test.valid, err)
			}
		})
	}
	for _, value := range []string{"file:///data/adb/bettbox/state/token", "ftp://example.test/data", "https://example.test/\nsecret"} {
		if validRootGeoURL(value) {
			t.Errorf("invalid geodata source accepted")
		}
	}
	if !validRootGeoURL("https://example.test/geosite.dat") {
		t.Fatal("custom HTTP geodata source rejected")
	}
}

func TestRootPresentationProgressEvents(t *testing.T) {
	queue := make(chan rootcontrol.Event, 16)
	bus := &rootEvents{queues: map[chan rootcontrol.Event]struct{}{queue: {}}}
	previous := rootEventSink.Load()
	rootEventSink.Store(bus)
	defer rootEventSink.Store(previous)
	for _, kind := range []string{"speedTest", "stunTest", "iperf", "localPing", "request", "log", "delays", "groupsChanged"} {
		sendMessage(Message{Type: MessageType(kind), Data: map[string]any{"phase": "done"}})
		select {
		case event := <-queue:
			if event.Type != kind {
				t.Fatalf("event=%s, expected=%s", event.Type, kind)
			}
		default:
			t.Fatalf("event dropped: %s", kind)
		}
	}
	sendMessage(Message{Type: "unregistered-native-event"})
	select {
	case <-queue:
		t.Fatal("unknown event forwarded")
	default:
	}
}

func TestRootPresentationReadsDoNotWaitForLifecycle(t *testing.T) {
	daemon := &rootDaemon{op: make(chan struct{}, 1)}
	daemon.op <- struct{}{}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	value, err := daemon.rpc(ctx, rootcontrol.Request{Method: "getRequests"})
	if err != nil || !json.Valid([]byte(value.(string))) {
		t.Fatalf("request history blocked by lifecycle lock: %v", err)
	}
	if !rootConcurrentAction("cancelSpeedTest") || !rootConcurrentAction("cancelLocalPing") || rootConcurrentAction("applyConfig") {
		t.Fatal("tool cancellation and lifecycle operation classification is incorrect")
	}
}

func TestRootPresentationDNSActionUsesRealQuery(t *testing.T) {
	connection, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &D.Server{PacketConn: connection, Handler: D.HandlerFunc(func(writer D.ResponseWriter, request *D.Msg) {
		response := new(D.Msg)
		response.SetReply(request)
		record, _ := D.NewRR("example.test. 60 IN A 192.0.2.7")
		response.Answer = []D.RR{record}
		_ = writer.WriteMsg(response)
	})}
	go func() { _ = server.ActivateAndServe() }()
	defer server.Shutdown()
	params, _ := json.Marshal(map[string]string{"domain": "example.test", "type": "A", "mode": "custom", "server": "udp://" + connection.LocalAddr().String()})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	value, err := rootAction(ctx, rootcontrol.Request{Method: "dnsQuery", Data: rootTestString(string(params))})
	if err != nil {
		t.Fatal(err)
	}
	var result toolbox.DnsQueryResult
	if json.Unmarshal([]byte(value.(string)), &result) != nil || result.Error != "" || len(result.Answers) != 1 || result.Answers[0].Data != "192.0.2.7" {
		t.Fatalf("unexpected DNS response: %+v", result)
	}
}

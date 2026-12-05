//go:build bettboxd

package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const rootSystemDNSDump = `NetId: 100
  DNS servers: # IP (total, successes, errors, timeouts, internal errors, RTT avg, last sample)
    10.0.0.2 (1, 1, 0, 0, 0, 10ms, 1s)
  Interface names: [rmnet_ims0]
NetId: 105
  Private DNS servers:
    203.0.113.53 (validated)
  DNS servers: # IP (total, successes, errors, timeouts, internal errors, RTT avg, last sample)
    192.168.0.1 (13, 0, 0, 13, 0, -1ms, 778s) BROKEN
    114.114.114.114 (31, 26, 0, 5, 0, 36ms, 140s)
  Interface names: [wlan0]
  Private DNS servers:
    203.0.113.54 (validated)
  DNS statistics:
    203.0.113.55 (100 queries)
NetId: 106
  DNS servers:
    192.168.10.1 (1, 1, 0, 0, 0, 10ms, 1s)
  Interface names: [wlan1]
Resolver event statistics:
  DNS servers:
    203.0.113.56 (not a network DNS section)
`

func TestRootSystemDNSParserSelectsDefaultNetwork(t *testing.T) {
	for _, test := range []struct {
		name   string
		header string
		want   []string
	}{
		{"wifi", "Active default network: 105", []string{"114.114.114.114", "192.168.0.1"}},
		{"cellular when explicitly default", "Active default network: 100", []string{"10.0.0.2"}},
		{"next network", "Active default network: 106", []string{"192.168.10.1"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			netID, err := rootParseDefaultNetwork([]byte("Network diagnostics\n  " + test.header + "\nOther data\n"))
			if err != nil {
				t.Fatal(err)
			}
			got, err := rootParseNetworkDNS([]byte(rootSystemDNSDump), netID)
			if err != nil || !slices.Equal(got, test.want) {
				t.Fatalf("DNS = %v, %v; want %v", got, err, test.want)
			}
		})
	}
}

func TestRootSystemDNSDefaultNetworkParser(t *testing.T) {
	for _, value := range []string{"none", "null", "0", "-1"} {
		_, err := rootParseDefaultNetwork([]byte("Active default network: " + value + "\n"))
		if !errors.Is(err, rootErrNoDefaultNetwork) {
			t.Fatalf("default network %q: %v", value, err)
		}
	}
	for _, dump := range []string{
		"", "Can't find service: connectivity", "Active default network:",
		"Active default network: 105 extra", "Active default network: invalid",
		"Active default network: 4294967296", "Active default network: -2",
		"Active default network: 105\nActive default network: 100\n",
		strings.Repeat("x", 70<<10),
	} {
		if netID, err := rootParseDefaultNetwork([]byte(dump)); err == nil || netID != 0 || errors.Is(err, rootErrNoDefaultNetwork) {
			t.Fatalf("malformed/unavailable default returned %d, %v", netID, err)
		}
	}
}

func TestRootSystemDNSParserFiltersAddresses(t *testing.T) {
	dump := `NetId: 105
  DNS servers: # IP (statistics)
    192.168.0.1 (13, 0, 0, 13, 0, -1ms, 778s) BROKEN
    192.168.0.1 (duplicate)
    ::ffff:192.168.0.1 (mapped duplicate)
    2001:db8::53 (IPv6)
    2001:0db8:0000:0000:0000:0000:0000:0053 (duplicate)
    fd00::53 (LAN IPv6)
    fe80::53%wlan0 (scoped link local)
    198.20.0.1 (outside fake-IP prefix)
    fdfe:dcba:9876::4 (outside TUN prefix)
    2001:3::53 (outside benchmark prefix)
    127.0.0.1 (loopback)
    127.2.3.4 (loopback)
    ::1 (loopback)
    ::ffff:127.0.0.1 (mapped loopback)
    0.0.0.0 (unspecified)
    :: (unspecified)
    ::ffff:0.0.0.0 (mapped unspecified)
    224.0.0.1 (multicast)
    ff02::1 (multicast)
    255.255.255.255 (broadcast)
    198.18.0.0 (fake IP)
    198.19.255.255 (fake IP)
    ::ffff:198.18.0.2 (mapped fake IP)
    fdfe:dcba:9876:: (TUN)
    fdfe:dcba:9876::3 (TUN)
    fdfe:dcba:9876::2%wlan0 (TUN with zone)
    2001:2::53 (benchmark)
    2001:2:0:ffff::53 (benchmark)
    garbage (invalid)
    192.168.0.999 (invalid)
    192.168.0.2:53 (not an address)
    [2001:db8::54]:53 (not an address)
  Private DNS servers:
    203.0.113.53 (must be ignored)
`
	want := []string{"192.168.0.1", "198.20.0.1", "2001:3::53", "2001:db8::53", "fd00::53", "fdfe:dcba:9876::4", "fe80::53%wlan0"}
	got, err := rootParseNetworkDNS([]byte(dump), 105)
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("filtered DNS = %v, %v; want %v", got, err, want)
	}
}

func TestRootSystemDNSParserUnavailable(t *testing.T) {
	for _, test := range []struct {
		name string
		dump string
	}{
		{"missing service", "Can't find service: dnsresolver"},
		{"other network only", "NetId: 100\n  DNS servers:\n    10.0.0.2 (stats)\n"},
		{"no servers", "NetId: 105\n  DNS servers: <none>\n  Interface names: [wlan0]\n"},
		{"private DNS only", "NetId: 105\n  Private DNS servers:\n    203.0.113.53 (stats)\n"},
		{"all rejected", "NetId: 105\n  DNS servers:\n    198.18.0.2 (stats)\n    ::1 (stats)\n"},
		{"cannot use next network", "NetId: 105\n  DNS servers:\nNetId: 100\n  DNS servers:\n    10.0.0.2 (stats)\n"},
		{"malformed network", "NetId: bad\n  DNS servers:\n    10.0.0.2 (stats)\n"},
		{"duplicate network", "NetId: 105\n  DNS servers:\n    192.168.0.1 (stats)\nNetId: 105\n"},
		{"oversized line", "NetId: 105\n" + strings.Repeat("x", 70<<10)},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got, err := rootParseNetworkDNS([]byte(test.dump), 105); err == nil || len(got) != 0 {
				t.Fatalf("unavailable DNS = %v, %v", got, err)
			}
		})
	}
	if got, err := rootParseNetworkDNS([]byte(rootSystemDNSDump), 0); !errors.Is(err, rootErrNoDefaultNetwork) || len(got) != 0 {
		t.Fatalf("no default network DNS = %v, %v", got, err)
	}
}

func TestRootSystemDNSSamplingCommands(t *testing.T) {
	commandErr := errors.New("command unavailable")
	for _, test := range []struct {
		name         string
		connectivity string
		fail         string
		wantCalls    []string
		wantErr      bool
	}{
		{"success", "Active default network: 105", "", []string{"connectivity", "dnsresolver"}, false},
		{"no network", "Active default network: none", "", []string{"connectivity"}, true},
		{"bad header", "missing header", "", []string{"connectivity"}, true},
		{"connectivity failure", "", "connectivity", []string{"connectivity"}, true},
		{"resolver failure", "Active default network: 105", "dnsresolver", []string{"connectivity", "dnsresolver"}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls []string
			got, err := rootSampleSystemDNS(context.Background(), func(ctx context.Context, path string, args ...string) ([]byte, error) {
				if path != "/system/bin/dumpsys" || len(args) != 1 || (args[0] != "connectivity" && args[0] != "dnsresolver") {
					t.Fatalf("unexpected command: %s %v", path, args)
				}
				calls = append(calls, args[0])
				if args[0] == test.fail {
					return nil, commandErr
				}
				if args[0] == "connectivity" {
					return []byte(test.connectivity), nil
				}
				return []byte(rootSystemDNSDump), nil
			})
			if !slices.Equal(calls, test.wantCalls) || (err != nil) != test.wantErr {
				t.Fatalf("sample = %v, %v, calls %v; want error=%v, calls %v", got, err, calls, test.wantErr, test.wantCalls)
			}
			if test.fail != "" && !errors.Is(err, commandErr) {
				t.Fatalf("lost command error: %v", err)
			}
			if !test.wantErr && (got.NetworkID != 105 || !slices.Equal(got.Servers, []string{"114.114.114.114", "192.168.0.1"})) {
				t.Fatalf("sample selected wrong DNS: %v", got)
			}
		})
	}
}

func TestRootSystemDNSRefresh(t *testing.T) {
	var state rootSystemDNSState
	var published [][]string
	publish := func(snapshot rootSystemDNSSnapshot) { published = append(published, slices.Clone(snapshot.Servers)) }
	for _, step := range []struct {
		name      string
		servers   []string
		err       error
		wantCount int
		want      []string
	}{
		{"initial failure", nil, errors.New("unavailable"), 0, nil},
		{"initialize", []string{"192.168.0.1", "fd00::53"}, nil, 1, []string{"192.168.0.1", "fd00::53"}},
		{"same addresses reordered", []string{"fd00::53", "192.168.0.1", "fd00::53"}, nil, 1, []string{"192.168.0.1", "fd00::53"}},
		{"transient failure retains DNS", nil, errors.New("unavailable"), 1, []string{"192.168.0.1", "fd00::53"}},
		{"new network", []string{"192.168.10.1"}, nil, 2, []string{"192.168.10.1"}},
		{"lost default network", nil, rootErrNoDefaultNetwork, 3, nil},
		{"still no network", nil, rootErrNoDefaultNetwork, 3, nil},
		{"network returns", []string{"192.168.0.1"}, nil, 4, []string{"192.168.0.1"}},
		{"no configured servers", nil, rootErrNoSystemDNS, 5, nil},
	} {
		t.Run(step.name, func(t *testing.T) {
			state.refresh(context.Background(), func(context.Context) (rootSystemDNSSnapshot, error) {
				return rootSystemDNSSnapshot{Servers: step.servers}, step.err
			}, publish)
			if len(published) != step.wantCount || !slices.Equal(state.servers, step.want) {
				t.Fatalf("published %v, current %v; want %d publications, current %v", published, state.servers, step.wantCount, step.want)
			}
		})
	}
}

func TestRootSystemDNSWatcherInitialRefreshAndCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var samples atomic.Int32
	entered := make(chan struct{})
	published := make(chan []string, 4)
	done := rootStartSystemDNSWatcher(ctx, func(ctx context.Context) (rootSystemDNSSnapshot, error) {
		if samples.Add(1) == 1 {
			return rootSystemDNSSnapshot{NetworkID: 105, Servers: []string{"192.168.0.1"}}, nil
		}
		close(entered)
		<-ctx.Done()
		return rootSystemDNSSnapshot{NetworkID: 106, Servers: []string{"192.168.10.1"}}, ctx.Err()
	}, func(snapshot rootSystemDNSSnapshot) { published <- snapshot.Servers }, nil, time.Millisecond)
	select {
	case got := <-published:
		if !slices.Equal(got, []string{"192.168.0.1"}) {
			t.Fatalf("initial DNS = %v", got)
		}
	default:
		t.Fatal("initial DNS was not published synchronously")
	}
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("watcher did not refresh")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("watcher did not stop its in-flight sample")
	}
	if len(published) != 0 || samples.Load() != 2 {
		t.Fatalf("watcher published after cancellation or sampled again: pending=%d, samples=%d", len(published), samples.Load())
	}
}

func TestRootSystemDNSNetworkChangesWithSameServers(t *testing.T) {
	var state rootSystemDNSState
	var published []uint64
	publish := func(snapshot rootSystemDNSSnapshot) { published = append(published, snapshot.NetworkID) }
	for _, step := range []struct {
		network uint64
		err     error
		want    int
	}{
		{105, nil, 1},
		{105, nil, 1},
		{106, nil, 2}, // Same DNS, but Android replaced the underlying network.
		{107, errors.New("temporary dumpsys failure"), 2},
		{0, rootErrNoDefaultNetwork, 3},
		{106, nil, 4},
	} {
		state.refresh(context.Background(), func(context.Context) (rootSystemDNSSnapshot, error) {
			return rootSystemDNSSnapshot{NetworkID: step.network, Servers: []string{"192.168.0.1"}}, step.err
		}, publish)
		if len(published) != step.want {
			t.Fatalf("network=%d error=%v: published %v, want %d events", step.network, step.err, published, step.want)
		}
	}
}

func TestRootSystemDNSWatcherRefreshOnWake(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wake := make(chan struct{}, 1)
	var samples atomic.Uint64
	published := make(chan uint64, 2)
	done := rootStartSystemDNSWatcher(ctx, func(context.Context) (rootSystemDNSSnapshot, error) {
		return rootSystemDNSSnapshot{NetworkID: samples.Add(1), Servers: []string{"192.168.0.1"}}, nil
	}, func(snapshot rootSystemDNSSnapshot) { published <- snapshot.NetworkID }, wake, time.Hour)
	if got := <-published; got != 1 {
		t.Fatalf("initial network = %d", got)
	}
	wake <- struct{}{}
	select {
	case got := <-published:
		if got != 2 {
			t.Fatalf("wake network = %d", got)
		}
	case <-time.After(time.Second):
		t.Fatal("wake did not bypass periodic DNS refresh interval")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("watcher did not exit")
	}
}

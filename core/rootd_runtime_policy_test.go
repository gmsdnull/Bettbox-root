//go:build bettboxd

package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"core/rootcontrol"
	"github.com/metacubex/mihomo/constant"
)

func rootPolicyIPs(ips ...string) []netip.Addr {
	out := make([]netip.Addr, 0, len(ips))
	for _, ip := range ips {
		out = append(out, netip.MustParseAddr(ip))
	}
	return out
}

func TestRootRuntimePolicyStrictValidation(t *testing.T) {
	valid := `{"smartAutoStop":true,"smartAutoStopNetworks":"192.168.001.10/24, GATEWAY:10.0.0.1, 172.16.0.0/12","dozeSuspend":false}`
	next, err := rootDecodeRuntimePolicy([]byte(valid))
	if err != nil || !next.SmartAutoStop || next.DozeSuspend || next.SmartAutoStopNetworks != "192.168.1.0/24,gateway:10.0.0.1,172.16.0.0/12" {
		t.Fatalf("valid policy: %+v, %v", next, err)
	}
	for _, raw := range []string{
		`null`, `[]`, `{}`, `true`, valid + `{}`,
		`{"smartAutoStop":true,"smartAutoStopNetworks":""}`,
		`{"smartAutoStop":null,"smartAutoStopNetworks":"","dozeSuspend":false}`,
		`{"smartAutoStop":false,"smartAutoStopNetworks":null,"dozeSuspend":false}`,
		`{"smartAutoStop":false,"smartAutoStopNetworks":[],"dozeSuspend":false}`,
		`{"smartAutoStop":"true","smartAutoStopNetworks":"","dozeSuspend":false}`,
		`{"SmartAutoStop":false,"smartAutoStopNetworks":"","dozeSuspend":false}`,
		`{"smartAutoStop":false,"smartAutoStop":true,"smartAutoStopNetworks":"","dozeSuspend":false}`,
		`{"smartAutoStop":false,"smartAutoStopNetworks":"","dozeSuspend":false,"command":"id"}`,
	} {
		if _, err := rootDecodeRuntimePolicy([]byte(raw)); err == nil {
			t.Errorf("accepted invalid object %s", raw)
		}
	}
	for _, rules := range []string{"::1", "10.1.2.256", "10.1.2", "10.1.2.-1", "1.2.3.4/33", "1.2.3.4/+1", "1.2.3.4/001", "1.2.3.4/24/1", "gateway:", "gateway:host", "gateway:::1", "192.168.1.1;id", strings.Repeat(" ", rootPolicyMaxRulesBytes+1), strings.Repeat("10.0.0.1,", 6)} {
		if _, err := rootNormalizeRuntimePolicy(rootRuntimePolicy{SmartAutoStopNetworks: rules}); err == nil {
			t.Errorf("accepted invalid rules %q", rules)
		}
	}
	for _, rules := range []string{"", "10.0.0.1", "0.0.0.0/0", "gateway:192.168.2.1/24", "1.1.1.1,2.2.2.2,3.3.3.3,4.4.4.4,5.5.5.5"} {
		if _, err := rootNormalizeRuntimePolicy(rootRuntimePolicy{SmartAutoStopNetworks: rules}); err != nil {
			t.Errorf("rejected valid rules %q: %v", rules, err)
		}
	}
}

func TestRootRuntimePolicyPersistenceAndBadState(t *testing.T) {
	d := rootNetworkTestDaemon(t)
	if err := d.loadRuntimePolicy(); err != nil || d.runtimePolicy != (rootRuntimePolicy{}) {
		t.Fatalf("legacy defaults: %+v, %v", d.runtimePolicy, err)
	}
	next := rootRuntimePolicy{SmartAutoStopNetworks: "gateway:192.168.1.1", DozeSuspend: true}
	if result, err := d.setRuntimePolicy(next); err != nil {
		t.Fatal(err)
	} else if _, ok := result.(*rootStatus); !ok {
		t.Fatalf("setter did not return rootStatus: %T", result)
	}
	if err := d.loadRuntimePolicy(); err != nil || d.runtimePolicy != next {
		t.Fatalf("reload: %+v, %v", d.runtimePolicy, err)
	}
	st, err := os.Lstat(d.runtimePolicyPath())
	if err != nil || !rootPrivate(st) {
		t.Fatalf("private policy: %v", err)
	}
	writer := rootRuntimePolicyWrite
	t.Cleanup(func() { rootRuntimePolicyWrite = writer })
	rootRuntimePolicyWrite = func(string, []byte) error { return os.ErrPermission }
	if _, err := d.setRuntimePolicy(rootRuntimePolicy{}); err == nil || rootPublicError(err).Code != "state_write_failed" || d.runtimePolicy != next {
		t.Fatalf("failed write changed policy: %+v, %v", d.runtimePolicy, err)
	}
	rootRuntimePolicyWrite = writer
	for _, raw := range []string{"{broken", `{"smartAutoStop":true}`, `{"smartAutoStop":true,"smartAutoStopNetworks":"::1","dozeSuspend":false}`, strings.Repeat(" ", 4097)} {
		if err := rootAtomicWrite(d.runtimePolicyPath(), []byte(raw)); err != nil {
			t.Fatal(err)
		}
		if err := d.loadRuntimePolicy(); err == nil || rootPublicError(err).Code != "state_invalid" || d.runtimePolicy != (rootRuntimePolicy{}) {
			t.Fatalf("bad state accepted: %+v, %v", d.runtimePolicy, err)
		}
	}
	if err := os.Remove(d.runtimePolicyPath()); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(d.runtimePolicyPath(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := d.loadRuntimePolicy(); err == nil {
		t.Fatal("accepted directory as saved policy")
	}
	if _, err := d.setRuntimePolicy(next); err == nil {
		t.Fatal("overwrote unsafe policy path")
	}
	if err := os.Remove(d.runtimePolicyPath()); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(d.home, "target")
	if err := os.WriteFile(target, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, d.runtimePolicyPath()); err == nil {
		if err := d.loadRuntimePolicy(); err == nil {
			t.Fatal("accepted symlink policy")
		}
		if _, err := d.setRuntimePolicy(next); err == nil {
			t.Fatal("replaced symlink policy")
		}
	} else if runtime.GOOS != "windows" {
		t.Fatal(err)
	}
}

func TestRootRuntimeNetworkMatchingAndKey(t *testing.T) {
	network := rootPhysicalNetwork{IPs: rootPolicyIPs("192.168.10.8", "10.2.0.4"), Gateways: rootPolicyIPs("192.168.10.1")}
	for rule, want := range map[string]bool{
		"192.168.10.8": true, "192.168.10.0/24": true, "10.0.0.0/8": true,
		"gateway:192.168.10.1": true, "gateway:192.168.10.0/24": true,
		"192.168.10.1": false, "gateway:192.168.10.8": false, "172.16.0.0/12": false, "": false,
	} {
		if got := network.matches(rule); got != want {
			t.Errorf("match %s = %v, wanted %v", rule, got, want)
		}
	}
	reordered := rootPhysicalNetwork{IPs: rootPolicyIPs("10.2.0.4", "192.168.10.8", "10.2.0.4"), Gateways: rootPolicyIPs("192.168.10.1", "192.168.10.1")}
	if network.key() != reordered.key() {
		t.Fatal("enumeration order or duplicates changed network key")
	}
	reordered.Gateways = rootPolicyIPs("192.168.10.254")
	if network.key() == reordered.key() {
		t.Fatal("gateway change did not change network key")
	}
	if (rootPhysicalNetwork{}).matches("0.0.0.0/0,gateway:0.0.0.0/0") {
		t.Fatal("empty LAN matched a rule")
	}
}

func TestRootPhysicalNetworkSampling(t *testing.T) {
	interfaces, addresses, routes := rootPolicyInterfaces, rootPolicyInterfaceAddrs, rootPolicyReadRoutes
	t.Cleanup(func() {
		rootPolicyInterfaces, rootPolicyInterfaceAddrs, rootPolicyReadRoutes = interfaces, addresses, routes
	})
	ifaces := []net.Interface{}
	for i, name := range []string{"lo", "tun0", "vpn0", "wg0", rootTunDevice, "rmnet_data0", "ccmni0", "pdp0", "wwan0", "v4-wlan0", "wlan0", "eth0"} {
		ifaces = append(ifaces, net.Interface{Index: i + 1, Name: name, Flags: net.FlagUp})
	}
	rootPolicyInterfaces = func() ([]net.Interface, error) { return ifaces, nil }
	rootPolicyInterfaceAddrs = func(iface net.Interface) ([]net.Addr, error) {
		ip := "10.20.0.2/24"
		if iface.Name == "wlan0" {
			ip = "192.168.10.8/24"
		}
		if iface.Name == "eth0" {
			ip = "172.16.0.4/24"
		}
		_, addr, _ := net.ParseCIDR(ip)
		addr.IP = net.ParseIP(strings.Split(ip, "/")[0])
		return []net.Addr{addr}, nil
	}
	rootPolicyReadRoutes = func(context.Context) ([]rootPhysicalRoute, error) {
		return []rootPhysicalRoute{
			{Interface: "wlan0", Gateway: netip.MustParseAddr("192.168.10.1")},
			{Interface: "rmnet_data0", Gateway: netip.MustParseAddr("10.20.0.1")},
			{Interface: "tun0", Gateway: netip.MustParseAddr("198.18.0.1")},
		}, nil
	}
	sample, err := rootSamplePhysicalNetwork(context.Background())
	if err != nil || sample.key() != "ips=172.16.0.4,192.168.10.8;gateways=192.168.10.1" {
		t.Fatalf("physical LAN sample: %+v, %v", sample, err)
	}
	ifaces = ifaces[:len(ifaces)-2] // Cellular remains, physical LAN is gone.
	sample, err = rootSamplePhysicalNetwork(context.Background())
	if err != nil || len(sample.IPs) != 0 || len(sample.Gateways) != 0 {
		t.Fatalf("cellular-only must be a successful empty LAN: %+v, %v", sample, err)
	}
	rootPolicyReadRoutes = func(context.Context) ([]rootPhysicalRoute, error) { return nil, os.ErrPermission }
	if _, err := rootSamplePhysicalNetwork(context.Background()); err == nil {
		t.Fatal("route failure fabricated a successful empty LAN")
	}
	rootPolicyInterfaces = func() ([]net.Interface, error) { return nil, os.ErrPermission }
	if _, err := rootSamplePhysicalNetwork(context.Background()); err == nil {
		t.Fatal("interface failure fabricated a successful empty LAN")
	}
}

func TestRootRuntimeRouteParsers(t *testing.T) {
	proc := "Iface\tDestination\tGateway\tFlags\tRefCnt\tUse\tMetric\tMask\tMTU\tWindow\tIRTT\n" +
		"wlan0 00000000 010AA8C0 0003 0 0 0 00000000 0 0 0\nwlan0 000AA8C0 00000000 0001 0 0 0 00FFFFFF 0 0 0\n"
	want := []rootPhysicalRoute{{Interface: "wlan0", Gateway: netip.MustParseAddr("192.168.10.1")}}
	if got, err := rootParseProcRoutes([]byte(proc)); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("proc route: %+v, %v", got, err)
	}
	android := "default via 192.168.10.1 dev wlan0 table 1019 proto static\n192.168.10.0/24 dev wlan0 table 1019\ndefault dev rmnet_data0 table 1020\nunreachable default table 250\n"
	if got, err := rootParseAndroidRoutes([]byte(android)); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Android table routes: %+v, %v", got, err)
	}
	for _, raw := range []string{"default via wrong dev wlan0", "default via 192.168.1.1", "default via"} {
		if _, err := rootParseAndroidRoutes([]byte(raw)); err == nil {
			t.Fatalf("accepted broken route %q", raw)
		}
	}
	if _, err := rootParseProcRoutes([]byte("Iface\tDestination\tGateway\ntruncated")); err == nil {
		t.Fatal("accepted truncated proc routes")
	}
}

type rootPolicyCalls struct{ opens, ups, pauses, resumes, connections int }

func rootPolicyTestDaemon(t *testing.T) (*rootDaemon, *rootPolicyCalls) {
	t.Helper()
	d := rootNetworkTestDaemon(t)
	if err := rootInitHome(d.home); err != nil {
		t.Fatal(err)
	}
	d.intent = rootIntent{Mode: "rule", Network: rootNetworkTPROXY}
	d.op = make(chan struct{}, 1)
	constant.SetHomeDir(d.home)
	calls := &rootPolicyCalls{}
	open, firewall, suspend, reconnect := rootRuntimeOpen, rootRuntimeFirewall, rootPolicySuspend, rootPolicyResumeConnections
	t.Cleanup(func() {
		rootRuntimeOpen, rootRuntimeFirewall, rootPolicySuspend, rootPolicyResumeConnections = open, firewall, suspend, reconnect
	})
	rootRuntimeOpen = func(d *rootDaemon) error {
		if !d.rt.ready {
			calls.opens++
		}
		d.rt.ready = true
		d.rt.failed.Store(false)
		return nil
	}
	rootRuntimeFirewall = func(d *rootDaemon, verb string) error {
		if verb == "up" {
			calls.ups++
		}
		return nil
	}
	rootPolicySuspend = func(mode int) bool {
		if mode == 2 {
			calls.pauses++
		} else if mode == 0 {
			calls.resumes++
		} else {
			t.Fatalf("wrong Doze mode %d", mode)
		}
		return true
	}
	rootPolicyResumeConnections = func() { calls.connections++ }
	t.Cleanup(func() { _ = d.stopRuntime() })
	if _, err := d.apply(rootPayload{YAML: "mode: rule\nrules: ['MATCH,DIRECT']\n", ProfileID: "policy-test"}, false); err != nil {
		t.Fatal(err)
	}
	d.network = "fixed-test-script"
	return d, calls
}

func rootPolicyObserve(d *rootDaemon, ips, gateways []netip.Addr, networkOK, deep, dozeOK bool, at time.Time) {
	d.policy.sample.Store(&rootPolicySample{At: at, Network: rootPhysicalNetwork{IPs: ips, Gateways: gateways}, NetworkOK: networkOK, DeepDoze: deep, DozeOK: dozeOK})
}

func TestRootRuntimeRetriesFailedRestore(t *testing.T) {
	d, calls := rootPolicyTestDaemon(t)
	d.intent.DesiredRunning = true
	attempts := 0
	rootRuntimeOpen = func(d *rootDaemon) error {
		attempts++
		if attempts == 1 {
			return errors.New("network is not ready yet")
		}
		d.rt.ready = true
		d.rt.failed.Store(false)
		return nil
	}

	d.restore()
	if attempts != 1 || d.rt.ready || calls.opens != 0 {
		t.Fatalf("initial restore unexpectedly succeeded: attempts=%d status=%+v", attempts, d.publish())
	}
	if d.last == nil {
		t.Fatal("failed restore did not publish an error")
	}

	d.checkRuntime()
	if attempts != 2 || !d.rt.ready || !d.rt.networkReady || d.last != nil {
		t.Fatalf("failed restore was not retried: attempts=%d status=%+v", attempts, d.publish())
	}
}

func TestRootSmartStopManualIntentAndRecovery(t *testing.T) {
	d, calls := rootPolicyTestDaemon(t)
	d.runtimePolicy = rootRuntimePolicy{SmartAutoStop: true, SmartAutoStopNetworks: "192.168.0.0/16"}
	rootPolicyObserve(d, rootPolicyIPs("10.0.0.2"), nil, true, false, false, time.Now())
	if err := d.start(); err != nil {
		t.Fatal(err)
	}
	rootPolicyObserve(d, rootPolicyIPs("192.168.1.2"), nil, true, false, false, time.Now())
	d.checkRuntime()
	if !d.policy.smartStopped || d.rt.ready || !d.intent.DesiredRunning || calls.opens != 1 {
		t.Fatalf("smart stop: %+v, %+v", d.publish(), calls)
	}
	rootPolicyObserve(d, nil, nil, false, false, false, time.Now())
	d.checkRuntime()
	if !d.policy.smartStopped || d.rt.ready || calls.opens != 1 {
		t.Fatal("sampling error resumed smart-stopped runtime")
	}
	rootPolicyObserve(d, nil, nil, true, false, false, time.Now()) // Cellular-only is a valid unmatched LAN.
	d.checkRuntime()
	if d.policy.smartStopped || !d.rt.ready || calls.opens != 2 {
		t.Fatalf("no-LAN recovery: %+v, %+v", d.publish(), calls)
	}
	rootPolicyObserve(d, rootPolicyIPs("192.168.1.2"), nil, true, false, false, time.Now())
	d.checkRuntime()
	if err := d.stop(); err != nil {
		t.Fatal(err)
	}
	rootPolicyObserve(d, nil, nil, true, false, false, time.Now())
	d.checkRuntime()
	saved, err := d.readIntent()
	if err != nil || saved.DesiredRunning || d.intent.DesiredRunning || d.rt.ready || d.policy.smartStopped || calls.opens != 2 {
		t.Fatalf("manual stop auto-resumed: %+v, %+v, %v", saved, calls, err)
	}
	if _, err := d.setRuntimePolicy(rootRuntimePolicy{}); err != nil || d.rt.ready {
		t.Fatalf("disabled policy restarted manually stopped core: %v", err)
	}
}

func TestRootSmartStartOverrideAndNetworkChange(t *testing.T) {
	d, calls := rootPolicyTestDaemon(t)
	d.runtimePolicy = rootRuntimePolicy{SmartAutoStop: true, SmartAutoStopNetworks: "192.168.0.0/16"}
	rootPolicyObserve(d, rootPolicyIPs("192.168.1.2", "192.168.1.3"), rootPolicyIPs("192.168.1.1"), true, false, false, time.Now())
	if err := d.start(); err != nil {
		t.Fatal(err)
	}
	if !d.policy.smartStopped || d.rt.ready || !d.intent.DesiredRunning || calls.opens != 0 {
		t.Fatal("first matching start acquired capture")
	}
	if err := d.start(); err != nil {
		t.Fatal(err)
	}
	if d.policy.smartStopped || !d.rt.ready || d.policy.overrideKey == "" || calls.opens != 1 {
		t.Fatalf("manual override failed: %+v", d.publish())
	}
	rootPolicyObserve(d, rootPolicyIPs("192.168.1.3", "192.168.1.2"), rootPolicyIPs("192.168.1.1"), true, false, false, time.Now())
	d.checkRuntime()
	if !d.rt.ready || d.policy.overrideKey == "" {
		t.Fatal("enumeration order released manual override")
	}
	rootPolicyObserve(d, rootPolicyIPs("192.168.2.2"), rootPolicyIPs("192.168.2.1"), true, false, false, time.Now())
	if err := d.start(); err != nil {
		t.Fatal(err)
	} // Repeat start before the background poll observes B.
	if d.rt.ready || !d.policy.smartStopped || d.policy.overrideKey != "" || calls.opens != 1 {
		t.Fatalf("repeat start overrode a new network: %+v", d.publish())
	}
	if _, err := d.setRuntimePolicy(rootRuntimePolicy{}); err != nil {
		t.Fatal(err)
	}
	if !d.rt.ready || d.policy.smartStopped || d.policy.overrideKey != "" || calls.opens != 2 {
		t.Fatalf("disable did not recover: %+v", d.publish())
	}
}

func TestRootPolicyRestoreApplyAndNetworkLifecycle(t *testing.T) {
	d, calls := rootPolicyTestDaemon(t)
	d.runtimePolicy = rootRuntimePolicy{SmartAutoStop: true, SmartAutoStopNetworks: "gateway:192.168.1.1"}
	d.intent.DesiredRunning = true
	if err := d.persist(d.intent); err != nil {
		t.Fatal(err)
	}
	rootPolicyObserve(d, rootPolicyIPs("192.168.1.2"), rootPolicyIPs("192.168.1.1"), true, false, false, time.Now())
	d.restore()
	if calls.opens != 0 || calls.ups != 0 || !d.policy.smartStopped || !d.intent.DesiredRunning {
		t.Fatalf("restore bypassed policy: %+v", d.publish())
	}
	if _, err := d.apply(rootPayload{YAML: "mode: global\nrules: ['MATCH,DIRECT']\n", ProfileID: "updated"}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := d.setNetwork(rootNetworkTUN); err != nil {
		t.Fatal(err)
	}
	options := d.networkOptions
	options.MTU = 1500
	if _, err := d.setNetworkOptions(options); err != nil {
		t.Fatal(err)
	}
	if calls.opens != 0 || calls.ups != 0 || !d.policy.smartStopped || d.rt.ready {
		t.Fatalf("configuration/network edit briefly started capture: %+v, %+v", d.publish(), calls)
	}
	rootPolicyObserve(d, nil, nil, true, false, false, time.Now())
	d.checkRuntime()
	if !d.rt.ready || calls.opens != 1 || calls.ups != 1 || d.intent.Network != rootNetworkTUN {
		t.Fatalf("updated config did not resume: %+v, %+v", d.publish(), calls)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	d.policy.ctx = ctx
	if err := d.startRuntime(); err == nil {
		t.Fatal("started after daemon cancellation")
	}
}

func TestRootPolicyUnknownSampleDefersRestore(t *testing.T) {
	d, calls := rootPolicyTestDaemon(t)
	d.runtimePolicy = rootRuntimePolicy{SmartAutoStop: true, SmartAutoStopNetworks: "10.0.0.0/8"}
	d.intent.DesiredRunning = true
	d.restore()
	if d.rt.ready || !d.policy.waiting || d.policy.smartStopped || calls.opens != 0 {
		t.Fatal("restore acquired capture without a reliable sample")
	}
	rootPolicyObserve(d, nil, nil, false, false, false, time.Now())
	d.checkRuntime()
	if d.rt.ready || !d.policy.waiting {
		t.Fatal("failed sample released pending restore")
	}
	rootPolicyObserve(d, nil, nil, true, false, false, time.Now())
	d.checkRuntime()
	if !d.rt.ready || d.policy.waiting || calls.opens != 1 {
		t.Fatal("valid empty sample did not release pending restore")
	}
}

func TestRootDeviceIdleParser(t *testing.T) {
	for _, test := range []struct {
		text        string
		deep, valid bool
	}{
		{"  mState=IDLE mLightState=ACTIVE\n mScreenOn=false mCharging=false\n", true, true},
		{"mState=IDLE_MAINTENANCE mScreenOn=false", false, true},
		{"mState=IDLE mScreenOn=true", false, true},
		{"mState=ACTIVE mScreenOn=false", false, true},
		{"mState=IDLE_PENDING mScreenOn=false", false, true},
		{"mLightState=IDLE mScreenOn=false", false, false},
		{"mState=IDLE mScreenOn=unknown", false, false},
		{"mState=IDLE mScreenOn=false mScreenOn=true", false, false},
		{"mState=IDLE mState=ACTIVE mScreenOn=false", false, false},
		{"mState=IDLE", false, false},
		{"mState=IDLE_EXTRA mScreenOn=false", false, false},
	} {
		deep, err := rootParseDeviceIdle([]byte(test.text))
		if deep != test.deep || (err == nil) != test.valid {
			t.Errorf("parse %q: deep=%v error=%v", test.text, deep, err)
		}
	}
}

func TestRootDozeConfirmationIdempotenceAndWake(t *testing.T) {
	for _, wake := range []string{"maintenance", "screen", "failure", "disable", "stop", "shutdown"} {
		t.Run(wake, func(t *testing.T) {
			d, calls := rootPolicyTestDaemon(t)
			d.runtimePolicy.DozeSuspend = true
			if err := d.start(); err != nil {
				t.Fatal(err)
			}
			first := time.Now().Add(-rootPolicyPoll)
			rootPolicyObserve(d, nil, nil, true, true, true, first)
			d.checkRuntime()
			d.checkRuntime()
			if calls.pauses != 0 {
				t.Fatal("Doze paused before a later confirmed observation")
			}
			rootPolicyObserve(d, nil, nil, true, true, true, first.Add(rootPolicyPoll))
			d.checkRuntime()
			d.checkRuntime()
			if calls.pauses != 1 || !d.policy.dozeSuspended.Load() || !d.rt.ready || !d.rt.networkReady || !d.intent.DesiredRunning {
				t.Fatalf("confirmed Doze changed capture/intent or repeated pause: %+v %+v", d.publish(), calls)
			}
			switch wake {
			case "maintenance", "screen":
				rootPolicyObserve(d, nil, nil, true, false, true, time.Now())
			case "failure":
				rootPolicyObserve(d, nil, nil, true, true, false, time.Now())
			case "disable":
				next := d.runtimePolicy
				next.DozeSuspend = false
				if _, err := d.setRuntimePolicy(next); err != nil {
					t.Fatal(err)
				}
			case "stop":
				if err := d.stop(); err != nil {
					t.Fatal(err)
				}
			case "shutdown":
				if err := d.setDozeSuspended(false); err != nil {
					t.Fatal(err)
				}
				rootPolicyObserve(d, nil, nil, true, false, true, time.Now())
			}
			d.checkRuntime()
			d.checkRuntime()
			if calls.pauses != 1 || calls.resumes != 1 || calls.connections != 1 || d.policy.dozeSuspended.Load() {
				t.Fatalf("wake was not idempotent: %+v", calls)
			}
		})
	}
}

func TestRootDozeConfigReplacementAndSmartStop(t *testing.T) {
	d, calls := rootPolicyTestDaemon(t)
	d.runtimePolicy = rootRuntimePolicy{DozeSuspend: true, SmartAutoStop: true, SmartAutoStopNetworks: "192.168.0.0/16"}
	rootPolicyObserve(d, nil, nil, true, true, true, time.Now().Add(-rootPolicyPoll))
	if err := d.start(); err != nil {
		t.Fatal(err)
	}
	rootPolicyObserve(d, nil, nil, true, true, true, time.Now())
	d.checkRuntime()
	if calls.pauses != 1 {
		t.Fatal("initial Doze was not confirmed")
	}
	if _, err := d.apply(rootPayload{YAML: "mode: rule\nrules: ['MATCH,DIRECT']\n", ProfileID: "new"}, false); err != nil {
		t.Fatal(err)
	}
	if !d.policy.dozeSuspended.Load() || calls.pauses != 2 || calls.resumes != 1 {
		t.Fatalf("replacement providers did not inherit confirmed Doze: %+v", calls)
	}
	rootPolicyObserve(d, rootPolicyIPs("192.168.1.2"), nil, true, true, true, time.Now())
	d.checkRuntime()
	if d.policy.dozeSuspended.Load() || !d.policy.smartStopped || d.rt.ready || calls.resumes != 2 {
		t.Fatalf("smart stop did not resume paused core tasks: %+v", calls)
	}
}

func TestRootRuntimePolicyRPCAndSamplingCancellation(t *testing.T) {
	d := rootNetworkTestDaemon(t)
	d.op = make(chan struct{}, 1)
	for _, capability := range []string{"getRuntimePolicy", "setRuntimePolicy"} {
		if !slices.Contains(rootCapabilities(), capability) {
			t.Fatalf("missing capability %s", capability)
		}
	}
	if _, err := d.rpc(context.Background(), rootcontrol.Request{Method: "getRuntimePolicy", Data: []byte(`{}`)}); err == nil {
		t.Fatal("getter accepted arguments")
	}
	value, err := d.rpc(context.Background(), rootcontrol.Request{Method: "getRuntimePolicy"})
	if err != nil || value != (rootRuntimePolicy{}) {
		t.Fatalf("getter: %+v, %v", value, err)
	}
	value, err = d.rpc(context.Background(), rootcontrol.Request{Method: "setRuntimePolicy", Data: []byte(`{"smartAutoStop":false,"smartAutoStopNetworks":"","dozeSuspend":false}`)})
	if err != nil {
		t.Fatal(err)
	}
	status, ok := value.(*rootStatus)
	if !ok {
		t.Fatalf("setter result %T", value)
	}
	encoded, _ := json.Marshal(status)
	if !strings.Contains(string(encoded), `"smartStopped":false`) || !strings.Contains(string(encoded), `"dozeSuspended":false`) {
		t.Fatal("missing policy status fields")
	}
	readNetwork, readDoze := rootPolicyReadNetwork, rootPolicyReadDoze
	t.Cleanup(func() { rootPolicyReadNetwork, rootPolicyReadDoze = readNetwork, readDoze })
	started := make(chan struct{})
	rootPolicyReadNetwork = func(ctx context.Context) (rootPhysicalNetwork, error) {
		close(started)
		<-ctx.Done()
		return rootPhysicalNetwork{}, ctx.Err()
	}
	rootPolicyReadDoze = func(context.Context) (bool, error) { return false, errors.New("no Android") }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); d.sampleRuntimePolicy(ctx, rootRuntimePolicy{SmartAutoStop: true}) }()
	<-started
	select {
	case d.op <- struct{}{}:
		<-d.op
	default:
		t.Fatal("system sampling held daemon operation lock")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("sampling ignored cancellation")
	}
}

func TestRootSmartResumeRetriesAndEmptyRulesRelease(t *testing.T) {
	d, calls := rootPolicyTestDaemon(t)
	d.runtimePolicy = rootRuntimePolicy{SmartAutoStop: true, SmartAutoStopNetworks: "10.0.0.0/8"}
	rootPolicyObserve(d, rootPolicyIPs("10.0.0.2"), nil, true, false, false, time.Now())
	if err := d.start(); err != nil {
		t.Fatal(err)
	}
	open := rootRuntimeOpen
	failed := false
	rootRuntimeOpen = func(d *rootDaemon) error {
		if !failed {
			failed = true
			return rootError("core_failed", "injected temporary listener failure")
		}
		return open(d)
	}
	rootPolicyObserve(d, nil, nil, true, false, false, time.Now())
	d.checkRuntime()
	if d.rt.ready || !d.policy.resumePending {
		t.Fatal("failed automatic resume lost recovery intent")
	}
	d.checkRuntime()
	if !d.rt.ready || d.policy.resumePending || calls.opens != 1 {
		t.Fatal("automatic resume did not retry")
	}
	rootPolicyObserve(d, rootPolicyIPs("10.0.0.2"), nil, true, false, false, time.Now())
	d.checkRuntime()
	rootPolicyObserve(d, nil, nil, false, false, false, time.Now())
	next := d.runtimePolicy
	next.SmartAutoStopNetworks = ""
	if _, err := d.setRuntimePolicy(next); err != nil {
		t.Fatal(err)
	}
	if !d.rt.ready || d.policy.smartStopped || calls.opens != 2 {
		t.Fatal("empty rules did not release stopped runtime")
	}
}

func TestRootRuntimePolicyRejectsPublicPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("host ownership shim; Unix mode enforcement is exercised on Linux/Android")
	}
	d := rootNetworkTestDaemon(t)
	data := []byte(`{"smartAutoStop":false,"smartAutoStopNetworks":"","dozeSuspend":false}`)
	if err := rootAtomicWrite(d.runtimePolicyPath(), data); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(d.runtimePolicyPath(), 0644); err != nil {
		t.Fatal(err)
	}
	if err := d.loadRuntimePolicy(); err == nil {
		t.Fatal("accepted public runtime policy")
	}
	if _, err := d.setRuntimePolicy(rootRuntimePolicy{}); err == nil {
		t.Fatal("overwrote non-private runtime policy")
	}
}

func TestRootSmartResumeSurvivesApplyCommitFailure(t *testing.T) {
	d, calls := rootPolicyTestDaemon(t)
	d.runtimePolicy = rootRuntimePolicy{SmartAutoStop: true, SmartAutoStopNetworks: "10.0.0.0/8"}
	rootPolicyObserve(d, rootPolicyIPs("10.0.0.2"), nil, true, false, false, time.Now())
	if err := d.start(); err != nil {
		t.Fatal(err)
	}
	previous := rootCloneIntent(d.intent)
	if !d.policy.smartStopped || d.rt.ready {
		t.Fatal("expected an automatic pause before replacing the configuration")
	}
	// Force only the active-intent commit to fail, after candidate startup.
	if err := os.Remove(d.statePath()); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(d.statePath(), 0700); err != nil {
		t.Fatal(err)
	}
	rootPolicyObserve(d, nil, nil, true, false, false, time.Now())
	_, err := d.apply(rootPayload{YAML: "mode: rule\nrules: ['MATCH,DIRECT']\n", ProfileID: "replacement"}, false)
	if err == nil || rootPublicError(err).Code != "state_write_failed" {
		t.Fatalf("expected a failed active-intent commit, got %v", err)
	}
	if d.rt.ready || !d.intent.DesiredRunning || !d.policy.resumePending || calls.opens != 1 || d.intent.Slot != previous.Slot {
		t.Fatalf("rollback lost the previous automatic recovery: %+v, %+v", d.publish(), calls)
	}
	if err := os.Remove(d.statePath()); err != nil {
		t.Fatal(err)
	}
	if err := d.persist(previous); err != nil {
		t.Fatal(err)
	}
	d.checkRuntime()
	if !d.rt.ready || !d.rt.networkReady || d.policy.resumePending || calls.opens != 2 || d.intent.ProfileID != previous.ProfileID {
		t.Fatalf("previous configuration did not automatically recover: %+v, %+v", d.publish(), calls)
	}
}

//go:build bettboxd

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Only fixed local system sources are sampled. No RPC can supply a command,
// executable, interface filter, route table or dumpsys service name.
var rootPolicyInterfaces = net.Interfaces
var rootPolicyInterfaceAddrs = func(iface net.Interface) ([]net.Addr, error) { return iface.Addrs() }
var rootPolicyReadRoutes = rootReadPhysicalRoutes
var rootPolicyReadNetwork = rootSamplePhysicalNetwork
var rootPolicyReadDoze = rootSampleDeviceIdle

type rootPhysicalRoute struct {
	Interface string
	Gateway   netip.Addr
}

func rootLANInterface(iface net.Interface) bool {
	if iface.Flags&net.FlagUp == 0 || iface.Flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 {
		return false
	}
	name := strings.ToLower(iface.Name)
	if name == rootTunDevice {
		return false
	}
	for _, prefix := range []string{
		"lo", "tun", "tap", "utun", "vpn", "wg", "ipsec", "ppp", "ip6tnl", "sit", "gre", "vti", "dummy", "ifb", "veth", "docker", "clat", "v4-",
		"clash", "mihomo", "bettbox", "tailscale", "zerotier", "zt", "xfrm", "ip_vti",
		"rmnet", "rev_rmnet", "ccmni", "ccemni", "pdp", "wwan", "wlan_ims", "r_rmnet", "seth", "vnet", "ccinet", "vsim", "sipa",
	} {
		if strings.HasPrefix(name, prefix) {
			return false
		}
	}
	return true
}

func rootSamplePhysicalNetwork(ctx context.Context) (rootPhysicalNetwork, error) {
	var sample rootPhysicalNetwork
	ifaces, err := rootPolicyInterfaces()
	if err != nil {
		return sample, err
	}
	lan := map[string]bool{}
	for _, iface := range ifaces {
		if err := ctx.Err(); err != nil {
			return rootPhysicalNetwork{}, err
		}
		if !rootLANInterface(iface) {
			continue
		}
		addresses, err := rootPolicyInterfaceAddrs(iface)
		if err != nil {
			return rootPhysicalNetwork{}, err
		}
		for _, address := range addresses {
			prefix, err := netip.ParsePrefix(address.String())
			if err != nil {
				return rootPhysicalNetwork{}, errors.New("invalid system interface address")
			}
			ip := prefix.Addr().Unmap()
			if prefix.Addr().Is4In6() {
				continue
			}
			if ip.Is4() && !ip.IsLoopback() && !ip.IsUnspecified() && !ip.IsMulticast() {
				sample.IPs = append(sample.IPs, ip)
				lan[iface.Name] = true
			}
		}
	}
	routes, err := rootPolicyReadRoutes(ctx)
	if err != nil {
		return rootPhysicalNetwork{}, err
	}
	for _, route := range routes {
		if lan[route.Interface] && route.Gateway.Is4() && !route.Gateway.IsLoopback() && !route.Gateway.IsUnspecified() && !route.Gateway.IsMulticast() {
			sample.Gateways = append(sample.Gateways, route.Gateway)
		}
	}
	return sample, ctx.Err()
}

func rootParseProcRoutes(data []byte) ([]rootPhysicalRoute, error) {
	scanner := bufio.NewScanner(bytes.NewReader(data))
	if !scanner.Scan() || !strings.HasPrefix(scanner.Text(), "Iface\tDestination\tGateway") {
		return nil, errors.New("invalid system route header")
	}
	var routes []rootPhysicalRoute
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 11 {
			return nil, errors.New("invalid system route row")
		}
		destination, err1 := strconv.ParseUint(fields[1], 16, 32)
		gateway, err2 := strconv.ParseUint(fields[2], 16, 32)
		flags, err3 := strconv.ParseUint(fields[3], 16, 32)
		mask, err4 := strconv.ParseUint(fields[7], 16, 32)
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
			return nil, errors.New("invalid system route value")
		}
		if destination == 0 && mask == 0 && flags&3 == 3 { // RTF_UP | RTF_GATEWAY
			var ip [4]byte
			binary.LittleEndian.PutUint32(ip[:], uint32(gateway))
			routes = append(routes, rootPhysicalRoute{Interface: fields[0], Gateway: netip.AddrFrom4(ip)})
		}
	}
	return routes, scanner.Err()
}

func rootParseAndroidRoutes(data []byte) ([]rootPhysicalRoute, error) {
	var routes []rootPhysicalRoute
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 0 || (fields[0] != "default" && fields[0] != "0.0.0.0/0") {
			continue
		}
		var route rootPhysicalRoute
		for i := 1; i < len(fields); i++ {
			switch fields[i] {
			case "via", "dev":
				key := fields[i]
				i++
				if i == len(fields) {
					return nil, errors.New("invalid Android default route")
				}
				if key == "dev" {
					route.Interface = fields[i]
				} else {
					var ok bool
					route.Gateway, ok = rootParseIPv4(fields[i])
					if !ok {
						return nil, errors.New("invalid Android route gateway")
					}
				}
			}
		}
		if route.Gateway.IsValid() {
			if route.Interface == "" {
				return nil, errors.New("missing Android route interface")
			}
			routes = append(routes, route)
		}
	}
	return routes, scanner.Err()
}

// Bound subprocess output and execution independently. In particular, a failed
// dumpsys must not retain d.op or keep daemon shutdown waiting on Android.
type rootPolicyOutput struct{ buffer bytes.Buffer }

func (out *rootPolicyOutput) Write(p []byte) (int, error) {
	if out.buffer.Len()+len(p) > 512<<10 {
		return 0, errors.New("system sample is too large")
	}
	return out.buffer.Write(p)
}

func rootReadPolicyCommand(ctx context.Context, path string, args ...string) ([]byte, error) {
	timed, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	cmd := exec.CommandContext(timed, path, args...)
	cmd.WaitDelay = 100 * time.Millisecond
	var out rootPolicyOutput
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return out.buffer.Bytes(), nil
}

func rootReadPhysicalRoutes(ctx context.Context) ([]rootPhysicalRoute, error) {
	if runtime.GOOS == "android" {
		// Android puts each physical network's default route in a separate
		// table. /proc/net/route alone misses those tables on current devices.
		data, err := rootReadPolicyCommand(ctx, "/system/bin/ip", "-4", "route", "show", "table", "all")
		if err != nil {
			return nil, err
		}
		return rootParseAndroidRoutes(data)
	}
	if runtime.GOOS != "linux" {
		return nil, errors.New("physical route sampling requires Linux or Android")
	}
	f, err := os.Open("/proc/net/route")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, (512<<10)+1))
	if err != nil || len(data) > 512<<10 {
		return nil, errors.New("cannot read system routes")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return rootParseProcRoutes(data)
}

func rootParseDeviceIdle(data []byte) (bool, error) {
	values := map[string]string{}
	for _, field := range strings.Fields(string(data)) {
		key, value, ok := strings.Cut(field, "=")
		if !ok || (key != "mState" && key != "mScreenOn") {
			continue
		}
		if _, duplicate := values[key]; duplicate {
			return false, errors.New("ambiguous deviceidle state")
		}
		values[key] = value
	}
	if values["mScreenOn"] != "true" && values["mScreenOn"] != "false" {
		return false, errors.New("missing deviceidle screen state")
	}
	switch values["mState"] {
	case "ACTIVE", "INACTIVE", "IDLE_PENDING", "SENSING", "LOCATING", "IDLE", "IDLE_MAINTENANCE", "QUICK_DOZE_DELAY":
	default:
		return false, errors.New("unknown deviceidle state")
	}
	return values["mState"] == "IDLE" && values["mScreenOn"] == "false", nil
}

func rootSampleDeviceIdle(ctx context.Context) (bool, error) {
	data, err := rootReadPolicyCommand(ctx, "/system/bin/dumpsys", "deviceidle")
	if err != nil {
		return false, err
	}
	return rootParseDeviceIdle(data)
}

func (d *rootDaemon) sampleRuntimePolicy(ctx context.Context, policy rootRuntimePolicy) {
	sample := &rootPolicySample{At: time.Now()}
	// Network and Doze failures are independent. A failed network read cannot
	// fabricate an unmatched LAN; a failed Doze read always allows waking.
	if policy.SmartAutoStop {
		var err error
		sample.Network, err = rootPolicyReadNetwork(ctx)
		sample.NetworkOK = err == nil
	}
	if policy.DozeSuspend && ctx.Err() == nil {
		var err error
		sample.DeepDoze, err = rootPolicyReadDoze(ctx)
		sample.DozeOK = err == nil
	}
	if ctx.Err() != nil {
		return
	}
	for {
		previous := d.policy.sample.Load()
		if previous != nil && previous.At.After(sample.At) {
			return
		}
		if d.policy.sample.CompareAndSwap(previous, sample) {
			return
		}
	}
}

func (d *rootDaemon) samplePolicyForRequest(ctx context.Context, method string, next *rootRuntimePolicy) {
	switch method {
	case "start", "applyConfig", "setNetwork", "setNetworkOptions", "setRuntimePolicy":
	default:
		return
	}
	var policy rootRuntimePolicy
	if current := d.policy.config.Load(); current != nil {
		policy = *current
	}
	if next != nil {
		policy = *next
	}
	if policy.SmartAutoStop || policy.DozeSuspend {
		d.sampleRuntimePolicy(ctx, policy)
	}
}

func (d *rootDaemon) watchRuntimePolicy(ctx context.Context) {
	tick := time.NewTicker(rootPolicyPoll)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if current := d.policy.config.Load(); current != nil && (current.SmartAutoStop || current.DozeSuspend) {
			d.sampleRuntimePolicy(ctx, *current)
		}
		select {
		case <-ctx.Done():
			return
		case d.policy.wake <- struct{}{}:
		default:
		}
	}
}

//go:build bettboxd

package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"log"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
)

var (
	rootErrNoDefaultNetwork = errors.New("no active default network")
	rootErrNoSystemDNS      = errors.New("default network has no usable DNS servers")
	rootSystemDNSExcluded   = [...]netip.Prefix{
		netip.MustParsePrefix("198.18.0.0/15"),
		netip.MustParsePrefix("fdfe:dcba:9876::/126"),
		netip.MustParsePrefix("2001:2::/48"),
	}
)

func rootParseDefaultNetwork(data []byte) (uint64, error) {
	const header = "Active default network:"
	var value string
	found := false
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, header) {
			continue
		}
		if found {
			return 0, errors.New("ambiguous active default network")
		}
		found = true
		value = strings.TrimSpace(strings.TrimPrefix(line, header))
	}
	if err := scanner.Err(); err != nil {
		return 0, err
	}
	if !found {
		return 0, errors.New("active default network header unavailable")
	}
	switch value {
	case "none", "null", "0", "-1":
		return 0, rootErrNoDefaultNetwork
	}
	netID, err := strconv.ParseUint(value, 10, 32)
	if err != nil || netID == 0 {
		return 0, errors.New("invalid active default network")
	}
	return netID, nil
}

// Only address rows nested under the selected NetId's DNS servers header are
// eligible. In particular, private DNS statistics and IMS networks are not DNS
// sources for the daemon, and private LAN addresses remain valid sources.
func rootParseNetworkDNS(data []byte, netID uint64) ([]string, error) {
	if netID == 0 {
		return nil, rootErrNoDefaultNetwork
	}
	var servers []string
	seen := map[netip.Addr]bool{}
	selected, found, inDNS := false, false, false
	networkIndent, dnsIndent := 0, 0
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		raw := scanner.Text()
		line := strings.TrimSpace(raw)
		indent := len(raw) - len(strings.TrimLeft(raw, " \t"))
		if strings.HasPrefix(line, "NetId:") {
			id, err := strconv.ParseUint(strings.TrimSpace(strings.TrimPrefix(line, "NetId:")), 10, 32)
			if err != nil || id == 0 {
				return nil, errors.New("invalid DNS network section")
			}
			selected, inDNS = id == netID, false
			networkIndent = indent
			if selected {
				if found {
					return nil, errors.New("ambiguous DNS network section")
				}
				found = true
			}
			continue
		}
		if !selected || line == "" {
			continue
		}
		if indent <= networkIndent {
			selected, inDNS = false, false
			continue
		}
		if strings.HasPrefix(line, "DNS servers:") {
			inDNS, dnsIndent = true, indent
			continue
		}
		if !inDNS {
			continue
		}
		if indent <= dnsIndent {
			inDNS = false
			continue
		}
		fields := strings.Fields(line)
		addr, err := netip.ParseAddr(fields[0])
		if err != nil {
			continue
		}
		addr = addr.Unmap()
		ip := addr.WithZone("")
		if ip.IsLoopback() || (!ip.IsGlobalUnicast() && !ip.IsLinkLocalUnicast()) {
			continue
		}
		if slices.ContainsFunc(rootSystemDNSExcluded[:], func(prefix netip.Prefix) bool { return prefix.Contains(ip) }) || seen[addr] {
			continue
		}
		seen[addr] = true
		servers = append(servers, addr.String())
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if !found {
		return nil, errors.New("default network DNS section unavailable")
	}
	if len(servers) == 0 {
		return nil, rootErrNoSystemDNS
	}
	slices.Sort(servers)
	return servers, nil
}

type rootSystemDNSSnapshot struct {
	NetworkID uint64
	Servers   []string
}

// The command and service names are fixed here; no profile or RPC can supply
// an executable or command argument. The Android caller supplies the bounded
// rootReadPolicyCommand implementation, while host tests supply dump fixtures.
func rootSampleSystemDNS(ctx context.Context, read func(context.Context, string, ...string) ([]byte, error)) (snapshot rootSystemDNSSnapshot, err error) {
	connectivity, err := read(ctx, "/system/bin/dumpsys", "connectivity")
	if err != nil {
		return snapshot, err
	}
	snapshot.NetworkID, err = rootParseDefaultNetwork(connectivity)
	if err != nil {
		return snapshot, err
	}
	resolver, err := read(ctx, "/system/bin/dumpsys", "dnsresolver")
	if err != nil {
		return snapshot, err
	}
	snapshot.Servers, err = rootParseNetworkDNS(resolver, snapshot.NetworkID)
	return snapshot, err
}

type rootSystemDNSSampler func(context.Context) (rootSystemDNSSnapshot, error)

type rootSystemDNSState struct {
	servers     []string
	networkID   uint64
	initialized bool
}

func (s *rootSystemDNSState) refresh(ctx context.Context, sample rootSystemDNSSampler, publish func(rootSystemDNSSnapshot)) {
	if ctx.Err() != nil {
		return
	}
	snapshot, err := sample(ctx)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		if !errors.Is(err, rootErrNoDefaultNetwork) && !errors.Is(err, rootErrNoSystemDNS) {
			// A transient command/format failure must not tear down capture or
			// overwrite the last successful sample with guessed DNS servers.
			return
		}
		snapshot.Servers = nil
	}
	servers := slices.Clone(snapshot.Servers)
	slices.Sort(servers)
	servers = slices.Compact(servers)
	if s.initialized && s.networkID == snapshot.NetworkID && slices.Equal(s.servers, servers) {
		return
	}
	s.servers, s.networkID, s.initialized = slices.Clone(servers), snapshot.NetworkID, true
	snapshot.Servers = servers
	publish(snapshot)
	log.Printf("system network/DNS updated: network=%d servers=%d", snapshot.NetworkID, len(servers))
}

// The initial refresh completes before returning to the daemon's restore path.
// Cancellation also interrupts any bounded Android command already in flight.
func rootStartSystemDNSWatcher(ctx context.Context, sample rootSystemDNSSampler, publish func(rootSystemDNSSnapshot), wake <-chan struct{}, interval time.Duration) <-chan struct{} {
	var state rootSystemDNSState
	state.refresh(ctx, sample, publish)
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(interval)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			case <-wake:
			}
			state.refresh(ctx, sample, publish)
		}
	}()
	return done
}

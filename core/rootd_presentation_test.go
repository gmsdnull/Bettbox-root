//go:build bettboxd

package main

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"core/rootcontrol"
	"core/state"
	"core/toolbox"
	"github.com/metacubex/mihomo/component/process"
	"github.com/metacubex/mihomo/constant"
)

func TestRootStatisticsPreferencesPersistWithoutStartingCapture(t *testing.T) {
	home := rootTestTempDir(t)
	if err := rootInitHome(home); err != nil {
		t.Fatal(err)
	}
	previous := *state.CurrentState
	defer func() {
		*state.CurrentState = previous
		toolbox.ConfigureTrafficStats(previous.TrafficStats, previous.CurrentProfileName)
	}()
	toolbox.InitTrafficStats(home)
	daemon := &rootDaemon{home: home, intent: rootIntent{ProfileName: "active-profile"}}
	data := json.RawMessage(`{"only-statistics-proxy":true,"current-profile-name":"unrelated-local-profile","traffic-stats":{"enable":true,"detail":true,"retention-days":7,"tz-offset":480}}`)
	if value, err := daemon.setPresentationState(data); err != nil || value != true {
		t.Fatalf("set preferences: %v", err)
	}
	if daemon.rt.ready || daemon.intent.DesiredRunning {
		t.Fatal("statistics preferences started capture")
	}
	if state.CurrentState.CurrentProfileName != "active-profile" || !state.CurrentState.OnlyStatisticsProxy || !state.CurrentState.TrafficStats.Enable {
		t.Fatal("preferences did not reach the running statistics collector")
	}
	state.CurrentState.OnlyStatisticsProxy = false
	if err := daemon.loadPresentationState(); err != nil || !state.CurrentState.OnlyStatisticsProxy {
		t.Fatalf("preferences did not survive reload: %v", err)
	}
	if _, err := daemon.setPresentationState(json.RawMessage(`{"vpn-props":{"enable":true}}`)); err == nil {
		t.Fatal("VPN lifecycle preferences accepted")
	}
	if _, err := daemon.setPresentationState(json.RawMessage(`{"traffic-stats":{"retention-days":-1}}`)); err == nil {
		t.Fatal("unbounded statistics preferences accepted")
	}
}

func TestRootProcessPackageNames(t *testing.T) {
	packages := parseRootProcessPackages(strings.NewReader("example.one 10055 0 /data/user/0/example.one\ninvalid\nexample.two 10056 0 /data/user/0/example.two\nshared.uid 10055 0 /data/user/0/shared.uid\nbad.uid -1\nroot.uid 0\n"))
	if len(packages) != 2 || packages[10055] != "example.one" || packages[10056] != "example.two" {
		t.Fatalf("unexpected UID mapping: %v", packages)
	}
}

func TestRootPreservesProcessAndSafeGeodataSettings(t *testing.T) {
	home := rootTestTempDir(t)
	if err := rootInitHome(home); err != nil {
		t.Fatal(err)
	}
	oldHome := constant.Path.HomeDir()
	constant.SetHomeDir(home)
	defer constant.SetHomeDir(oldHome)
	daemon := &rootDaemon{home: home}
	slot, prepared, err := daemon.stage(rootPayload{YAML: "find-process-mode: always\ngeox-url:\n  mmdb: https://example.test/geoip.metadb\nrules: ['MATCH,DIRECT']\n"})
	if err != nil {
		t.Fatal(err)
	}
	defer closeRootProviders(prepared.cfg)
	defer os.RemoveAll(daemon.slotDir(slot))
	if prepared.raw.FindProcessMode != process.FindProcessAlways || prepared.raw.GeoXUrl.Mmdb != "https://example.test/geoip.metadb" {
		t.Fatal("original process lookup or geodata source was silently discarded")
	}
	if _, _, err := daemon.stage(rootPayload{YAML: "geox-url:\n  mmdb: file:///data/adb/bettbox/state/token\nrules: ['MATCH,DIRECT']\n"}); err == nil {
		t.Fatal("geodata source accepted a local root path")
	}
}

func TestRootProviderUploadPersistsInOwnedSlotAndRollsBack(t *testing.T) {
	home := rootTestTempDir(t)
	if err := rootInitHome(home); err != nil {
		t.Fatal(err)
	}
	oldHome := constant.Path.HomeDir()
	constant.SetHomeDir(home)
	defer constant.SetHomeDir(oldHome)
	daemon := &rootDaemon{home: home, intent: rootIntent{Mode: "rule"}}
	defer func() {
		_ = daemon.stopRuntime()
		if daemon.rt.prepared != nil {
			closeRootProviders(daemon.rt.prepared.cfg)
		}
	}()
	original := "proxies:\n  - {name: initial, type: socks5, server: 127.0.0.1, port: 18083}\n"
	_, err := daemon.apply(rootPayload{
		YAML:  "proxy-providers:\n  example: {type: file, path: providers/example.yaml}\nproxy-groups:\n  - {name: GROUP, type: select, use: [example]}\nrules: ['MATCH,GROUP']\n",
		Files: map[string]string{"providers/example.yaml": base64.StdEncoding.EncodeToString([]byte(original))},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	_ = handleGetExternalProviders()
	provider := externalProviders["example"]
	info, err := toExternalProvider(provider)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(filepath.Clean(info.Path), filepath.Clean(daemon.slotDir(daemon.intent.Slot))) {
		t.Fatal("provider escaped its owned slot")
	}
	updated := "proxies:\n  - {name: changed, type: socks5, server: 127.0.0.1, port: 18084}\n"
	request := func(content string) error {
		body, _ := json.Marshal(map[string]string{"providerName": "example", "data": content})
		_, err := daemon.sideLoadProvider(t.Context(), rootcontrol.Request{Method: "sideLoadExternalProvider", Data: rootTestString(string(body))})
		return err
	}
	if err := request(updated); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(info.Path)
	if err != nil || string(content) != updated {
		t.Fatalf("uploaded provider was not saved: %v", err)
	}
	if err := request("[invalid provider"); err == nil {
		t.Fatal("invalid provider accepted")
	}
	content, _ = os.ReadFile(info.Path)
	if string(content) != updated {
		t.Fatal("failed provider upload destroyed the previous cache")
	}
}

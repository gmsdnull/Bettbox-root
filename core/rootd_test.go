//go:build bettboxd

package main

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"core/rootcontrol"
	"github.com/metacubex/mihomo/constant"
)

func TestRootConfigTransactionAndDisconnect(t *testing.T) {
	home := t.TempDir()
	if e := os.Chmod(home, 0700); e != nil {
		t.Fatal(e)
	}
	if e := rootInitHome(home); e != nil {
		t.Fatal(e)
	}
	token, e := rootEnsureToken(home, false)
	if e != nil {
		t.Fatal(e)
	}
	key, _ := hex.DecodeString(token)
	constant.SetHomeDir(home)
	d := &rootDaemon{home: home, id: "root-test", op: make(chan struct{}, 1), intent: rootIntent{Mode: "rule"}}
	d.publish()
	defer d.stopRuntime()
	invoke := func(method string, data any) rootcontrol.Response {
		server, client := net.Pipe()
		done := make(chan struct{})
		go func() { defer close(done); defer server.Close(); d.handleConnection(context.Background(), server) }()
		defer func() { _ = client.Close(); <-done }()
		s, e := rootcontrol.Dial(client, key, method, data)
		if e != nil {
			t.Fatal(e)
		}
		r, e := s.Receive()
		if e != nil {
			t.Fatal(e)
		}
		return r
	}
	want := func(r rootcontrol.Response, code string) {
		t.Helper()
		if r.OK || r.Error == nil || r.Error.Code != code {
			t.Fatalf("wanted %s, got %#v", code, r)
		}
	}
	want(invoke("shutdown", nil), "unsupported_method")
	for _, p := range []string{"/data/adb/bettbox/state/token", "providers/../token", "providers\\token", "../escape"} {
		want(invoke("validateConfig", rootPayload{YAML: "rules: ['MATCH,DIRECT']", Files: map[string]string{p: "eA=="}}), "path_forbidden")
	}
	ok := invoke("applyConfig", rootPayload{YAML: "mode: rule\nrules: ['MATCH,DIRECT']\n", ProfileID: "owned"})
	if !ok.OK {
		t.Fatalf("apply failed: %v", ok.Error)
	}
	if _, err := os.Stat(filepath.Join(d.slotDir(d.intent.Slot), "profile.yaml")); err != nil {
		t.Fatal(err)
	}
	if ok = invoke("start", nil); !ok.OK {
		t.Fatalf("start failed: %v", ok.Error)
	}
	started := d.snapshot.Load()
	if !started.CoreReady || started.NetworkReady || !started.DesiredRunning {
		t.Fatalf("bad explicit status: %+v", started)
	}
	// The apply is structurally valid but the provider fails on initialization.
	bad := rootPayload{YAML: "proxy-providers:\n  invalid: {type: file, path: providers/bad.yaml}\nrules: ['MATCH,DIRECT']\n",
		Files: map[string]string{"providers/bad.yaml": base64.StdEncoding.EncodeToString([]byte("[not a provider"))}}
	want(invoke("applyConfig", bad), "provider_failed")
	want(invoke("applyConfig", rootPayload{YAML: "[:broken"}), "config_invalid")
	if got := d.snapshot.Load(); !got.CoreReady || got.Revision != started.Revision || got.InstanceID != started.InstanceID || got.RunningSince != started.RunningSince {
		t.Fatalf("old runtime not restored: %+v", got)
	}
	if ok = invoke("status", nil); !ok.OK {
		t.Fatalf("reconnect: %v", ok.Error)
	}
	c, e := net.DialTimeout("tcp", "127.0.0.1:17980", time.Second)
	if e != nil {
		t.Fatalf("detach closed proxy: %v", e)
	}
	_ = c.Close()
	if ok = invoke("stop", nil); !ok.OK {
		t.Fatalf("stop failed: %v", ok.Error)
	}
	if ok = invoke("stop", nil); !ok.OK {
		t.Fatalf("repeat stop failed: %v", ok.Error)
	}
	s, e := d.readIntent()
	if e != nil || s.DesiredRunning || s.Revision != 1 {
		t.Fatalf("saved state: %+v (%v)", s, e)
	}
	if _, e := json.Marshal(d.snapshot.Load()); e != nil {
		t.Fatal(e)
	}
}

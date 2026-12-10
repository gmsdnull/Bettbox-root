package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/metacubex/mihomo/config"
	C "github.com/metacubex/mihomo/constant"
)

func TestProxyDialersValidateExternalProviderBeforeSave(t *testing.T) {
	for _, vehicle := range []string{"http", "file"} {
		for _, tc := range []struct {
			name      string
			inherited string
			front     string
			wantError string
		}{
			{"valid", "", "A", ""},
			{"inherited-cycle", ", dialer-proxy: B", "A", "circular"},
			{"missing-front", "", "missing", "not found"},
		} {
			t.Run(vehicle+"/"+tc.name, func(t *testing.T) {
				dir := rootTestTempDir(t)
				previous := C.Path.HomeDir()
				C.SetHomeDir(dir)
				defer C.SetHomeDir(previous)
				payload := fmt.Sprintf("proxies:\n  - {name: A, type: socks5, server: 127.0.0.1, port: 1080%s}\n  - {name: B, type: socks5, server: 127.0.0.1, port: 2080}\n", tc.inherited)
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					_, _ = w.Write([]byte(payload))
				}))
				defer server.Close()
				if vehicle == "file" {
					if err := os.WriteFile(filepath.Join(dir, "nodes.yaml"), []byte(payload), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				profile := fmt.Sprintf("proxy-providers:\n  source:\n    type: %s\n    url: %s\n    path: ./nodes.yaml\n    health-check: {enable: false}\nproxy-groups:\n  - {name: Out, type: select, use: [source]}\nrules:\n  - MATCH,Out\n", vehicle, server.URL)
				path := filepath.Join(dir, "profile.yaml")
				if err := os.WriteFile(path, []byte(profile), 0o600); err != nil {
					t.Fatal(err)
				}
				choices, _ := json.Marshal(map[string]any{"proxy-dialers": map[string]string{"B": tc.front}})
				setup := defaultSetupParams()
				setup.ProfilePath = path
				setup.Patch = patchParams(t, string(choices))
				setup.Patch.ProvidersPath = dir
				message := handleValidateConfig(&ValidateConfigParams{Setup: setup})
				if tc.wantError == "" && message != "" || tc.wantError != "" && !strings.Contains(message, tc.wantError) {
					t.Fatalf("validation = %q, want %q", message, tc.wantError)
				}
				cachePath := filepath.Join(dir, "nodes.yaml")
				if vehicle == "http" {
					cachePath = providerFilePath(dir, "proxies", server.URL)
				}
				cached, err := os.ReadFile(cachePath)
				if err != nil || string(cached) != payload {
					t.Fatalf("validation changed the provider source: %v", err)
				}
			})
		}
	}
}

func TestProxyDialersValidateEffectiveGroupMembers(t *testing.T) {
	for _, tc := range []struct {
		name      string
		options   string
		wantCycle bool
	}{
		{"included-landing", "filter: '^B$'", true},
		{"filtered-landing", "filter: '^C$'", false},
		{"excluded-landing", "filter: '^(B|C)$', exclude-filter: '^B$'", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := parsePatchProfile(t, fmt.Sprintf(`proxies:
  - {name: A, type: socks5, server: 127.0.0.1, port: 1080, dialer-proxy: Exit}
  - {name: B, type: socks5, server: 127.0.0.1, port: 2080}
  - {name: C, type: socks5, server: 127.0.0.1, port: 3080}
proxy-groups:
  - {name: Exit, type: select, include-all-proxies: true, %s}
  - {name: Visible, type: select, proxies: [A, B, C]}
rules: ["MATCH,Visible"]
`, tc.options))
			if err := patchProxyDialers(raw, map[string]string{"B": "A"}); err != nil {
				t.Fatal(err)
			}
			_, err := config.ParseRawConfig(raw)
			if tc.wantCycle && (err == nil || !strings.Contains(err.Error(), "circular")) || !tc.wantCycle && err != nil {
				t.Fatalf("group validation = %v, want cycle=%t", err, tc.wantCycle)
			}
		})
	}
}

func TestProxyDialersValidateAmbiguousProviderFront(t *testing.T) {
	for _, static := range []bool{false, true} {
		t.Run(fmt.Sprintf("static-first-%t", static), func(t *testing.T) {
			raw := parsePatchProfile(t, `proxy-providers:
  first:
    type: inline
    payload:
      - {name: A, type: socks5, server: 127.0.0.1, port: 1080}
      - {name: B, type: socks5, server: 127.0.0.1, port: 2080}
  second:
    type: inline
    payload:
      - {name: A, type: socks5, server: 127.0.0.1, port: 3080}
proxy-groups:
  - {name: Out, type: select, use: [first, second]}
rules: ["MATCH,Out"]
`)
			if static {
				raw.Proxy = append(raw.Proxy, map[string]any{"name": "A", "type": "socks5", "server": "127.0.0.1", "port": 4080})
			}
			if err := patchProxyDialers(raw, map[string]string{"B": "A"}); err != nil {
				t.Fatal(err)
			}
			_, err := config.ParseRawConfig(raw)
			if static && err != nil || !static && (err == nil || !strings.Contains(err.Error(), "ambiguous")) {
				t.Fatalf("ambiguous front validation = %v, static-first=%t", err, static)
			}
		})
	}
}

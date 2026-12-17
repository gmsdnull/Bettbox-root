package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/metacubex/mihomo/common/utils"
	"github.com/metacubex/mihomo/config"
	C "github.com/metacubex/mihomo/constant"
	P "github.com/metacubex/mihomo/constant/provider"
	"github.com/metacubex/mihomo/dns"
	_ "github.com/metacubex/mihomo/hub/executor" // supplies config.temporaryUpdateGeneral
	"github.com/metacubex/mihomo/rules"
	RP "github.com/metacubex/mihomo/rules/provider"
	"github.com/metacubex/mihomo/tunnel"
	D "github.com/miekg/dns"
)

type managedRuleFixture struct {
	Config json.RawMessage `json:"config"`
}

func loadManagedRuleFixtures(t *testing.T) map[string]managedRuleFixture {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("managed script fixtures require Node.js >= 26; run scripts/test_managed_rules.js separately")
	}
	version, err := exec.Command(node, "--version").Output()
	if err != nil {
		t.Fatal(err)
	}
	major, _ := strconv.Atoi(strings.Split(strings.TrimPrefix(strings.TrimSpace(string(version)), "v"), ".")[0])
	if major < 26 {
		t.Skipf("managed script fixtures require Node.js >= 26, found %s", strings.TrimSpace(string(version)))
	}
	_, thisFile, _, _ := runtime.Caller(0)
	script := filepath.Join(filepath.Dir(thisFile), "..", "scripts", "test_managed_rules.js")
	output, err := exec.Command(node, script, "--json").CombinedOutput()
	if err != nil {
		t.Fatalf("generate managed fixtures: %v\n%s", err, output)
	}
	fixtures := map[string]managedRuleFixture{}
	if err := json.Unmarshal(output, &fixtures); err != nil {
		t.Fatal(err)
	}
	return fixtures
}

type managedRuleTunnel struct {
	providers map[string]P.RuleProvider
	callback  *utils.Callback[P.RuleProvider]
}

func (m managedRuleTunnel) Providers() map[string]P.ProxyProvider               { return nil }
func (m managedRuleTunnel) RuleProviders() map[string]P.RuleProvider            { return m.providers }
func (m managedRuleTunnel) RuleUpdateCallback() *utils.Callback[P.RuleProvider] { return m.callback }

func parseManagedRuleFixture(t *testing.T, fixture managedRuleFixture) *config.Config {
	t.Helper()
	previousHome := C.Path.HomeDir()
	C.SetHomeDir(t.TempDir())
	t.Cleanup(func() {
		RP.SetTunnel(tunnel.Tunnel)
		C.SetHomeDir(previousHome)
	})
	raw, err := config.UnmarshalRawConfig(fixture.Config)
	if err != nil {
		t.Fatal(err)
	}
	// Parsing fake-IP persistence would open Mihomo's process-global Bolt cache.
	// The fixture tests routing, so keep its pool in memory and never ApplyConfig.
	raw.Profile.StoreFakeIP = false
	cfg, err := config.ParseRawConfig(raw)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, proxy := range cfg.Proxies {
			_ = proxy.Close()
		}
		for _, provider := range cfg.Providers {
			if closer, ok := provider.(io.Closer); ok {
				_ = closer.Close()
			}
		}
		for _, provider := range cfg.RuleProviders {
			if closer, ok := provider.(io.Closer); ok {
				_ = closer.Close()
			}
		}
	})
	return cfg
}

func managedMatch(cfg *config.Config, host, ip string, network C.NetWork, port uint16) string {
	metadata := &C.Metadata{Host: host, NetWork: network, DstPort: port}
	if ip != "" {
		metadata.DstIP = netip.MustParseAddr(ip)
	}
	for _, rule := range cfg.Rules {
		if ok, target := rule.Match(metadata, C.RuleMatchHelper{}); ok {
			return target
		}
	}
	return ""
}

func managedDNSPolicy(cfg *config.Config, host string) []dns.NameServer {
	// Fixtures use qualified names, so only rule-set policies can match. This
	// preserves Mihomo's parsed policy order without performing any DNS requests.
	for _, policy := range cfg.DNS.NameServerPolicy {
		if policy.Matcher != nil && policy.Matcher.MatchDomain(host) {
			return policy.NameServers
		}
	}
	return cfg.DNS.NameServer
}

func installManagedInlineProviders(t *testing.T, cfg *config.Config) {
	t.Helper()
	t.Cleanup(func() { RP.SetTunnel(tunnel.Tunnel) })
	domainPayload := map[string][]string{
		"private":         {"+.lan"},
		"encoded-foreign": {"+.group.test"},
		"encoded-cn":      {"+.group-cn.test"},
		"httpdns_guard":   {"+.resolver.test"},
		"geolocation-cn":  {"+.microsoft-cn.test", "+.service-cn-overlap.test", "+.custom-cn-overlap.test", "+.domestic.test"},
		"microsoft_cn":    {"+.microsoft-cn.test"},
		"microsoft":       {"+.microsoft-cn.test", "+.service-cn-overlap.test", "+.ai-overlap.test"},
		"ai":              {"+.ai-overlap.test"},
		"geolocation-!cn": {"+.foreign-cn-ip.test"},
	}
	ipPayload := map[string][]string{
		"private_ip":   {"192.168.0.0/16"},
		"cn_ip":        {"203.0.113.0/24"},
		"microsoft_ip": {"203.0.113.42/32"},
	}
	for _, rule := range cfg.Rules {
		if rule.RuleType() != C.RuleSet {
			continue
		}
		providersForRule := rule.ProviderNames()
		if len(providersForRule) != 1 {
			continue
		}
		name := providersForRule[0]
		switch rule.Adapter() {
		case "CustomForeign":
			domainPayload[name] = []string{"+.custom-cn-overlap.test"}
		case "CustomCN":
			domainPayload[name] = []string{"+.custom-domestic.test"}
		case "CustomIP":
			ipPayload[name] = []string{"203.0.113.43/32"}
		}
	}
	providers := map[string]P.RuleProvider{}
	for name, provider := range cfg.RuleProviders {
		payload := domainPayload[name]
		if provider.Behavior() == P.IPCIDR {
			payload = ipPayload[name]
		}
		providers[name] = RP.NewInlineProvider(name, provider.Behavior(), payload, rules.ParseRule)
	}
	RP.SetTunnel(managedRuleTunnel{providers, utils.NewCallback[P.RuleProvider]()})
}

func TestManagedRulesParseAndMatch(t *testing.T) {
	fixtures := loadManagedRuleFixtures(t)
	for name := range fixtures {
		t.Run(name, func(t *testing.T) {
			cfg := parseManagedRuleFixture(t, fixtures[name])
			installManagedInlineProviders(t, cfg)
			minimal := strings.HasPrefix(name, "minimal")
			serviceTarget := "Microsoft"
			if minimal {
				serviceTarget = "直连"
			}
			type matchCase struct {
				host, ip string
				want     string
			}
			cases := []matchCase{
				{"microsoft-cn.test", "", "直连"},
				{"service-cn-overlap.test", "", serviceTarget},
				{"domestic.test", "", "直连"},
				{"foreign-cn-ip.test", "203.0.113.8", "默认代理"},
				{"", "203.0.113.8", "直连"},
				{"", "192.168.1.20", "DIRECT"},
				{"unknown.test", "192.0.2.5", "默认代理"},
			}
			if !minimal {
				cases = append(cases, matchCase{"", "203.0.113.42", "Microsoft"}, matchCase{"ai-overlap.test", "", "AI"})
			}
			if name == "custom" {
				cases = append(cases, matchCase{"custom-cn-overlap.test", "", "CustomForeign"}, matchCase{"", "203.0.113.43", "CustomIP"})
			}
			if strings.Contains(name, "httpdns") {
				cases = append(cases, matchCase{"resolver.test", "", "REJECT"})
			}
			for _, tc := range cases {
				if got := managedMatch(cfg, tc.host, tc.ip, C.TCP, 443); got != tc.want {
					t.Errorf("%s/%s: got %s, want %s", tc.host, tc.ip, got, tc.want)
				}
			}
			if !minimal {
				wantDNS := map[string]string{"service-cn-overlap.test": "Microsoft", "ai-overlap.test": "AI", "unknown.test": "默认代理", "microsoft-cn.test": "DIRECT"}
				if name == "custom" {
					wantDNS["group.test"] = "自定义 & Foreign=组"
					wantDNS["group-cn.test"] = "自定义 & CN=组"
				}
				for host, want := range wantDNS {
					servers := managedDNSPolicy(cfg, host)
					if len(servers) != 2 {
						t.Fatalf("%s: missing DNS pair", host)
					}
					for _, server := range servers {
						if server.Net != "https" || server.ProxyName != want || len(server.Params) != 0 {
							t.Errorf("DNS %s: got %s#%s, want https through %s", host, server.Net, server.ProxyName, want)
						}
					}
				}
			}
		})
	}
}

func TestManagedRulesOptionalSTUN(t *testing.T) {
	fixtures := loadManagedRuleFixtures(t)
	for _, name := range []string{"default", "privacy", "minimal-privacy"} {
		t.Run(name, func(t *testing.T) {
			cfg := parseManagedRuleFixture(t, fixtures[name])
			installManagedInlineProviders(t, cfg)
			for _, port := range []uint16{3478, 5349, 19302, 19309} {
				want := "REJECT"
				if name == "default" {
					want = "默认代理"
				}
				if got := managedMatch(cfg, "stun.test", "192.0.2.5", C.UDP, port); got != want {
					t.Errorf("UDP/%d: got %s, want %s", port, got, want)
				}
			}
			for _, port := range []uint16{3478, 5349, 19302} {
				want := "默认代理"
				if name != "default" && port != 19302 {
					want = "REJECT"
				}
				if got := managedMatch(cfg, "stun.test", "192.0.2.5", C.TCP, port); got != want {
					t.Errorf("TCP/%d: got %s, want %s", port, got, want)
				}
			}
			for _, network := range []C.NetWork{C.TCP, C.UDP} {
				if got := managedMatch(cfg, "web.test", "192.0.2.5", network, 443); got != "默认代理" {
					t.Errorf("%s/443 must remain usable, got %s", network, got)
				}
			}
			if got := managedMatch(cfg, "router.lan", "192.168.1.1", C.UDP, 3478); got != "DIRECT" {
				t.Errorf("LAN exemption before optional STUN rule: got %s", got)
			}
		})
	}
}

// Exercise the actual DNS matcher with local response codes only. No external
// resolver is reachable even if a regression sends a query to the wrong policy.
func TestManagedRulesLocalDNS(t *testing.T) {
	cfg := parseManagedRuleFixture(t, loadManagedRuleFixtures(t)["httpdns"])
	installManagedInlineProviders(t, cfg)
	local := []dns.NameServer{{Net: "rcode", Addr: "success"}}
	policies := cfg.DNS.NameServerPolicy
	privateSystemResolver := false
	for i, p := range policies {
		if p.Matcher != nil && p.Matcher.MatchDomain("router.lan") && len(p.NameServers) == 1 && p.NameServers[0].Net == "system" {
			privateSystemResolver = true
		}
		if p.NameServers[0].Net != "rcode" && p.NameServers[0].Net != "system" {
			policies[i].NameServers = local
		}
	}
	if !privateSystemResolver {
		t.Fatal("private LAN resolver should remain system DNS")
	}
	r := dns.NewResolver(dns.Config{Main: local, Policy: policies, IPv6: true})
	for _, host := range []string{"printer", "resolver.test", "www.example.test"} {
		blocked := host != "www.example.test"
		if cfg.DNS.FakeIPSkipper.ShouldSkipped(host) != blocked {
			t.Errorf("unexpected fake-IP filter for %s", host)
		}
		for _, typ := range []uint16{D.TypeA, D.TypeAAAA, D.TypeTXT} {
			msg, err := r.ExchangeContext(context.Background(), new(D.Msg).SetQuestion(host+".", typ))
			if err != nil || (msg.Rcode == D.RcodeNameError) != blocked {
				t.Errorf("%s/%d: %v %v", host, typ, msg, err)
			}
		}
	}
}

func TestManagedRulesDNSGroupEscaping(t *testing.T) {
	u, err := url.Parse("https://1.1.1.1/dns-query#%E8%87%AA%E5%AE%9A%E4%B9%89%20%26%20CN%3D%E7%BB%84")
	if err != nil {
		t.Fatal(err)
	}
	group, params := config.NameServerFragment(u)
	if group != "自定义 & CN=组" || len(params) != 0 {
		t.Fatalf("fragment = %q, %v", group, params)
	}
	u, err = url.Parse("https://1.1.1.1/dns-query#Proxy%26Group&ecs=1.1.1.0%2F24")
	if err != nil {
		t.Fatal(err)
	}
	group, params = config.NameServerFragment(u)
	if group != "Proxy&Group" || params["ecs"] != "1.1.1.0/24" || len(params) != 1 {
		t.Fatalf("encoded option = %q, %v", group, params)
	}
	profile := "dns:\n  nameserver:\n    - https://1.1.1.1/dns-query#Proxy%26Group\n  nameserver-policy:\n    rule-set:private: system\n"
	if !referencedGroups(parsePatchProfile(t, profile), &PatchParams{})["Proxy&Group"] {
		t.Fatal("encoded DNS proxy group must be protected from empty-group pruning")
	}
}

func TestManagedRulesBundled(t *testing.T) {
	bundle, err := os.ReadFile(filepath.Join("..", "assets", "data", "BundleMRS.7z"))
	if os.IsNotExist(err) {
		t.Skip("optional pinned BundleMRS not installed")
	}
	if err != nil {
		t.Fatal(err)
	}
	fixture := loadManagedRuleFixtures(t)["httpdns"]
	prev := C.Path.HomeDir()
	C.SetHomeDir(t.TempDir())
	defer C.SetHomeDir(prev)
	if err := os.WriteFile(C.Path.BundleMRS(), bundle, 0600); err != nil {
		t.Fatal(err)
	}
	raw, err := config.UnmarshalRawConfig(fixture.Config)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range raw.RuleProvider {
		p["type"] = "file"
	}
	preloadBundledRuleSets(raw)
	raw.Profile.StoreFakeIP = false
	defer RP.SetTunnel(tunnel.Tunnel)
	cfg, err := config.ParseRawConfig(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range cfg.Proxies {
		defer p.Close()
	}
	RP.SetTunnel(managedRuleTunnel{cfg.RuleProviders, utils.NewCallback[P.RuleProvider]()})
	for name, p := range cfg.RuleProviders {
		if closer, ok := p.(io.Closer); ok {
			defer closer.Close()
		}
		if err := p.Initial(); err != nil || p.Count() == 0 {
			t.Fatalf("%s: empty or invalid bundle: %v", name, err)
		}
	}
	for host, expected := range map[string]string{
		"www.baidu.com": "直连", "www.youtube.com": "YouTube", "github.com": "GitHub",
		"chatgpt.com": "AI", "collector.github.com": "AdBlock", "httpdns.alicdn.com": "REJECT",
	} {
		if got := managedMatch(cfg, host, "", C.TCP, 443); got != expected {
			t.Errorf("%s: got %s want %s", host, got, expected)
		}
	}
}

func TestManagedRulesRejectBrokenProviderReference(t *testing.T) {
	fixtures := loadManagedRuleFixtures(t)
	var raw map[string]any
	if err := json.Unmarshal(fixtures["default"].Config, &raw); err != nil {
		t.Fatal(err)
	}
	delete(raw["rule-providers"].(map[string]any), "microsoft")
	broken, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	rawCfg, err := config.UnmarshalRawConfig(broken)
	if err != nil {
		t.Fatal(err)
	}
	rawCfg.Profile.StoreFakeIP = false
	previousHome := C.Path.HomeDir()
	C.SetHomeDir(t.TempDir())
	defer C.SetHomeDir(previousHome)
	defer RP.SetTunnel(tunnel.Tunnel)
	if _, err := config.ParseRawConfig(rawCfg); err == nil || !strings.Contains(fmt.Sprint(err), "microsoft") {
		t.Fatalf("missing referenced provider must fail, got %v", err)
	}
}

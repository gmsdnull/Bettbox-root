//go:build bettboxd

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func rootNetworkShellHarness(t *testing.T) (string, string, string) {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("POSIX sh unavailable")
	}
	b, err := os.ReadFile(filepath.Join("..", "magisk", "bettbox", "scripts", "network.sh"))
	if err != nil {
		t.Fatal(err)
	}
	source := string(b)
	extract := func(start, end string) string {
		i, j := strings.Index(source, start), strings.Index(source, end)
		if i < 0 || j <= i {
			t.Fatalf("network script boundary missing: %s / %s", start, end)
		}
		return source[i:j]
	}
	mock, err := os.ReadFile(filepath.Join("testdata", "root-network-mock.sh"))
	if err != nil {
		t.Fatal(err)
	}
	tail := strings.Index(source, "case \"$verb\" in")
	if tail < 0 {
		t.Fatal("network main case missing")
	}
	body := "set -u\nverb=$1; base=$2; mode=$3\n" + extract("OUT=", "boot=$(cat") +
		"boot=test-boot\npolicy_access=all; policy_private=1; policy_shared_dns=capture; policy_uids=''\n" +
		extract("sayerr() {", "# tproxy:") + extract("select_family() {", "case \"$verb\" in") +
		string(mock) + "\n" + source[tail:]
	base := rootTestTempDir(t)
	harness := filepath.Join(base, "network-harness.sh")
	if err := os.WriteFile(harness, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return sh, harness, base
}

func rootRunNetworkShell(t *testing.T, sh, harness, base, mode, nat, verb string, fail bool) error {
	t.Helper()
	cmd := exec.Command(sh, filepath.ToSlash(harness), verb, filepath.ToSlash(base), mode)
	cmd.Env = append(os.Environ(), "BBX_FAKE_NAT="+nat)
	if fail {
		cmd.Env = append(cmd.Env, "BBX_FAKE_FAIL=1")
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Logf("%s/%s/%s: %s", mode, nat, verb, out)
	}
	return err
}

func rootAssertNetworkShellClean(t *testing.T, base string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(base, "run", "network.owner")); !os.IsNotExist(err) {
		t.Fatalf("network ownership survived cleanup: %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(base, "mock"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), "BBX1_") {
			t.Fatalf("owned chain survived cleanup: %s", entry.Name())
		}
		b, err := os.ReadFile(filepath.Join(base, "mock", entry.Name()))
		if err != nil || len(b) != 0 {
			t.Fatalf("rule or route survived cleanup: %s: %q (%v)", entry.Name(), b, err)
		}
	}
}

func TestRootNetworkShellWithoutNATLifecycle(t *testing.T) {
	for _, mode := range []string{"tproxy", "tun"} {
		for _, nat := range []string{"none", "4", "all"} {
			t.Run(mode+"/nat="+nat, func(t *testing.T) {
				sh, harness, base := rootNetworkShellHarness(t)
				for _, verb := range []string{"up", "status", "up", "status", "down", "up", "status", "down"} {
					if err := rootRunNetworkShell(t, sh, harness, base, mode, nat, verb, false); err != nil {
						t.Fatal(err)
					}
				}
				rootAssertNetworkShellClean(t, base)
				if err := rootRunNetworkShell(t, sh, harness, base, mode, nat, "status", false); err == nil {
					t.Fatal("status reported ready after teardown")
				}
			})
		}
	}
}

func TestRootNetworkShellRefusesVPNInEitherAddressFamily(t *testing.T) {
	for _, family := range []string{"4", "6"} {
		t.Run("ipv"+family, func(t *testing.T) {
			sh, harness, base := rootNetworkShellHarness(t)
			if err := os.MkdirAll(filepath.Join(base, "mock"), 0700); err != nil {
				t.Fatal(err)
			}
			rule := "100: from all lookup tun0\n"
			path := filepath.Join(base, "mock", family+".rule")
			if err := os.WriteFile(path, []byte(rule), 0600); err != nil {
				t.Fatal(err)
			}
			if err := rootRunNetworkShell(t, sh, harness, base, "tproxy", "none", "up", false); err == nil {
				t.Fatal("Root capture started while an Android VPN policy rule was present")
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != rule {
				t.Fatalf("VPN policy rule changed: %q (%v)", got, err)
			}
			if _, err := os.Stat(filepath.Join(base, "run", "network.owner")); !os.IsNotExist(err) {
				t.Fatalf("network owner marker was written despite active VPN: %v", err)
			}
			for _, name := range []string{"OUTPUT", "PREROUTING", "BBX1_OUTPUT", "BBX1_INPUT", "BBX1_DNS"} {
				for _, table := range []string{"mangle", "nat"} {
					chain := filepath.Join(base, "mock", family+"."+table+"."+name)
					if name == "OUTPUT" || name == "PREROUTING" {
						continue
					}
					if _, err := os.Stat(chain); !os.IsNotExist(err) {
						t.Fatalf("Bettbox chain was created despite active VPN: %s (%v)", chain, err)
					}
				}
			}
		})
	}
}

func TestRootNetworkShellPartialInstallRollback(t *testing.T) {
	for _, mode := range []string{"tproxy", "tun"} {
		t.Run(mode, func(t *testing.T) {
			sh, harness, base := rootNetworkShellHarness(t)
			if err := rootRunNetworkShell(t, sh, harness, base, mode, "4", "up", true); err == nil {
				t.Fatal("injected IPv6 DNS rule failure was ignored")
			}
			rootAssertNetworkShellClean(t, base)
		})
	}
}

func TestRootNetworkShellDrainsLegacyNAT(t *testing.T) {
	for _, mode := range []string{"tproxy", "tun"} {
		t.Run(mode, func(t *testing.T) {
			sh, harness, base := rootNetworkShellHarness(t)
			if err := os.MkdirAll(filepath.Join(base, "mock"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(base, "run"), 0700); err != nil {
				t.Fatal(err)
			}
			for path, contents := range map[string]string{
				"run/network.owner":   "test-boot\n",
				"mock/4.nat.OUTPUT":   "-j BBX1_DNS\n",
				"mock/4.nat.BBX1_DNS": "-p udp --dport 53 -j REDIRECT --to-ports 17982\n",
			} {
				if err := os.WriteFile(filepath.Join(base, filepath.FromSlash(path)), []byte(contents), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := rootRunNetworkShell(t, sh, harness, base, mode, "4", "up", false); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(base, "mock", "4.nat.BBX1_DNS")); !os.IsNotExist(err) {
				t.Fatalf("legacy DNS redirect chain survived migration: %v", err)
			}
			if err := rootRunNetworkShell(t, sh, harness, base, mode, "4", "down", false); err != nil {
				t.Fatal(err)
			}
			rootAssertNetworkShellClean(t, base)
		})
	}
}

func TestRootNetworkShellRepairsShadowedJumps(t *testing.T) {
	for _, test := range []struct{ mode, family, chain string }{
		{"tproxy", "4", "OUTPUT"},
		{"tproxy", "6", "PREROUTING"},
		{"tun", "6", "OUTPUT"},
	} {
		t.Run(test.mode+"/"+test.family+"/"+test.chain, func(t *testing.T) {
			sh, harness, base := rootNetworkShellHarness(t)
			if err := rootRunNetworkShell(t, sh, harness, base, test.mode, "none", "up", false); err != nil {
				t.Fatal(err)
			}
			parent := filepath.Join(base, "mock", test.family+".mangle."+test.chain)
			jump, err := os.ReadFile(parent)
			if err != nil {
				t.Fatal(err)
			}
			const foreignRule = "-j ACCEPT\n"
			if err := os.WriteFile(parent, append([]byte(foreignRule), jump...), 0600); err != nil {
				t.Fatal(err)
			}
			if err := rootRunNetworkShell(t, sh, harness, base, test.mode, "none", "status", false); err == nil {
				t.Fatal("status reported ready with capture shadowed by an earlier rule")
			}
			if err := rootRunNetworkShell(t, sh, harness, base, test.mode, "none", "up", false); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(parent)
			if err != nil || string(got) != string(jump)+foreignRule {
				t.Fatalf("capture jump was not restored ahead of the preserved foreign rule: %q (%v)", got, err)
			}
			if err := rootRunNetworkShell(t, sh, harness, base, test.mode, "none", "status", false); err != nil {
				t.Fatal(err)
			}
			if err := rootRunNetworkShell(t, sh, harness, base, test.mode, "none", "down", false); err != nil {
				t.Fatal(err)
			}
			got, err = os.ReadFile(parent)
			if err != nil || string(got) != foreignRule {
				t.Fatalf("stop changed an unrelated firewall rule: %q (%v)", got, err)
			}
		})
	}
}

func TestRootNetworkShellDrainsDuplicatePolicyRules(t *testing.T) {
	for _, mode := range []string{"tproxy", "tun"} {
		t.Run(mode, func(t *testing.T) {
			sh, harness, base := rootNetworkShellHarness(t)
			if err := rootRunNetworkShell(t, sh, harness, base, mode, "none", "up", false); err != nil {
				t.Fatal(err)
			}
			for _, family := range []string{"4", "6"} {
				path := filepath.Join(base, "mock", family+".rule")
				rule, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, append(rule, rule...), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := rootRunNetworkShell(t, sh, harness, base, mode, "none", "down", false); err != nil {
				t.Fatal(err)
			}
			rootAssertNetworkShellClean(t, base)
			for _, verb := range []string{"up", "status", "down"} {
				if err := rootRunNetworkShell(t, sh, harness, base, mode, "none", verb, false); err != nil {
					t.Fatal(err)
				}
			}
			rootAssertNetworkShellClean(t, base)
		})
	}
}

func TestRootNetworkShellRefusesUnownedCaptureCleanup(t *testing.T) {
	for _, marker := range []struct{ name, contents string }{
		{"missing", ""},
		{"corrupt", "invalid-owner\n"},
		{"previous-boot", "previous-boot\n"},
	} {
		for _, residue := range []struct{ name, path, contents string }{
			{"ipv4-chain", "4.mangle.BBX1_OUTPUT", ""},
			{"ipv6-chain", "6.mangle.BBX1_DNS", ""},
			{"legacy-nat", "4.nat.BBX1_DNS", "-p udp --dport 53 -j REDIRECT --to-ports 17982\n"},
			{"policy-rule", "4.rule", "9900: from all fwmark 0x20000000/0x20000000 lookup 17979\n"},
			{"tproxy-route", "6.route", "local default dev lo\n"},
			{"tun-route", "4.route", "default dev bbx0\n"},
		} {
			t.Run(marker.name+"/"+residue.name, func(t *testing.T) {
				sh, harness, base := rootNetworkShellHarness(t)
				for _, dir := range []string{"run", "mock"} {
					if err := os.MkdirAll(filepath.Join(base, dir), 0700); err != nil {
						t.Fatal(err)
					}
				}
				owner := filepath.Join(base, "run", "network.owner")
				if marker.contents != "" {
					if err := os.WriteFile(owner, []byte(marker.contents), 0600); err != nil {
						t.Fatal(err)
					}
				}
				path := filepath.Join(base, "mock", residue.path)
				if err := os.WriteFile(path, []byte(residue.contents), 0600); err != nil {
					t.Fatal(err)
				}
				if err := rootRunNetworkShell(t, sh, harness, base, "tproxy", "4", "down", false); err == nil {
					t.Fatal("cleanup reported success despite unverified ownership and residual capture state")
				}
				if got, err := os.ReadFile(owner); marker.contents == "" {
					if !os.IsNotExist(err) {
						t.Fatalf("missing owner was replaced: %q (%v)", got, err)
					}
				} else if err != nil || string(got) != marker.contents {
					t.Fatalf("unverified owner was changed: %q (%v)", got, err)
				}
				if got, err := os.ReadFile(path); err != nil || string(got) != residue.contents {
					t.Fatalf("unowned network state was changed: %q (%v)", got, err)
				}
			})
		}
	}
}

func TestRootNetworkShellRemovesStaleOwnerOnlyWhenNetworkIsClean(t *testing.T) {
	sh, harness, base := rootNetworkShellHarness(t)
	if err := os.MkdirAll(filepath.Join(base, "run"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "run", "network.owner"), []byte("previous-boot\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := rootRunNetworkShell(t, sh, harness, base, "tproxy", "none", "down", false); err != nil {
		t.Fatal(err)
	}
	rootAssertNetworkShellClean(t, base)
	if err := rootRunNetworkShell(t, sh, harness, base, "tproxy", "none", "down", false); err != nil {
		t.Fatalf("cleanup failed after the clean owner had already been removed: %v", err)
	}
}

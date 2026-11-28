//go:build bettboxd

package main

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func rootNetworkTestDaemon(t *testing.T) *rootDaemon {
	t.Helper()
	home := rootTestTempDir(t)
	if err := os.MkdirAll(filepath.Join(home, "state"), 0700); err != nil {
		t.Fatal(err)
	}
	return &rootDaemon{home: home, networkOptions: defaultRootNetworkOptions(), intent: rootIntent{Mode: "rule", DesiredRunning: true, Revision: 7}}
}

func TestRootNetworkDefaultsAndPersistence(t *testing.T) {
	d := rootNetworkTestDaemon(t)
	want := defaultRootNetworkOptions()
	if want.AccessControl.Enable || !want.BypassPrivate || want.MTU != 9000 || want.Stack != "gvisor" || want.AccessControl.Mode != "rejectSelected" {
		t.Fatalf("wrong defaults: %+v", want)
	}
	if err := d.loadNetworkOptions(); err != nil || !reflect.DeepEqual(d.networkOptions, want) {
		t.Fatalf("absent settings: %+v, %v", d.networkOptions, err)
	}
	if err := d.writeNetworkPolicy(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(d.networkPolicyPath())
	if err != nil || string(b) != "version 1\naccess all\nbypass-private 1\nshared-dns capture\n" {
		t.Fatalf("default policy: %q, %v", b, err)
	}
	next := want
	next.MTU, next.Stack, next.BypassPrivate = 1500, "mixed", false
	result, err := d.setNetworkOptions(next)
	if err != nil || !reflect.DeepEqual(result, next) {
		t.Fatalf("save: %+v, %v", result, err)
	}
	if d.rt.ready || !d.intent.DesiredRunning || d.intent.Revision != 7 {
		t.Fatal("editing stopped options changed run intent/runtime/revision")
	}
	d.networkOptions = want
	if err := d.loadNetworkOptions(); err != nil || !reflect.DeepEqual(d.networkOptions, next) {
		t.Fatalf("reload: %+v, %v", d.networkOptions, err)
	}
	if err := rootAtomicWrite(d.networkOptionsPath(), []byte(`{"mtu":12}`)); err != nil {
		t.Fatal(err)
	}
	if err := d.loadNetworkOptions(); err == nil {
		t.Fatal("accepted invalid saved options")
	}
}

func TestRootNetworkRejectsInvalidSettings(t *testing.T) {
	for _, change := range []func(*rootNetworkOptions){
		func(o *rootNetworkOptions) { o.MTU = 0 },
		func(o *rootNetworkOptions) { o.MTU = 1279 },
		func(o *rootNetworkOptions) { o.MTU = 65536 },
		func(o *rootNetworkOptions) { o.Stack = "unknown" },
		func(o *rootNetworkOptions) { o.AccessControl.Mode = "allow" },
		func(o *rootNetworkOptions) { o.AccessControl.AcceptList = []string{"com.example;id"} },
		func(o *rootNetworkOptions) { o.AccessControl.RejectList = []string{"../escape"} },
		func(o *rootNetworkOptions) { o.AccessControl.RejectList = make([]string, rootNetworkMaxPackages+1) },
	} {
		d := rootNetworkTestDaemon(t)
		before := rootCloneNetworkOptions(d.networkOptions)
		next := rootCloneNetworkOptions(before)
		change(&next)
		if _, err := d.setNetworkOptions(next); err == nil {
			t.Fatalf("accepted invalid options: %+v", next)
		}
		if !reflect.DeepEqual(before, d.networkOptions) || !d.intent.DesiredRunning {
			t.Fatal("invalid settings changed state")
		}
		if _, err := os.Stat(d.networkOptionsPath()); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("invalid settings were persisted")
		}
	}
}

func TestRootNetworkUIDPolicy(t *testing.T) {
	o := defaultRootNetworkOptions()
	o.AccessControl.Enable, o.AccessControl.Mode = true, "acceptSelected"
	o.AccessControl.AcceptList = []string{"com.example.b", "com.example.a", "com.example.shared", "com.example.missing", "com.example.dns"}
	packages := []byte("com.example.b 10020 0 /data/user/0/b\ncom.example.a 10010 0 /data/user/0/a\ncom.example.shared 10010 0 /data/user/0/shared\ncom.example.dns 1051 0 /data/user/0/dns\nunselected 0 0 /data\n")
	b, err := rootNetworkPolicy(o, packages)
	want := "version 1\naccess allow\nbypass-private 1\nshared-dns bypass\nuid 10010\nuid 10020\n"
	if err != nil || string(b) != want {
		t.Fatalf("allow policy: %q, %v", b, err)
	}
	o.AccessControl.Mode, o.BypassPrivate = "rejectSelected", false
	o.AccessControl.RejectList = []string{"com.example.b", "com.example.missing"}
	b, err = rootNetworkPolicy(o, packages)
	if err != nil || string(b) != "version 1\naccess deny\nbypass-private 0\nshared-dns bypass\nuid 10020\n" {
		t.Fatalf("deny policy: %q, %v", b, err)
	}
	for _, mode := range []string{"acceptSelected", "rejectSelected"} {
		o.AccessControl.Mode = mode
		b, err = rootNetworkPolicy(o, nil)
		if err != nil || strings.Contains(string(b), "uid ") {
			t.Fatalf("uninstalled packages must not produce UIDs: %q, %v", b, err)
		}
	}
	for _, uid := range []string{"0", "-1", "+10010", "2147483648", "1;id", ""} {
		if _, err := rootNetworkPolicy(o, []byte("com.example.b "+uid+"\n")); err == nil {
			t.Fatalf("accepted invalid UID %q", uid)
		}
	}
	if _, err := rootNetworkPolicy(o, []byte("com.example.b 10010\ncom.example.b 10011\n")); err == nil {
		t.Fatal("accepted ambiguous UID")
	}
	read := rootReadPackagesList
	t.Cleanup(func() { rootReadPackagesList = read })
	rootReadPackagesList = func() ([]byte, error) { return nil, os.ErrPermission }
	if _, err := rootBuildNetworkPolicy(o); err == nil {
		t.Fatal("ignored packages.list read failure")
	}
}

func TestRootNetworkTransactionRollback(t *testing.T) {
	for _, failure := range []string{"none", "policy_write", "options_write", "start", "restore", "stop", "same"} {
		t.Run(failure, func(t *testing.T) {
			d := rootNetworkTestDaemon(t)
			before := rootCloneNetworkOptions(d.networkOptions)
			encoded, _ := json.Marshal(before)
			policy, _ := rootNetworkPolicy(before, nil)
			for path, data := range map[string][]byte{d.networkOptionsPath(): encoded, d.networkPolicyPath(): policy} {
				if err := rootAtomicWrite(path, data); err != nil {
					t.Fatal(err)
				}
			}
			write, stop, start := rootNetworkWrite, rootNetworkStop, rootNetworkStart
			t.Cleanup(func() { rootNetworkWrite, rootNetworkStop, rootNetworkStart = write, stop, start })
			stops, starts, writes := 0, 0, 0
			rootNetworkStop = func(d *rootDaemon) error {
				stops++
				if failure == "stop" {
					return errors.New("injected stop failure")
				}
				d.rt.ready, d.rt.networkReady = false, false
				return nil
			}
			rootNetworkStart = func(d *rootDaemon) error {
				starts++
				d.rt.ready = true // A failed start can leave partially opened resources.
				if (failure == "start" && starts == 1) || failure == "restore" {
					return errors.New("injected start failure")
				}
				d.rt.networkReady = true
				return nil
			}
			rootNetworkWrite = func(path string, data []byte) error {
				writes++
				if (failure == "policy_write" && writes == 1) || (failure == "options_write" && writes == 2) {
					return os.ErrPermission
				}
				return rootAtomicWrite(path, data)
			}
			d.rt.ready, d.rt.networkReady = true, true
			next := rootCloneNetworkOptions(before)
			if failure != "same" {
				next.BypassPrivate = false
			}
			_, err := d.setNetworkOptions(next)
			if !d.intent.DesiredRunning || d.intent.Revision != 7 {
				t.Fatal("transaction changed intent/revision")
			}
			if failure == "none" || failure == "same" {
				if err != nil || !reflect.DeepEqual(d.networkOptions, next) || !d.rt.ready {
					t.Fatalf("successful transaction: %+v, %v", d.networkOptions, err)
				}
				if failure == "same" && (stops != 0 || starts != 0 || writes != 0) {
					t.Fatal("equal settings restarted or rewrote state")
				}
				return
			}
			if err == nil || !reflect.DeepEqual(d.networkOptions, before) {
				t.Fatalf("failed transaction did not restore options: %+v, %v", d.networkOptions, err)
			}
			for path, want := range map[string]string{d.networkOptionsPath(): string(encoded), d.networkPolicyPath(): string(policy)} {
				got, err := os.ReadFile(path)
				if err != nil || string(got) != want {
					t.Fatalf("rollback file %s: %q, %v", filepath.Base(path), got, err)
				}
			}
			if failure == "restore" {
				if rootPublicError(err).Code != "rollback_failed" || d.rt.ready {
					t.Fatalf("failed restore must remain stopped and report rollback_failed: %v", err)
				}
			} else if !d.rt.ready {
				t.Fatal("previous running state was not restored")
			}
		})
	}
}

func TestRootNetworkShellSyntaxAndRules(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("POSIX sh unavailable")
	}
	path := filepath.Join("..", "magisk", "bettbox", "scripts", "network.sh")
	if out, err := exec.Command(sh, "-n", filepath.ToSlash(path)).CombinedOutput(); err != nil {
		t.Fatalf("shell syntax: %s, %v", out, err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	source := string(b)
	extract := func(start, end string) string {
		t.Helper()
		i, j := strings.Index(source, start), strings.Index(source, end)
		if i < 0 || j <= i {
			t.Fatal("shell policy helper boundary missing")
		}
		return source[i:j]
	}
	functions := extract("select_family() {", "xt() {") + extract("policy_rule() {", "chain_count() {")
	for _, family := range []string{"4", "6"} {
		for _, mode := range []string{"tproxy", "tun"} {
			for _, access := range []string{"all", "allow", "deny"} {
				for _, private := range []string{"0", "1"} {
					shared := "bypass"
					if access == "all" {
						shared = "capture"
					}
					script := "set -eu\nOUT=BBX1_OUTPUT; IN=BBX1_INPUT; DNS=BBX1_DNS; BYPASS=0x40000000; TAG=0x20000000/0x20000000; APPS=10000-2147483647; PORT=17981; DPORT=17982\n" + functions + "\nxt() { printf '%s\\n' \"$family $*\"; }\nselect_family " + family + "\nmode=" + mode + "; policy_access=" + access + "; policy_private=" + private + "; policy_shared_dns=" + shared + "; policy_uids=10010\npolicy_rules A\n"
					out, err := exec.Command(sh, "-c", script).CombinedOutput()
					if err != nil {
						t.Fatalf("%s/%s/%s/%s: %s, %v", family, mode, access, private, out, err)
					}
					text := string(out)
					if strings.Contains(text, "-t nat ") || strings.Contains(text, "-j REDIRECT") {
						t.Fatalf("capture must work without NAT: %s", text)
					}
					if !strings.Contains(text, "-t mangle -A BBX1_OUTPUT -j BBX1_DNS") {
						t.Fatal("DNS classification is not connected to OUTPUT")
					}
					for _, proto := range []string{"tcp", "udp"} {
						target := "10000-2147483647"
						if access == "allow" {
							target = "10010"
						}
						if !strings.Contains(text, "-p "+proto+" -m owner --uid-owner "+target+" -j MARK") || !strings.Contains(text, "-p "+proto+" --dport 53 -m owner --uid-owner "+target+" -j MARK") {
							t.Fatalf("missing matching TCP/UDP/DNS UID policy: %s", text)
						}
					}
					if strings.Contains(text, "--uid-owner 0 -j MARK") != (access == "all") || strings.Contains(text, "--uid-owner 1051 -j MARK") != (access == "all") {
						t.Fatal("shared DNS policy mismatch")
					}
					privateNet := "10.0.0.0/8"
					if family == "6" {
						privateNet = "fc00::/7"
					}
					if strings.Contains(text, "-d "+privateNet+" -j RETURN") != (private == "1") {
						t.Fatal("private bypass toggle ignored")
					}
					if strings.Contains(text, "-t mangle -A BBX1_DNS -d "+privateNet+" -j RETURN") {
						t.Fatal("LAN DNS bypassed the Root resolver before UID capture")
					}
					if private == "1" && strings.Index(text, "-A BBX1_OUTPUT -j BBX1_DNS") > strings.Index(text, "-A BBX1_OUTPUT -d "+privateNet+" -j RETURN") {
						t.Fatal("LAN bypass runs before DNS classification")
					}
					if strings.Contains(text, "-j TPROXY") != (mode == "tproxy") {
						t.Fatal("capture mode ignored")
					}
					if access == "deny" && (!strings.Contains(text, "-t mangle -A BBX1_OUTPUT -m owner --uid-owner 10010 -j RETURN") || !strings.Contains(text, "-t mangle -A BBX1_DNS -m owner --uid-owner 10010 -j RETURN")) {
						t.Fatal("deny UID missing from mangle or DNS")
					}
				}
			}
		}
	}
}

func TestRootNetworkShellRejectsUnsafePolicy(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("POSIX sh unavailable")
	}
	b, err := os.ReadFile(filepath.Join("..", "magisk", "bettbox", "scripts", "network.sh"))
	if err != nil {
		t.Fatal(err)
	}
	source := string(b)
	i, j := strings.Index(source, "load_policy() {"), strings.Index(source, "\nif [ \"$verb\" != down ]")
	if i < 0 || j <= i {
		t.Fatal("shell parser boundary missing")
	}
	base := rootTestTempDir(t)
	if err := os.Mkdir(filepath.Join(base, "state"), 0700); err != nil {
		t.Fatal(err)
	}
	// Windows has no Unix ownership bits. Mock only stat; the parser, file
	// reads, size limits, symlink rejection and UID validation remain real.
	script := "set -eu\nbase=$1\nstat() { case \"$3\" in */state) echo 0:700 ;; *) echo 0:600 ;; esac; }\n" + source[i:j] + "\nload_policy\n"
	valid := "version 1\naccess allow\nbypass-private 0\nshared-dns bypass\nuid 10010\n"
	policies := []string{valid, strings.Replace(valid, "uid 10010", "uid 0", 1), strings.Replace(valid, "10010", "-1", 1), strings.Replace(valid, "10010", "2147483648", 1), strings.Replace(valid, "10010", "1051", 1), strings.Replace(valid, "10010", "10010;id", 1), valid + "uid 10010\n", valid + "unknown 1\n", strings.Replace(valid, "bypass-private 0", "bypass-private yes", 1), strings.Replace(valid, "shared-dns bypass", "shared-dns capture", 1), strings.Replace(valid, "version 1\n", "", 1), valid + "access deny\n"}
	for index, policy := range policies {
		if err := os.WriteFile(filepath.Join(base, "state", "network-policy"), []byte(policy), 0600); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command(sh, "-c", script, "policy-test", filepath.ToSlash(base)).CombinedOutput()
		if (err == nil) != (index == 0) {
			t.Fatalf("policy case %d: %s, %v", index, out, err)
		}
	}
	if err := os.Remove(filepath.Join(base, "state", "network-policy")); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(sh, "-c", script, "policy-test", filepath.ToSlash(base)).CombinedOutput(); err != nil {
		t.Fatalf("legacy no-file defaults: %s, %v", out, err)
	}
}

func TestRootNetworkPolicyRefreshAndIdempotence(t *testing.T) {
	d := rootNetworkTestDaemon(t)
	d.networkOptions.AccessControl.Enable = true
	d.networkOptions.AccessControl.RejectList = []string{"com.example.a"}
	read, write := rootReadPackagesList, rootNetworkWrite
	t.Cleanup(func() { rootReadPackagesList, rootNetworkWrite = read, write })
	packages := "com.example.a 10010\n"
	rootReadPackagesList = func() ([]byte, error) { return []byte(packages), nil }
	writes := 0
	rootNetworkWrite = func(path string, b []byte) error {
		writes++
		return rootAtomicWrite(path, b)
	}
	for i := 0; i < 2; i++ {
		if err := d.writeNetworkPolicy(); err != nil {
			t.Fatal(err)
		}
	}
	if writes != 1 {
		t.Fatal("unchanged policy rewrote persistent state")
	}
	packages = "" // Uninstalled: never keep an exemption for the old UID.
	if err := d.writeNetworkPolicy(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(d.networkPolicyPath())
	if err != nil || writes != 2 || strings.Contains(string(b), "uid 10010") {
		t.Fatalf("stale UID policy survived package refresh: %q, %v", b, err)
	}
}

func TestRootNetworkNewFilesRollback(t *testing.T) {
	d := rootNetworkTestDaemon(t)
	write := rootNetworkWrite
	t.Cleanup(func() { rootNetworkWrite = write })
	rootNetworkWrite = func(path string, b []byte) error {
		if path == d.networkOptionsPath() {
			return os.ErrPermission
		}
		return rootAtomicWrite(path, b)
	}
	next := rootCloneNetworkOptions(d.networkOptions)
	next.BypassPrivate = false
	if _, err := d.setNetworkOptions(next); err == nil {
		t.Fatal("injected first-save failure was ignored")
	}
	for _, path := range []string{d.networkPolicyPath(), d.networkOptionsPath()} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("failed first save left a new state file behind")
		}
	}
	if !reflect.DeepEqual(d.networkOptions, defaultRootNetworkOptions()) || !d.intent.DesiredRunning || d.rt.ready {
		t.Fatal("failed stopped transaction changed defaults or run intent")
	}
}

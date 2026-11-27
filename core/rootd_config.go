//go:build bettboxd

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"core/rootcontrol"
	"github.com/metacubex/mihomo/component/process"
	"github.com/metacubex/mihomo/config"
	"github.com/metacubex/mihomo/tunnel"
	"go.yaml.in/yaml/v3"
)

const (
	rootMaxYAML       = 4 << 20
	rootMaxFiles      = 4 << 20
	rootBypassMark    = 0x40000000
	rootNetworkTPROXY = "tproxy"
	rootNetworkTUN    = "tun"
)

type rootIntent struct {
	Revision       int64             `json:"revision"`
	Slot           string            `json:"slot,omitempty"`
	DesiredRunning bool              `json:"desiredRunning"`
	ProfileID      string            `json:"profileId"`
	ProfileName    string            `json:"profileName"`
	Mode           string            `json:"mode"`
	Selected       map[string]string `json:"selected"`
	Network        string            `json:"network,omitempty"`
}

type rootPayload struct {
	YAML             string            `json:"yaml"`
	ProfileID        string            `json:"profileId"`
	ProfileName      string            `json:"profileName"`
	ExpectedRevision *int64            `json:"expectedRevision"`
	Selected         map[string]string `json:"selected"`
	Files            map[string]string `json:"files"`
}

type rootPrepared struct {
	raw *config.RawConfig
	cfg *config.Config
}

func rootError(code, message string) error {
	return &rootcontrol.Error{Code: code, Message: message}
}

func rootPrivateDir(p string) error {
	if err := os.MkdirAll(p, 0700); err != nil {
		return err
	}
	st, err := os.Lstat(p)
	if err != nil {
		return err
	}
	if !st.IsDir() || !rootPrivate(st) {
		return fmt.Errorf("unsafe data directory: %s", filepath.Base(p))
	}
	return nil
}

func rootReadFile(p string, max int64) ([]byte, error) {
	st, err := os.Lstat(p)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > max {
		return nil, errors.New("invalid local data file")
	}
	return os.ReadFile(p)
}

func rootAtomicWrite(p string, b []byte) error {
	dir := filepath.Dir(p)
	f, err := os.CreateTemp(dir, ".bettbox-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(f.Name(), p); err != nil {
		return err
	}
	// A successful rename is the commit point. A directory fsync is best-effort
	// (some platforms/filesystems do not implement it).
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

func (d *rootDaemon) statePath() string          { return filepath.Join(d.home, "state", "active.json") }
func (d *rootDaemon) slotDir(slot string) string { return filepath.Join(d.home, "config", slot) }

func (d *rootDaemon) persist(s rootIntent) error {
	b, err := json.Marshal(s)
	if err == nil {
		err = rootAtomicWrite(d.statePath(), b)
	}
	if err != nil {
		return rootError("state_write_failed", "could not persist active revision and run intent")
	}
	return nil
}

func (d *rootDaemon) readIntent() (rootIntent, error) {
	var s rootIntent
	b, err := rootReadFile(d.statePath(), 1<<20)
	if errors.Is(err, os.ErrNotExist) {
		return rootIntent{Mode: "rule", Network: rootNetworkTPROXY}, nil
	}
	if err == nil {
		err = rootcontrol.Decode(b, &s)
	}
	if err != nil || s.Revision < 1 || !rootcontrol.IsHex(s.Slot, 16) || !validRootMode(s.Mode) {
		return rootIntent{Mode: "rule", Network: rootNetworkTPROXY}, rootError("state_invalid", "saved configuration metadata is invalid; submit a new configuration")
	}
	if !validRootNetwork(s.Network) {
		s.Network = rootNetworkTPROXY
	}
	return s, nil
}

func validRootNetwork(mode string) bool {
	return mode == rootNetworkTPROXY || mode == rootNetworkTUN
}

var rootPathPart = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
var rootYAMLLine = regexp.MustCompile(`(?m)\bline [0-9]+\b`)

func rootRelativePath(p string) (string, bool) {
	p = strings.TrimPrefix(p, "./")
	if len(p) > 380 || path.Clean(p) != p {
		return "", false
	}
	parts := strings.Split(p, "/")
	if len(parts) < 2 || (parts[0] != "providers" && parts[0] != "rules") {
		return "", false
	}
	for _, part := range parts {
		if !rootPathPart.MatchString(part) || part == "." || part == ".." {
			return "", false
		}
	}
	return p, true
}

func rootHTTP(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && len(raw) <= 4096 && u.Hostname() != "" && (u.Scheme == "https" || u.Scheme == "http")
}

func rootConfigError(err error) error {
	// Some Mihomo parsers embed the entire source line (including passwords) in
	// errors. Return a useful category/line without echoing subscription data.
	if e := rootYAMLLine.FindString(err.Error()); e != "" {
		return rootError("config_invalid", "Mihomo rejected configuration at "+e)
	}
	text := strings.ToLower(err.Error())
	for _, section := range []string{"proxy group", "proxy", "rule", "dns", "geosite", "geoip", "mode"} {
		if strings.Contains(text, section) {
			return rootError("config_invalid", "Mihomo rejected configuration ("+section+")")
		}
	}
	return rootError("config_invalid", "invalid Mihomo configuration mapping or field")
}

func validRootMode(mode string) bool { return mode == "rule" || mode == "global" || mode == "direct" }

func (d *rootDaemon) stage(p rootPayload) (slot string, prepared *rootPrepared, err error) {
	if len(p.YAML) == 0 || len(p.YAML) > rootMaxYAML || len(p.Files) > 48 || len(p.Selected) > 512 || len(p.ProfileID) > 128 || len(p.ProfileName) > 512 {
		return "", nil, rootError("bad_request", "configuration, files or profile metadata exceed limits")
	}
	for name, selected := range p.Selected {
		if !rootLabel(name) || !rootLabel(selected) {
			return "", nil, rootError("bad_request", "invalid policy selection")
		}
	}
	slot, err = rootcontrol.RandomHex(16)
	if err != nil {
		return "", nil, err
	}
	dir := d.slotDir(slot)
	if err := rootPrivateDir(dir); err != nil {
		return "", nil, err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dir)
		}
	}()
	var size int
	for rel, encoded := range p.Files {
		name, ok := rootRelativePath(rel)
		if !ok || name != rel || len(encoded) > base64.StdEncoding.EncodedLen(rootMaxFiles) {
			return "", nil, rootError("path_forbidden", "file provider uploads must use relative providers/ or rules/ paths")
		}
		raw, err := base64.StdEncoding.DecodeString(encoded)
		size += len(raw)
		if err != nil || size > rootMaxFiles || len(raw) == 0 {
			return "", nil, rootError("bad_request", "invalid file provider content or size")
		}
		dst := filepath.Join(dir, "files", filepath.FromSlash(name))
		if err := rootPrivateDir(filepath.Dir(dst)); err != nil {
			return "", nil, err
		}
		if err := rootAtomicWrite(dst, raw); err != nil {
			return "", nil, err
		}
	}
	if err := rootAtomicWrite(filepath.Join(dir, "profile.yaml"), []byte(p.YAML)); err != nil {
		return "", nil, err
	}
	prepared, err = d.prepare(slot)
	return slot, prepared, err
}

func (d *rootDaemon) prepare(slot string) (*rootPrepared, error) {
	if !rootcontrol.IsHex(slot, 16) {
		return nil, rootError("state_invalid", "invalid configuration slot")
	}
	dir := d.slotDir(slot)
	content, err := rootReadFile(filepath.Join(dir, "profile.yaml"), rootMaxYAML)
	if err != nil {
		return nil, rootError("config_missing", "saved configuration is missing or unreadable")
	}
	var document yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader(content))
	if err := dec.Decode(&document); err != nil {
		return nil, rootConfigError(err)
	}
	if len(document.Content) != 1 || document.Content[0].Kind != yaml.MappingNode || dec.Decode(new(yaml.Node)) != io.EOF {
		return nil, rootError("config_invalid", "expected one YAML mapping document")
	}
	raw, err := config.UnmarshalRawConfig(patchYamlShortID(content))
	if err != nil {
		return nil, rootConfigError(err)
	}
	// App profiles control rules and outbounds, not the daemon or OS. Normalize
	// all inbound/privileged settings before any Mihomo parser applies options.
	raw.Port, raw.SocksPort, raw.RedirPort, raw.TProxyPort, raw.MixedPort = 0, 0, 0, 0, 0
	raw.AllowLan, raw.BindAddress, raw.Authentication = false, "127.0.0.1", nil
	raw.ShadowSocksConfig, raw.VmessConfig = "", ""
	raw.Listeners, raw.Tunnels = nil, nil
	raw.Tun, raw.IPTables, raw.TuicServer, raw.NTP = config.RawTun{}, config.RawIPTables{}, config.RawTuicServer{}, config.RawNTP{}
	raw.ExternalController, raw.ExternalControllerTLS, raw.ExternalControllerUnix, raw.ExternalControllerPipe = "", "", "", ""
	raw.ExternalUI, raw.ExternalUIURL, raw.ExternalUIName, raw.ExternalDohServer = "", "", "", ""
	raw.TLS = config.RawTLS{}
	raw.Interface, raw.RoutingMark = "", rootBypassMark
	switch raw.FindProcessMode {
	case process.FindProcessOff, process.FindProcessStrict, process.FindProcessAlways:
	default:
		return nil, rootError("config_invalid", "invalid process lookup mode")
	}
	for _, address := range []string{raw.GeoXUrl.GeoIp, raw.GeoXUrl.Mmdb, raw.GeoXUrl.ASN, raw.GeoXUrl.GeoSite} {
		if !validRootGeoURL(address) {
			return nil, rootError("config_invalid", "geodata sources must use HTTP or HTTPS")
		}
	}
	raw.GeoAutoUpdate = false         // Updates remain explicit app actions, using the configured HTTP sources.
	raw.Profile.StoreSelected = false // only active.json owns choices
	raw.DNS.Listen = ""
	if d.network != "" {
		raw.DNS.Enable = true
		// Preserve the system's IPv6 stack and make the transparent dual-stack
		// listener usable. AAAA generation remains a per-profile DNS choice.
		raw.IPv6 = true
	}
	if err := d.prepareProviders(dir, raw); err != nil {
		return nil, err
	}
	preloadBundledRuleSets(raw)
	cfg, err := config.ParseRawConfig(raw)
	if err != nil {
		return nil, rootConfigError(err)
	}
	return &rootPrepared{raw, cfg}, nil
}

func (d *rootDaemon) prepareProviders(dir string, raw *config.RawConfig) error {
	if len(raw.RuleProvider)+len(raw.ProxyProvider) > 128 {
		return rootError("config_invalid", "too many providers (limit 128)")
	}
	for _, group := range []struct {
		name   string
		values map[string]map[string]any
	}{{"rules", raw.RuleProvider}, {"proxies", raw.ProxyProvider}} {
		for name, p := range group.values {
			kind, _ := p["type"].(string)
			id := sha256.Sum256([]byte(group.name + "\x00" + name))
			dst := filepath.Join(dir, "providers", fmt.Sprintf("%x", id[:16]))
			switch kind {
			case "http":
				if u, _ := p["url"].(string); !rootHTTP(u) {
					return rootError("config_invalid", "provider URL must be HTTP or HTTPS")
				}
				// Ignore App-specific HTTP cache paths (including absolute ones).
				p["path"] = dst
			case "file":
				rel, _ := p["path"].(string)
				bundle, _ := p["path-in-bundle"].(string)
				if rel != "" {
					normal, valid := rootRelativePath(rel)
					if !valid && (bundle == "" || group.name != "rules") {
						return rootError("path_forbidden", "file provider requires a relative providers/ or rules/ path")
					}
					if valid {
						file := filepath.Join(dir, "files", filepath.FromSlash(normal))
						if st, err := os.Lstat(file); err == nil && st.Mode().IsRegular() {
							p["path"] = file
							continue
						}
					}
				}
				if bundle == "" || group.name != "rules" {
					return rootError("provider_file_missing", "file provider contents were not included")
				}
				p["path"] = dst
			case "inline":
				delete(p, "path")
			default:
				return rootError("config_unsupported", "only HTTP, file and inline providers are supported")
			}
		}
	}
	return nil
}

func rootLabel(s string) bool { return s != "" && len(s) <= 512 && !strings.ContainsAny(s, "\x00\r\n") }

func rootSelection(cfg *config.Config, selected map[string]string) map[string]string {
	out := map[string]string{}
	for name, value := range selected {
		if _, g, ok := proxyGroupOf(cfg.Proxies[name]); ok {
			for _, p := range g.Proxies() {
				if p.Name() == value {
					out[name] = value
					break
				}
			}
		}
	}
	return out
}

func rootSelect(cfg *config.Config, s rootIntent) {
	var mode tunnel.TunnelMode
	if validRootMode(s.Mode) {
		_ = mode.UnmarshalText([]byte(s.Mode))
		cfg.General.Mode = mode
		tunnel.SetMode(mode)
	}
	patchSelectGroup(s.Selected)
}

func rootCloneIntent(s rootIntent) rootIntent { s.Selected = maps.Clone(s.Selected); return s }

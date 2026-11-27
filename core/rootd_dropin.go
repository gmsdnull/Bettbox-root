//go:build bettboxd

package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// A headless configuration channel: root drops a Mihomo profile into the
// module's private directory and the daemon picks it up without the App and
// without a control connection. Everything is still parsed by the same
// transactional path the App uses (validation, revision, provider init).
const (
	rootDropinYAML  = "incoming.yml"
	rootDropinFiles = "incoming.d"
	rootDropinPoll  = 2 * time.Second
	rootDropinID    = "dropin"
)

type rootDropin struct {
	Fingerprint string `json:"fingerprint,omitempty"`
	Revision    int64  `json:"revision,omitempty"`
	At          int64  `json:"at,omitempty"`
	File        string `json:"file,omitempty"`
	ErrorCode   string `json:"errorCode,omitempty"`
	Message     string `json:"message,omitempty"`
}

func (d *rootDaemon) dropinYAMLPath() string { return filepath.Join(d.home, "config", rootDropinYAML) }
func (d *rootDaemon) dropinFilesPath() string {
	return filepath.Join(d.home, "config", rootDropinFiles)
}
func (d *rootDaemon) dropinStatePath() string { return filepath.Join(d.home, "state", "dropin.json") }
func (d *rootDaemon) dropinNoStart() bool {
	_, err := os.Lstat(filepath.Join(d.home, "config", "no-autostart"))
	return err == nil
}

// readDropin builds the payload from incoming.yml plus optional provider files
// under incoming.d. The fingerprint covers both, so editing either one triggers
// exactly one re-apply.
func (d *rootDaemon) readDropin() (rootPayload, string, error) {
	content, err := rootReadFile(d.dropinYAMLPath(), rootMaxYAML)
	if err != nil {
		return rootPayload{}, "", err
	}
	if len(strings.TrimSpace(string(content))) == 0 {
		return rootPayload{}, "", rootError("config_invalid", "incoming.yml is empty")
	}
	p := rootPayload{
		YAML:        string(content),
		ProfileID:   rootDropinID,
		ProfileName: rootDropinYAML,
		Selected:    map[string]string{},
		Files:       map[string]string{},
	}
	sum := sha256.New()
	fmt.Fprintf(sum, "%d %s\n", len(content), sha256.Sum256(content))
	dir := d.dropinFilesPath()
	if st, err := os.Lstat(dir); err == nil {
		if !st.IsDir() || st.Mode()&fs.ModeSymlink != 0 {
			return rootPayload{}, "", rootError("path_forbidden", "incoming.d must be a real directory")
		}
		var rels []string
		err = filepath.WalkDir(dir, func(p string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				if entry.Type()&fs.ModeSymlink != 0 {
					return filepath.SkipDir
				}
				return nil
			}
			if !entry.Type().IsRegular() {
				return nil
			}
			rel, err := filepath.Rel(dir, p)
			if err != nil {
				return err
			}
			rels = append(rels, filepath.ToSlash(rel))
			return nil
		})
		if err != nil {
			return rootPayload{}, "", rootError("path_forbidden", "incoming.d could not be read")
		}
		sort.Strings(rels)
		if len(rels) > 48 {
			return rootPayload{}, "", rootError("bad_request", "incoming.d holds more than 48 provider files")
		}
		var total int
		for _, rel := range rels {
			name, ok := rootRelativePath(rel)
			if !ok || name != rel {
				return rootPayload{}, "", rootError("path_forbidden", "provider files must live under incoming.d/providers/ or incoming.d/rules/")
			}
			raw, err := rootReadFile(filepath.Join(dir, filepath.FromSlash(rel)), rootMaxFiles)
			if err != nil || len(raw) == 0 {
				return rootPayload{}, "", rootError("provider_file_missing", "a provider file in incoming.d is unreadable or empty")
			}
			total += len(raw)
			if total > rootMaxFiles {
				return rootPayload{}, "", rootError("bad_request", "incoming.d exceeds the provider size limit")
			}
			p.Files[name] = base64.StdEncoding.EncodeToString(raw)
			fmt.Fprintf(sum, "%s %d %s\n", name, len(raw), sha256.Sum256(raw))
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return rootPayload{}, "", rootError("path_forbidden", "incoming.d could not be inspected")
	}
	return p, hex.EncodeToString(sum.Sum(nil)), nil
}

func (d *rootDaemon) loadDropin() {
	b, err := rootReadFile(d.dropinStatePath(), 1<<16)
	if err != nil {
		return
	}
	var rec rootDropin
	if json.Unmarshal(b, &rec) == nil {
		d.dropin = rec
	}
}

func (d *rootDaemon) saveDropin(rec rootDropin) {
	b, err := json.Marshal(rec)
	if err == nil {
		err = rootAtomicWrite(d.dropinStatePath(), b)
	}
	if err != nil {
		logError("dropin state could not be persisted: %v", rootPublicError(err).Code)
		return
	}
	d.dropin = rec
}

// watchDropin applies a changed profile once it has been stable for one poll,
// so a half-written file is never parsed. A failure is not retried until the
// file changes again.
func (d *rootDaemon) watchDropin(ctx context.Context) {
	tick := time.NewTicker(rootDropinPoll)
	defer tick.Stop()
	// Start from the last applied fingerprint: a restart must not re-apply an
	// unchanged profile, because active.json already restored the runtime.
	stable, seen, lastErr := "", d.dropin.Fingerprint, ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		p, fingerprint, err := d.readDropin()
		if errors.Is(err, os.ErrNotExist) {
			stable, lastErr = "", ""
			continue
		}
		if err != nil {
			if lastErr != err.Error() && d.dropinBusy() {
				lastErr = err.Error()
				d.noteDropinError(err)
				<-d.op
			}
			continue
		}
		lastErr = ""
		if fingerprint != stable {
			stable = fingerprint
			continue
		}
		if fingerprint == seen {
			continue
		}
		if !d.dropinBusy() {
			continue
		}
		if err := d.applyDropin(p); err != nil {
			seen = fingerprint
			d.noteDropinError(err)
			<-d.op
			continue
		}
		seen = fingerprint
		d.saveDropin(rootDropin{Fingerprint: fingerprint, Revision: d.intent.Revision, At: time.Now().UnixMilli(), File: rootDropinYAML})
		d.publish()
		<-d.op
	}
}

// dropinBusy takes the daemon operation lock without waiting, so a drop-in
// never races an App request or the watchdog.
func (d *rootDaemon) dropinBusy() bool {
	select {
	case d.op <- struct{}{}:
		return true
	default:
		return false
	}
}

func (d *rootDaemon) applyDropin(p rootPayload) (err error) {
	defer func() {
		if recover() != nil {
			err = rootError("core_failed", "drop-in configuration could not be applied")
		}
	}()
	done := d.watchOperation()
	defer done()
	_, err = d.applyWithStart(p, false, !d.dropinNoStart())
	return err
}

func (d *rootDaemon) noteDropinError(err error) {
	e := rootPublicError(err)
	logError("drop-in configuration rejected: %s", e.Code)
	rec := rootDropin{At: time.Now().UnixMilli(), File: rootDropinYAML, ErrorCode: e.Code, Message: e.Message}
	// Keep the last successful revision and fingerprint visible.
	rec.Revision, rec.Fingerprint = d.dropin.Revision, d.dropin.Fingerprint
	d.saveDropin(rec)
	d.publish()
}

// importDropin copies a local file into the watched path. The watcher owns
// validation and activation, so an import can never bypass the transaction.
func importDropin(home, src string) (any, error) {
	if !filepath.IsAbs(src) {
		return nil, errors.New("import requires an absolute source path")
	}
	content, err := rootReadFile(src, rootMaxYAML)
	if err != nil || len(strings.TrimSpace(string(content))) == 0 {
		return nil, errors.New("source profile is unreadable, empty or too large")
	}
	if err := rootPrivateDir(filepath.Join(home, "config")); err != nil {
		return nil, errors.New("configuration directory is not private")
	}
	if err := rootAtomicWrite(filepath.Join(home, "config", rootDropinYAML), content); err != nil {
		return nil, errors.New("could not queue the profile")
	}
	return map[string]any{"queued": rootDropinYAML, "bytes": len(content)}, nil
}

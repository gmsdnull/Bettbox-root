//go:build bettboxd

package main

import (
	"bufio"
	"io"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/metacubex/mihomo/component/process"
	C "github.com/metacubex/mihomo/constant"
)

func parseRootProcessPackages(reader io.Reader) map[uint32]string {
	packages := make(map[uint32]string)
	scanner := bufio.NewScanner(reader)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 {
			continue
		}
		uid, err := strconv.ParseUint(fields[1], 10, 32)
		if err == nil && uid > 0 {
			if _, exists := packages[uint32(uid)]; !exists {
				packages[uint32(uid)] = fields[0]
			}
		}
	}
	return packages
}

func initRootPackageResolver() {
	if runtime.GOOS != "android" {
		return
	}
	var lock sync.Mutex
	var loaded time.Time
	var packages map[uint32]string
	process.DefaultPackageNameResolver = func(metadata *C.Metadata) (string, error) {
		if metadata.Uid == 0 {
			return "", process.ErrNotFound
		}
		lock.Lock()
		defer lock.Unlock()
		if packages == nil || time.Since(loaded) >= time.Minute {
			loaded = time.Now()
			packages = make(map[uint32]string)
			if file, err := os.Open("/data/system/packages.list"); err == nil {
				packages = parseRootProcessPackages(file)
				_ = file.Close()
			}
		}
		name := packages[metadata.Uid]
		if name == "" {
			name = packages[metadata.Uid%100000]
		}
		if name == "" {
			return "", process.ErrNotFound
		}
		return name, nil
	}
}

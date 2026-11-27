//go:build bettboxd

package main

import (
	"fmt"
	"os"
	"testing"

	"github.com/metacubex/mihomo/component/profile/cachefile"
	"github.com/metacubex/mihomo/constant"
)

// Mihomo's Bolt cache is a process singleton. Keep it outside individual
// t.TempDir lifetimes and close it before cleanup, including on Windows.
func TestMain(tests *testing.M) {
	home, err := os.MkdirTemp("", "bettbox-root-test-cache-")
	if err != nil {
		panic(err)
	}
	constant.SetHomeDir(home)
	cache := cachefile.Cache()
	code := tests.Run()
	if cache.DB != nil {
		if err := cache.Close(); err != nil {
			fmt.Fprintln(os.Stderr, "close test cache:", err)
			code = 1
		}
	}
	if err := os.RemoveAll(home); err != nil {
		fmt.Fprintln(os.Stderr, "remove test cache:", err)
		code = 1
	}
	os.Exit(code)
}

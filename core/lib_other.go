//go:build !android && cgo && !bettboxd

package main

func nextHandle(action *Action, result ActionResult) bool {
	return false
}

func purgeNativeMemory() {}

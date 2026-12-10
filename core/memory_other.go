//go:build !bettboxd && !windows && !(linux && !android) && !(android && cgo)

package main

func purgeNativeMemory() {}

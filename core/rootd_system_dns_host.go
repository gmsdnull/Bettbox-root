//go:build !android && bettboxd

package main

import "context"

func rootStartSystemDNS(context.Context, *rootDaemon) {}

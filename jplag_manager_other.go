//go:build !windows && !linux

package main

func jpFree(string) int64 { return -1 }

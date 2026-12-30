package main

import "syscall"

func jpFree(path string) int64 {
	var info syscall.Statfs_t
	if syscall.Statfs(path, &info) != nil {
		return -1
	}
	return int64(info.Bavail) * int64(info.Bsize)
}

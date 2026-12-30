package main

import "golang.org/x/sys/windows"

func jpFree(path string) int64 {
	p, err := windows.UTF16PtrFromString(path)
	var free uint64
	if err != nil || windows.GetDiskFreeSpaceEx(p, &free, nil, nil) != nil {
		return -1
	}
	return int64(free)
}

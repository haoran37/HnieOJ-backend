package main

import (
	"os"
	"syscall"
	"time"
)

func collectDashboardMetrics(m object) {
	before, _ := os.ReadFile("/proc/stat")
	total, idle, ok := dashboardTicks(string(before))
	if info, err := os.ReadFile("/proc/meminfo"); err == nil {
		m["memory"] = dashboardMemory(string(info))
	}
	var disk syscall.Statfs_t
	if syscall.Statfs(env("OJ_DATA", "data"), &disk) == nil && disk.Blocks > 0 && disk.Bsize > 0 && disk.Bavail <= disk.Blocks {
		m["disk"] = dashboardCapacity(disk.Blocks*uint64(disk.Bsize), disk.Bavail*uint64(disk.Bsize))
	}
	if !ok {
		return
	}
	time.Sleep(200 * time.Millisecond)
	after, _ := os.ReadFile("/proc/stat")
	end, rest, ok := dashboardTicks(string(after))
	if ok && end > total && rest >= idle && rest-idle <= end-total {
		m["cpuPercent"] = 100 * float64((end-total)-(rest-idle)) / float64(end-total)
	}
}

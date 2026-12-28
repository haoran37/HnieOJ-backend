package main

import (
	"fmt"
	"strings"
)

// /proc/stat includes guest time in user and nice already.
func dashboardTicks(line string) (total, idle uint64, ok bool) {
	var user, nice, system, wait, irq, soft, steal uint64
	if _, err := fmt.Sscanf(line, "cpu %d %d %d %d %d %d %d %d", &user, &nice, &system, &idle, &wait, &irq, &soft, &steal); err != nil {
		return 0, 0, false
	}
	idle += wait
	return user + nice + system + idle + irq + soft + steal, idle, true
}

func dashboardMemory(info string) object {
	var total, available uint64
	found := false
	for _, line := range strings.Split(info, "\n") {
		if strings.HasPrefix(line, "MemTotal:") {
			fmt.Sscanf(line, "MemTotal: %d kB", &total)
		}
		if strings.HasPrefix(line, "MemAvailable:") {
			_, err := fmt.Sscanf(line, "MemAvailable: %d kB", &available)
			found = err == nil
		}
	}
	if !found || available > total || total == 0 {
		return nil
	}
	return dashboardCapacity(total*1024, available*1024)
}

func dashboardCapacity(total, available uint64) object {
	return object{"total": total, "available": available, "percent": 100 * float64(total-available) / float64(total)}
}

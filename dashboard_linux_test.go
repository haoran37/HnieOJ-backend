package main

import "testing"

func TestDashboardLinuxResources(t *testing.T) {
	t.Setenv("OJ_DATA", t.TempDir())
	metrics := dashboardServer()
	cpu, ok := metrics["cpuPercent"].(float64)
	if !ok || cpu < 0 || cpu > 100 {
		t.Fatal(metrics)
	}
	for _, name := range []string{"disk", "memory"} {
		c, ok := metrics[name].(object)
		if !ok || c == nil || c["total"].(uint64) == 0 || c["percent"].(float64) < 0 || c["percent"].(float64) > 100 {
			t.Fatal(metrics)
		}
	}
}

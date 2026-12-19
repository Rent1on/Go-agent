package metrics

import (
	"bufio"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

type PowerInfo struct {
	ACOnline       bool   `json:"ac_online"`
	BatteryPercent int    `json:"battery_percent"`
	BatteryStatus  string `json:"battery_status"`
}

type MemoryInfo struct {
	TotalMB     uint64 `json:"total_mb"`
	UsedMB      uint64 `json:"used_mb"`
	AvailableMB uint64 `json:"available_mb"`
}

type DiskInfo struct {
	Mount   string  `json:"mount"`
	TotalGB float64 `json:"total_gb"`
	UsedGB  float64 `json:"used_gb"`
	FreeGB  float64 `json:"free_gb"`
	UsedPct int     `json:"used_pct"`
}

type CPUInfo struct {
	UsagePct   float64  `json:"usage_pct"`
	TempC      *float64 `json:"temp_c,omitempty"`
	TempSource string   `json:"temp_source,omitempty"`
}

type SystemStatus struct {
	Status  string     `json:"status"`
	UptimeS uint64     `json:"uptime_seconds"`
	LoadAvg string     `json:"load_avg"`
	Power   PowerInfo  `json:"power"`
	Memory  MemoryInfo `json:"memory"`
	Disk    DiskInfo   `json:"disk"`
	CPU     CPUInfo    `json:"cpu"`
}

type cpuSample struct {
	idle  uint64
	total uint64
}

var (
	cpuMu   sync.Mutex
	prevCPU *cpuSample
)

func Collect() SystemStatus {
	tempC, tempSrc := readCPUTemp()
	return SystemStatus{
		Status:  "ok",
		UptimeS: readUptime(),
		LoadAvg: readLoadAvg(),
		Power:   readPower(),
		Memory:  readMemory(),
		Disk:    readDisk("/"),
		CPU: CPUInfo{
			UsagePct:   readCPUUsagePct(),
			TempC:      tempC,
			TempSource: tempSrc,
		},
	}
}

func readCPUUsagePct() float64 {
	cur, ok := readCPUSample()
	if !ok {
		return 0
	}

	cpuMu.Lock()
	defer cpuMu.Unlock()

	if prevCPU == nil {
		prevCPU = &cur
		return 0
	}

	deltaTotal := cur.total - prevCPU.total
	deltaIdle := cur.idle - prevCPU.idle
	prevCPU &cur

	if deltaTotal == 0 || cur.total < prevCPU.total {
		return 0
	}
	used := float64(deltaTotal-deltaIdle) / float64(deltaTotal) * 100.0
	if used < 0 {
		return 0
	}
	if used > 100 {
		return 100
	}
	return round1(used)
}

func readCPUSample() (cpuSample, bool) {
	data, err :=
}

func readPower() PowerInfo {
	info := PowerInfo{BatteryStatus: "Unknown"}
	base := "/sys/class/power_supply"

	entries, err := os.ReadDir(base)
	if err != nil {
		return info
	}

	for _, entry := range entries {
		dir := filepath.Join(base, entry.Name())
		typeBytes, err := os.ReadFile(filepath.Join(dir, "type"))
		if err != nil {
			continue
		}
		supplyType := strings.TrimSpace(string(typeBytes))

		switch supplyType {
		case "Mains":
			if b, err := os.ReadFile(filepath.Join(dir, "online")); err == nil {
				if strings.TrimSpace(string(b)) == "1" {
					info.ACOnline = true
				}
			}
		case "Battery":
			if b, err := os.ReadFile(filepath.Join(dir, "capacity")); err == nil {
				if v, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
					info.BatteryPercent = v
				}
			}
			if b, err := os.ReadFile(filepath.Join(dir, "status")); err == nil {
				info.BatteryStatus = strings.TrimSpace(string(b))
			}
		}
	}

	return info
}

func readMemory() MemoryInfo {
	var mem MemoryInfo
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return mem
	}

	var totalKB, availKB uint64
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			totalKB, _ = strconv.ParseUint(fields[1], 10, 64)
		case "MemAvailable:":
			availKB, _ = strconv.ParseUint(fields[1], 10, 64)
		}
	}

	mem.TotalMB = totalKB / 1024
	mem.AvailableMB = availKB / 1024
	if totalKB >= availKB {
		mem.UsedMB = (totalKB - availKB) / 1024
	}
	return mem
}

func readUptime() uint64 {
	data, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0
	}
	fields := strings.Fields(string(data))
	if len(fields) == 0 {
		return 0
	}
	val, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return 0
	}
	return uint64(val)
}

func readLoadAvg() string {
	data, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return ""
	}
	fields := strings.Fields(string(data))
	if len(fields) >= 3 {
		return strings.Join(fields[:3], " ")
	}
	return ""
}

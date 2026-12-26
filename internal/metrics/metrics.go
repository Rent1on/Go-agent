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
	HasBattery     bool   `json:"-"`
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
		Power:   ReadPower(),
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
	prevCPU = &cur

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
	data, err := os.ReadFile("/proc/stat")
	if err != nil {
		return cpuSample{}, false
	}

	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "cpu ") {
			continue
		}
		fields := strings.Fields(line)[1:]
		if len(fields) < 4 {
			return cpuSample{}, false
		}
		var vals []uint64
		for _, f := range fields {
			v, err := strconv.ParseUint(f, 10, 64)
			if err != nil {
				return cpuSample{}, false
			}
			vals = append(vals, v)
		}
		idle := vals[3]
		if len(vals) > 4 {
			idle += vals[4]
		}
		var total uint64
		for _, v := range vals {
			total += v
		}
		return cpuSample{idle: idle, total: total}, true
	}
	return cpuSample{}, false
}

func readCPUTemp() (*float64, string) {
	zones, err := filepath.Glob("/sys/class/thermal/thermal_zone*/temp")
	if err != nil {
		return nil, ""
	}

	for _, p := range zones {
		dir := filepath.Dir(p)
		typBytes, _ := os.ReadFile(filepath.Join(dir, "type"))
		typ := strings.ToLower(strings.TrimSpace(string(typBytes)))
		if typ == "" || (!strings.Contains(typ, "cpu") && !strings.Contains(typ, "x86_pkg") && !strings.Contains(typ, "soc") && !strings.Contains(typ, "acpitz")) {
			continue
		}
		if t, ok := parseMilliTemp(p); ok {
			return &t, filepath.Base(dir)
		}
	}

	for _, p := range zones {
		if t, ok := parseMilliTemp(p); ok {
			return &t, filepath.Base(filepath.Dir(p))
		}
	}
	return nil, ""
}

func parseMilliTemp(path string) (float64, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(string(raw)), 64)
	if err != nil {
		return 0, false
	}
	temp := v / 1000.0
	if temp <= 0 || temp >= 130 {
		return 0, false
	}
	return round1(temp), true
}

func readDisk(mount string) DiskInfo {
	var st syscall.Statfs_t
	if err := syscall.Statfs(mount, &st); err != nil {
		return DiskInfo{Mount: mount}
	}
	totalBytes := float64(st.Blocks) * float64(st.Bsize)
	freeBytes := float64(st.Bavail) * float64(st.Bsize)
	usedBytes := totalBytes - freeBytes
	if usedBytes < 0 {
		usedBytes = 0
	}

	const gib = 1024.0 * 1024.0 * 1024.0
	pct := 0
	if totalBytes > 0 {
		pct = int((usedBytes / totalBytes) * 100.0)
	}
	return DiskInfo{
		Mount:   mount,
		TotalGB: round1(totalBytes / gib),
		UsedGB:  round1(usedBytes / gib),
		FreeGB:  round1(freeBytes / gib),
		UsedPct: pct,
	}
}

func round1(v float64) float64 {
	return float64(int(v*10+0.5)) / 10.0
}

// ReadPower: единое чтение питания для метрик и уведомлений
func ReadPower() PowerInfo {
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
		case "Mains", "USB", "UPS":
			if b, err := os.ReadFile(filepath.Join(dir, "online")); err == nil {
				if strings.TrimSpace(string(b)) == "1" {
					info.ACOnline = true
				}
			}
		case "Battery":
			// батарейки мышек и гарнитур не считаем
			if b, err := os.ReadFile(filepath.Join(dir, "scope")); err == nil && strings.TrimSpace(string(b)) == "Device" {
				continue
			}
			if b, err := os.ReadFile(filepath.Join(dir, "capacity")); err == nil {
				if v, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
					info.BatteryPercent = v
					info.HasBattery = true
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

package main

import (
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
)

type Hardware struct {
	OS           string  `json:"os"`
	OSVersion    string  `json:"osVersion"`
	CPU          string  `json:"cpu"`
	Cores        int     `json:"cores"`
	RAMGB        float64 `json:"ramGB"`
	GPU          string  `json:"gpu"`
	VRAMGB       float64 `json:"vramGB"`
	AppleSilicon bool    `json:"appleSilicon"`
	DiskFreeGB   float64 `json:"diskFreeGB"`
	Problem      string  `json:"problem,omitempty"`
}

const gib = 1 << 30

func scanHardware(dir string) Hardware {
	h := Hardware{OS: runtime.GOOS, Cores: runtime.NumCPU(), DiskFreeGB: float64(freeDisk(dir)) / 1e9}
	switch runtime.GOOS {
	case "darwin":
		mem, _ := strconv.ParseFloat(sysctl("hw.memsize"), 64)
		h.RAMGB = mem / gib
		h.CPU = sysctl("machdep.cpu.brand_string")
		// Also right when the Intel build runs under Rosetta.
		h.AppleSilicon = sysctl("hw.optional.arm64") == "1"
		if h.AppleSilicon {
			h.GPU = h.CPU + " (built in)"
		}
		out, _ := exec.Command("/usr/bin/sw_vers", "-productVersion").Output()
		h.OSVersion = strings.TrimSpace(string(out))
		if major, err := strconv.Atoi(strings.Split(h.OSVersion, ".")[0]); err == nil && major < 14 {
			h.Problem = "The AI engine needs macOS 14 (Sonoma) or newer, and this Mac has macOS " + h.OSVersion + ". Update macOS in System Settings, then open this app again."
		}
	case "windows":
		h.RAMGB = float64(windowsRAM()) / gib
		h.CPU = os.Getenv("PROCESSOR_IDENTIFIER")
	default:
		h.RAMGB, h.CPU = linuxInfo()
	}
	if runtime.GOOS != "darwin" {
		h.GPU, h.VRAMGB = nvidia()
	}
	if h.CPU == "" {
		h.CPU = runtime.GOARCH
	}
	if h.Problem == "" && h.RAMGB > 0 && h.RAMGB < 3.5 {
		h.Problem = "This computer has less than 4 GB of memory, which is too little to run an AI model well."
	}
	return h
}

func nvidia() (string, float64) {
	cmd := exec.Command("nvidia-smi", "--query-gpu=name,memory.total", "--format=csv,noheader,nounits")
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return "", 0
	}
	return parseNvidia(string(out))
}

// parseNvidia returns the card with the most memory.
func parseNvidia(out string) (name string, vram float64) {
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		i := strings.LastIndex(line, ",")
		if i < 0 {
			continue
		}
		mb, err := strconv.ParseFloat(strings.TrimSpace(line[i+1:]), 64)
		if err == nil && mb/1024 > vram {
			name, vram = strings.TrimSpace(line[:i]), mb/1024
		}
	}
	return
}

func linuxInfo() (ram float64, cpu string) {
	b, _ := os.ReadFile("/proc/meminfo")
	for _, l := range strings.Split(string(b), "\n") {
		if f := strings.Fields(l); len(f) > 1 && f[0] == "MemTotal:" {
			kb, _ := strconv.ParseFloat(f[1], 64)
			ram = kb * 1024 / gib
		}
	}
	b, _ = os.ReadFile("/proc/cpuinfo")
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(l, "model name") {
			if _, v, ok := strings.Cut(l, ":"); ok {
				return ram, strings.TrimSpace(v)
			}
		}
	}
	return
}

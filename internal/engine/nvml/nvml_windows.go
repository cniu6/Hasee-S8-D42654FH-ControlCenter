//go:build windows

package nvml

import (
	"fmt"
	"sync"
	"syscall"
	"unsafe"
)

// Stats contains live NVIDIA GPU telemetry read via nvml.dll.
type Stats struct {
	Available   bool   `json:"available"`
	Name        string `json:"name"`
	TempC       uint32 `json:"temp_c"`
	UtilGPU     uint32 `json:"util_gpu"`
	UtilMem     uint32 `json:"util_mem"`
	ClockCore   uint32 `json:"clock_core_mhz"`
	ClockMem    uint32 `json:"clock_mem_mhz"`
	PowerW      float64 `json:"power_w"`
	MemUsedMB   uint64 `json:"mem_used_mb"`
	MemTotalMB  uint64 `json:"mem_total_mb"`
	FanPercent  uint32 `json:"fan_percent"`
}

type utilization struct{ GPU, Memory uint32 }
type memoryInfo struct{ Total, Free, Used uint64 }

// Client loads nvml.dll lazily (zero kernel drivers needed).
type Client struct {
	mu          sync.Mutex
	dll         *syscall.LazyDLL
	device      uintptr
	name        string
	initialized bool
}

func New() *Client {
	candidates := []string{
		`nvml.dll`,
		`C:\Windows\System32\nvml.dll`,
		`C:\Program Files\NVIDIA Corporation\NVSMI\nvml.dll`,
	}
	c := &Client{}
	for _, path := range candidates {
		d := syscall.NewLazyDLL(path)
		if d.Load() == nil {
			c.dll = d
			break
		}
	}
	if c.dll == nil {
		return c
	}
	if r, _, _ := c.dll.NewProc("nvmlInit_v2").Call(); r != 0 {
		if r2, _, _ := c.dll.NewProc("nvmlInit").Call(); r2 != 0 {
			return c
		}
	}
	var dev uintptr
	if r, _, _ := c.dll.NewProc("nvmlDeviceGetHandleByIndex_v2").Call(0, uintptr(unsafe.Pointer(&dev))); r != 0 {
		return c
	}
	c.device = dev
	c.initialized = true

	var buf [96]byte
	if r, _, _ := c.dll.NewProc("nvmlDeviceGetName").Call(dev, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf))); r == 0 {
		n := 0
		for n < len(buf) && buf[n] != 0 {
			n++
		}
		c.name = string(buf[:n])
	}
	return c
}

func (c *Client) Read() Stats {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.initialized {
		return Stats{}
	}
	s := Stats{Available: true, Name: c.name}
	var t uint32
	if r, _, _ := c.dll.NewProc("nvmlDeviceGetTemperature").Call(c.device, 0, uintptr(unsafe.Pointer(&t))); r == 0 {
		s.TempC = t
	}
	var u utilization
	if r, _, _ := c.dll.NewProc("nvmlDeviceGetUtilizationRates").Call(c.device, uintptr(unsafe.Pointer(&u))); r == 0 {
		s.UtilGPU = u.GPU
		s.UtilMem = u.Memory
	}
	var clk uint32
	if r, _, _ := c.dll.NewProc("nvmlDeviceGetClockInfo").Call(c.device, 0, uintptr(unsafe.Pointer(&clk))); r == 0 {
		s.ClockCore = clk
	}
	if r, _, _ := c.dll.NewProc("nvmlDeviceGetClockInfo").Call(c.device, 2, uintptr(unsafe.Pointer(&clk))); r == 0 {
		s.ClockMem = clk
	}
	var mw uint32
	if r, _, _ := c.dll.NewProc("nvmlDeviceGetPowerUsage").Call(c.device, uintptr(unsafe.Pointer(&mw))); r == 0 {
		s.PowerW = float64(mw) / 1000.0
	}
	var mem memoryInfo
	if r, _, _ := c.dll.NewProc("nvmlDeviceGetMemoryInfo").Call(c.device, uintptr(unsafe.Pointer(&mem))); r == 0 {
		s.MemUsedMB = mem.Used / (1024 * 1024)
		s.MemTotalMB = mem.Total / (1024 * 1024)
	}
	var fan uint32
	if r, _, _ := c.dll.NewProc("nvmlDeviceGetFanSpeed").Call(c.device, uintptr(unsafe.Pointer(&fan))); r == 0 {
		s.FanPercent = fan
	}
	return s
}

func (c *Client) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.initialized && c.dll != nil {
		_, _, _ = c.dll.NewProc("nvmlShutdown").Call()
		c.initialized = false
	}
}

func (c *Client) StatusString() string {
	if !c.initialized {
		return "NVML 不可用"
	}
	return fmt.Sprintf("NVML 就绪 (%s)", c.name)
}

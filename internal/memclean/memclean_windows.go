//go:build windows

package memclean

import (
	"fmt"
	"runtime"
	"runtime/debug"
	"syscall"
	"unsafe"
)

var (
	kernel32                       = syscall.NewLazyDLL("kernel32.dll")
	psapi                          = syscall.NewLazyDLL("psapi.dll")
	procGetCurrentProcess          = kernel32.NewProc("GetCurrentProcess")
	procSetProcessWorkingSetSizeEx = kernel32.NewProc("SetProcessWorkingSetSizeEx")
	procGlobalMemoryStatusEx       = kernel32.NewProc("GlobalMemoryStatusEx")
	procOpenProcess                = kernel32.NewProc("OpenProcess")
	procCloseHandle                = kernel32.NewProc("CloseHandle")
	procEmptyWorkingSet            = psapi.NewProc("EmptyWorkingSet")
	procEnumProcesses              = psapi.NewProc("EnumProcesses")
)

const (
	processQueryLimitedInfo = 0x1000
	processSetQuota         = 0x0100
)

type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

// Report summarizes a memory reclamation pass.
type Report struct {
	SelfBeforeMB   float64
	SelfAfterMB    float64
	SysAvailBefore float64
	SysAvailAfter  float64
	SysFreedMB     float64
	ProcessesTrim  int
	Summary        string
}

func SetGoMemoryLimitMB(mb int) {
	if mb < 16 {
		mb = 64
	}
	debug.SetMemoryLimit(int64(mb) * 1024 * 1024)
}

func SelfAllocMB() float64 {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return float64(ms.Sys) / (1024 * 1024)
}

func availPhysMB() float64 {
	var ms memoryStatusEx
	ms.Length = uint32(unsafe.Sizeof(ms))
	if ok, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&ms))); ok == 0 {
		return 0
	}
	return float64(ms.AvailPhys) / (1024 * 1024)
}

// TrimSelf runs Go GC, returns unused heap spans to Windows, and trims our working set.
func TrimSelf() Report {
	r := Report{
		SelfBeforeMB:   SelfAllocMB(),
		SysAvailBefore: availPhysMB(),
	}
	runtime.GC()
	debug.FreeOSMemory()
	h, _, _ := procGetCurrentProcess.Call()
	minusOne := ^uintptr(0)
	_, _, _ = procSetProcessWorkingSetSizeEx.Call(h, minusOne, minusOne, 0)
	r.SelfAfterMB = SelfAllocMB()
	r.SysAvailAfter = availPhysMB()
	r.SysFreedMB = r.SysAvailAfter - r.SysAvailBefore
	r.Summary = fmt.Sprintf("已回收自身内存 (Go Sys %.1f→%.1f MB，系统可用 %+.0f MB)", r.SelfBeforeMB, r.SelfAfterMB, r.SysFreedMB)
	return r
}

// TrimSystem gently calls EmptyWorkingSet on accessible user-mode processes
// plus full Go GC + self working-set release. Skips protected/system processes cleanly.
func TrimSystem() Report {
	r := TrimSelf()
	var pids [2048]uint32
	var needed uint32
	if ok, _, _ := procEnumProcesses.Call(uintptr(unsafe.Pointer(&pids[0])), uintptr(len(pids)*4), uintptr(unsafe.Pointer(&needed))); ok == 0 {
		return r
	}
	count := int(needed / 4)
	trimmed := 0
	selfPID := uint32(syscall.Getpid())
	for i := 0; i < count; i++ {
		pid := pids[i]
		if pid <= 4 || pid == selfPID {
			continue
		}
		h, _, _ := procOpenProcess.Call(processQueryLimitedInfo|processSetQuota, 0, uintptr(pid))
		if h == 0 {
			continue
		}
		ok, _, _ := procEmptyWorkingSet.Call(h)
		if ok != 0 {
			trimmed++
		}
		_, _, _ = procCloseHandle.Call(h)
	}
	r.ProcessesTrim = trimmed
	r.SysAvailAfter = availPhysMB()
	r.SysFreedMB = r.SysAvailAfter - r.SysAvailBefore
	if r.SysFreedMB < 0 {
		r.SysFreedMB = 0
	}
	r.Summary = fmt.Sprintf("已清理 %d 个进程工作集，释放约 %.0f MB 物理/提交内存", trimmed, r.SysFreedMB)
	return r
}

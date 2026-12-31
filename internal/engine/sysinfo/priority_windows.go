//go:build windows

package sysinfo

const (
	priorityNormal      = 0x00000020
	priorityAboveNormal = 0x00008000
	priorityHigh        = 0x00000080
)

var procSetPriorityClass = kernel32.NewProc("SetPriorityClass")
var procGetCurrentProcess = kernel32.NewProc("GetCurrentProcess")

// SetProcessPriority sets the daemon's Windows scheduling priority ("normal", "above_normal", "high").
func SetProcessPriority(level string) bool {
	var cls uintptr = priorityNormal
	switch level {
	case "high":
		cls = priorityHigh
	case "above_normal":
		cls = priorityAboveNormal
	}
	h, _, _ := procGetCurrentProcess.Call()
	ok, _, _ := procSetPriorityClass.Call(h, cls)
	return ok != 0
}

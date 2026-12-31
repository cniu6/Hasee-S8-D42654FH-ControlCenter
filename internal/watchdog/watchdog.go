package watchdog

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"shenzhou_fan/internal/engine/pawnio"
	"shenzhou_fan/internal/process"
)

const (
	DefaultTimeout      = 30 * time.Second
	HeartbeatInterval   = 3 * time.Second
	MaxRelaunchAttempts = 3
	RelaunchWindow      = 10 * time.Minute
	relaunchHistoryFile = "relaunch_history.json"
)

// Config holds parameters for launching and running the detached watchdog.
type Config struct {
	ParentPID     int
	HeartbeatPath string // legacy fallback only when ParentPID == 0
	ModulePath    string
	Timeout       time.Duration
	StateDir      string
	CrashLogPath  string
	RelaunchMode  string // "tray" | "service" | "none"
}

// Handle keeps the parent-side Win32 kernel event handles for zero-disk pulsing.
type Handle struct {
	hbEv   syscall.Handle
	stopEv syscall.Handle
}

func (h *Handle) Pulse() {
	if h != nil && h.hbEv != 0 {
		procSetEvent.Call(uintptr(h.hbEv))
	}
}

func (h *Handle) Stop() {
	if h == nil {
		return
	}
	if h.stopEv != 0 {
		procSetEvent.Call(uintptr(h.stopEv))
		procCloseHandle.Call(uintptr(h.stopEv))
		h.stopEv = 0
	}
	if h.hbEv != 0 {
		procCloseHandle.Call(uintptr(h.hbEv))
		h.hbEv = 0
	}
}

func kernelEventNames(pid int) (hbName, stopName string) {
	return fmt.Sprintf(`Local\ShenzhouFan_WD_HB_%d`, pid), fmt.Sprintf(`Local\ShenzhouFan_WD_STOP_%d`, pid)
}

func newKernelEvents(pid int) (*Handle, error) {
	hbName, stopName := kernelEventNames(pid)
	hbPtr, err := syscall.UTF16PtrFromString(hbName)
	if err != nil {
		return nil, err
	}
	stopPtr, err := syscall.UTF16PtrFromString(stopName)
	if err != nil {
		return nil, err
	}
	// Auto-reset heartbeat event, initially non-signaled.
	hbR, _, e := procCreateEventW.Call(0, 0, 0, uintptr(unsafe.Pointer(hbPtr)))
	if hbR == 0 {
		return nil, fmt.Errorf("CreateEventW(%s): %w", hbName, e)
	}
	// Manual-reset stop event, initially non-signaled.
	stopR, _, e := procCreateEventW.Call(0, 1, 0, uintptr(unsafe.Pointer(stopPtr)))
	if stopR == 0 {
		procCloseHandle.Call(hbR)
		return nil, fmt.Errorf("CreateEventW(%s): %w", stopName, e)
	}
	return &Handle{hbEv: syscall.Handle(hbR), stopEv: syscall.Handle(stopR)}, nil
}

func HeartbeatPath(stateDir string) string {
	return filepath.Join(stateDir, fmt.Sprintf("heartbeat-%d.txt", os.Getpid()))
}

func WriteHeartbeat(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(strconv.FormatInt(time.Now().UnixNano(), 10)), 0o644)
}

var (
	kernel32                   = syscall.NewLazyDLL("kernel32.dll")
	procOpenProcess            = kernel32.NewProc("OpenProcess")
	procGetExitCodeProcess     = kernel32.NewProc("GetExitCodeProcess")
	procCloseHandle            = kernel32.NewProc("CloseHandle")
	procCreateEventW           = kernel32.NewProc("CreateEventW")
	procOpenEventW             = kernel32.NewProc("OpenEventW")
	procSetEvent               = kernel32.NewProc("SetEvent")
	procWaitForMultipleObjects = kernel32.NewProc("WaitForMultipleObjects")
	procWaitForSingleObject    = kernel32.NewProc("WaitForSingleObject")
)

const (
	processQueryLimitedInformation = 0x1000
	synchronizeAccess              = 0x00100000
	stillActive                    = 259
	waitObject0                    = 0
	waitTimeout                    = 0x00000102
)

func isPIDAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, _, _ := procOpenProcess.Call(processQueryLimitedInformation, 0, uintptr(pid))
	if h == 0 {
		return false
	}
	defer procCloseHandle.Call(h)
	var code uint32
	ok, _, _ := procGetExitCodeProcess.Call(h, uintptr(unsafe.Pointer(&code)))
	if ok == 0 {
		return false
	}
	return code == stillActive
}

// CleanStaleHeartbeats removes leftover heartbeat-*.txt files belonging to
// dead processes (or legacy file-based watchdogs) so StateDir stays clean.
func CleanStaleHeartbeats(stateDir string) int {
	entries, err := os.ReadDir(stateDir)
	if err != nil {
		return 0
	}
	selfPID := os.Getpid()
	removed := 0
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		if !strings.HasPrefix(name, "heartbeat-") || !strings.HasSuffix(name, ".txt") {
			continue
		}
		pidStr := strings.TrimSuffix(strings.TrimPrefix(name, "heartbeat-"), ".txt")
		pid, err := strconv.Atoi(pidStr)
		if err != nil || pid == selfPID || !isPIDAlive(pid) {
			if os.Remove(filepath.Join(stateDir, name)) == nil {
				removed++
			}
		}
	}
	return removed
}

// AllowRelaunch enforces a persistent sliding-window crash-loop limit
// (e.g., max 3 automatic restarts within 10 minutes).
func AllowRelaunch(stateDir string, now time.Time, maxCount int, window time.Duration) (bool, int) {
	if maxCount <= 0 || window <= 0 {
		return false, 0
	}
	histPath := filepath.Join(stateDir, relaunchHistoryFile)
	var stamps []int64
	if raw, err := os.ReadFile(histPath); err == nil {
		_ = json.Unmarshal(raw, &stamps)
	}
	cutoff := now.Add(-window).UnixNano()
	kept := make([]int64, 0, len(stamps)+1)
	for _, ts := range stamps {
		if ts >= cutoff {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= maxCount {
		return false, len(kept)
	}
	kept = append(kept, now.UnixNano())
	_ = os.MkdirAll(stateDir, 0o755)
	if data, err := json.Marshal(kept); err == nil {
		_ = os.WriteFile(histPath, data, 0o644)
	}
	return true, len(kept)
}

func appendCrashNote(path, msg string) {
	if path == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = fmt.Fprintf(f, "[%s] %s\n", time.Now().Format("2006-01-02 15:04:05"), msg)
}

func Start(cfg Config, logger *log.Logger) (*Handle, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	pid := cfg.ParentPID
	if pid <= 0 {
		pid = os.Getpid()
	}
	h, err := newKernelEvents(pid)
	if err != nil {
		return nil, err
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	mode := cfg.RelaunchMode
	if mode == "" {
		mode = "none"
	}
	args := []string{
		"--watchdog",
		"--watchdog-pid", strconv.Itoa(pid),
		"--watchdog-timeout", strconv.Itoa(int(timeout.Seconds())),
		"--pawnio-module", cfg.ModulePath,
		"--watchdog-state-dir", cfg.StateDir,
		"--watchdog-crash-log", cfg.CrashLogPath,
		"--watchdog-relaunch-mode", mode,
	}
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = process.HiddenSysProcAttr()
	if err := cmd.Start(); err != nil {
		h.Stop()
		return nil, err
	}
	if logger != nil {
		logger.Printf("看门狗已启动（纯内核事件·零写盘）pid=%d parent=%d timeout=%s relaunch=%s", cmd.Process.Pid, pid, timeout, mode)
	}
	return h, nil
}

func recoverAndRelaunch(cfg Config, logger *log.Logger, reason string) {
	if logger != nil {
		logger.Print(reason)
	}
	appendCrashNote(cfg.CrashLogPath, reason)

	dev, err := pawnio.Open(cfg.ModulePath, logger)
	if err == nil {
		w := pawnio.NewWriter(dev, logger)
		ctx0, c0 := context.WithTimeout(context.Background(), 3*time.Second)
		_, _ = w.WriteBit(ctx0, 0xC3, 0x01, false)
		c0()
		ctx1, c1 := context.WithTimeout(context.Background(), 3*time.Second)
		w.WriteByte(ctx1, 0x2C, 0xFF)
		c1()
		ctx2, c2 := context.WithTimeout(context.Background(), 3*time.Second)
		w.WriteByte(ctx2, 0x2D, 0xFF)
		c2()
		_ = dev.Close()
	}
	if cfg.HeartbeatPath != "" {
		_ = os.Remove(cfg.HeartbeatPath)
	}

	if cfg.RelaunchMode != "tray" && cfg.RelaunchMode != "service" {
		return
	}
	ok, count := AllowRelaunch(cfg.StateDir, time.Now(), MaxRelaunchAttempts, RelaunchWindow)
	if !ok {
		stopMsg := fmt.Sprintf("10 分钟内已触发 %d 次异常重启，已停止自动拉起防死循环（风扇保持 BIOS 安全自动曲线）", count)
		if logger != nil {
			logger.Print(stopMsg)
		}
		appendCrashNote(cfg.CrashLogPath, stopMsg)
		return
	}

	exe, err := os.Executable()
	if err != nil {
		return
	}
	args := []string{"--tray-only", "--replace"}
	if cfg.RelaunchMode == "service" {
		args = []string{"--service", "--replace"}
	}
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = process.HiddenSysProcAttr()
	if err := cmd.Start(); err != nil {
		errMsg := fmt.Sprintf("看门狗自动重启失败 (%s): %v", strings.Join(args, " "), err)
		if logger != nil {
			logger.Print(errMsg)
		}
		appendCrashNote(cfg.CrashLogPath, errMsg)
		return
	}
	okMsg := fmt.Sprintf("看门狗已自动重启主程序 (%d/%d): %s (pid=%d)", count, MaxRelaunchAttempts, strings.Join(args, " "), cmd.Process.Pid)
	if logger != nil {
		logger.Print(okMsg)
	}
	appendCrashNote(cfg.CrashLogPath, okMsg)
}

func runKernelWatchLoop(cfg Config, logger *log.Logger) {
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	hbName, stopName := kernelEventNames(cfg.ParentPID)
	hbPtr, _ := syscall.UTF16PtrFromString(hbName)
	stopPtr, _ := syscall.UTF16PtrFromString(stopName)

	hParent, _, _ := procOpenProcess.Call(synchronizeAccess, 0, uintptr(cfg.ParentPID))
	if hParent == 0 {
		return
	}
	defer procCloseHandle.Call(hParent)

	hStop, _, _ := procOpenEventW.Call(synchronizeAccess, 0, uintptr(unsafe.Pointer(stopPtr)))
	if hStop == 0 {
		return
	}
	defer procCloseHandle.Call(hStop)

	hHB, _, _ := procOpenEventW.Call(synchronizeAccess, 0, uintptr(unsafe.Pointer(hbPtr)))
	if hHB == 0 {
		return
	}
	defer procCloseHandle.Call(hHB)

	handles := [3]uintptr{hStop, hParent, hHB}
	timeoutMS := uint32(timeout.Milliseconds())
	for {
		r, _, _ := procWaitForMultipleObjects.Call(3, uintptr(unsafe.Pointer(&handles[0])), 0, uintptr(timeoutMS))
		switch r {
		case waitObject0: // stop event signaled -> clean exit, zero disk I/O
			return
		case waitObject0 + 2: // heartbeat pulse received
			continue
		case waitObject0 + 1: // parent process exited
			time.Sleep(50 * time.Millisecond)
			if sr, _, _ := procWaitForSingleObject.Call(hStop, 0); sr == waitObject0 {
				return
			}
			recoverAndRelaunch(cfg, logger, fmt.Sprintf("看门狗检测到父进程 (pid=%d) 异常退出，立即释放 EC 风扇控制权至 BIOS (0xFF)", cfg.ParentPID))
			return
		case waitTimeout:
			recoverAndRelaunch(cfg, logger, fmt.Sprintf("看门狗检测到心跳超时 (%s)，立即释放 EC 风扇控制权至 BIOS (0xFF)", timeout))
			return
		default:
			return
		}
	}
}

// RunLoop executes in the detached watchdog process. Prefers zero-disk Win32
// kernel events when ParentPID > 0, keeping file polling only as a legacy fallback.
func RunLoop(cfg Config, logger *log.Logger) {
	if cfg.ParentPID > 0 {
		runKernelWatchLoop(cfg, logger)
		return
	}
	if cfg.HeartbeatPath == "" {
		return
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		raw, err := os.ReadFile(cfg.HeartbeatPath)
		if err != nil {
			return
		}
		ns, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
		if err != nil {
			continue
		}
		age := time.Since(time.Unix(0, ns))
		if age <= timeout {
			continue
		}
		recoverAndRelaunch(cfg, logger, fmt.Sprintf("看门狗检测到心跳超时 (%s > %s)，立即释放 EC 风扇控制权至 BIOS (0xFF)", age.Round(time.Second), timeout))
		return
	}
}

//go:build windows

package session

import (
	"context"
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const (
	th32csSnapProcess          = 0x00000002
	wtsConnectStateInfoClass   = 8
	wtsActive                  = 0
	tokenElevationTypeClass    = 18
	tokenLinkedTokenClass      = 19
	tokenSessionIDClass        = 12
	tokenElevationTypeLimited  = 3
	securityImpersonation      = 2
	tokenPrimary               = 1
	maximumAllowed             = 0x02000000
	createUnicodeEnvironment   = 0x00000400
	createNoWindow             = 0x08000000
	invalidSessionID           = 0xFFFFFFFF
	invalidHandleValue         = ^uintptr(0)
	maxRetriesPerSession       = 3
)

type processEntry32W struct {
	Size            uint32
	CntUsage        uint32
	ProcessID       uint32
	DefaultHeapID   uintptr
	ModuleID        uint32
	CntThreads      uint32
	ParentProcessID uint32
	PriClassBase    int32
	Flags           uint32
	ExeFile         [260]uint16
}

var (
	kernel32                      = syscall.NewLazyDLL("kernel32.dll")
	wtsapi32                      = syscall.NewLazyDLL("wtsapi32.dll")
	advapi32                      = syscall.NewLazyDLL("advapi32.dll")
	userenv                       = syscall.NewLazyDLL("userenv.dll")
	procWTSGetActiveConsoleSessID = kernel32.NewProc("WTSGetActiveConsoleSessionId")
	procCreateToolhelp32Snapshot  = kernel32.NewProc("CreateToolhelp32Snapshot")
	procProcess32FirstW           = kernel32.NewProc("Process32FirstW")
	procProcess32NextW            = kernel32.NewProc("Process32NextW")
	procProcessIdToSessionId      = kernel32.NewProc("ProcessIdToSessionId")
	procCloseHandle               = kernel32.NewProc("CloseHandle")
	procWTSQuerySessionInfoW      = wtsapi32.NewProc("WTSQuerySessionInformationW")
	procWTSFreeMemory             = wtsapi32.NewProc("WTSFreeMemory")
	procWTSQueryUserToken         = wtsapi32.NewProc("WTSQueryUserToken")
	procGetTokenInformation       = advapi32.NewProc("GetTokenInformation")
	procSetTokenInformation       = advapi32.NewProc("SetTokenInformation")
	procDuplicateTokenEx          = advapi32.NewProc("DuplicateTokenEx")
	procCreateProcessAsUserW      = advapi32.NewProc("CreateProcessAsUserW")
	procCreateEnvironmentBlock    = userenv.NewProc("CreateEnvironmentBlock")
	procDestroyEnvironmentBlock   = userenv.NewProc("DestroyEnvironmentBlock")
)

// FindReadyDesktopSession returns the active interactive console session ID
// once the session is connected (WTSActive) and explorer.exe is running in it.
func FindReadyDesktopSession() (uint32, bool) {
	r, _, _ := procWTSGetActiveConsoleSessID.Call()
	sid := uint32(r)
	if sid == 0 || sid == invalidSessionID {
		return 0, false
	}
	var buf uintptr
	var bytesRet uint32
	ok, _, _ := procWTSQuerySessionInfoW.Call(
		0,
		uintptr(sid),
		wtsConnectStateInfoClass,
		uintptr(unsafe.Pointer(&buf)),
		uintptr(unsafe.Pointer(&bytesRet)),
	)
	if ok == 0 || buf == 0 || bytesRet < 4 {
		return 0, false
	}
	state := *(*int32)(unsafe.Pointer(buf))
	procWTSFreeMemory.Call(buf)
	if state != wtsActive {
		return 0, false
	}
	if !HasProcessInSession(sid, "explorer.exe") {
		return 0, false
	}
	return sid, true
}

// HasProcessInSession reports whether a process with the given image name
// (case-insensitive) is currently running inside session sid.
func HasProcessInSession(sid uint32, exeName string) bool {
	snap, _, _ := procCreateToolhelp32Snapshot.Call(th32csSnapProcess, 0)
	if snap == 0 || snap == invalidHandleValue {
		return false
	}
	defer procCloseHandle.Call(snap)

	var pe processEntry32W
	pe.Size = uint32(unsafe.Sizeof(pe))
	ok, _, _ := procProcess32FirstW.Call(snap, uintptr(unsafe.Pointer(&pe)))
	for ok != 0 {
		name := syscall.UTF16ToString(pe.ExeFile[:])
		if strings.EqualFold(name, exeName) {
			var pSid uint32
			if r, _, _ := procProcessIdToSessionId.Call(uintptr(pe.ProcessID), uintptr(unsafe.Pointer(&pSid))); r != 0 && pSid == sid {
				return true
			}
		}
		ok, _, _ = procProcess32NextW.Call(snap, uintptr(unsafe.Pointer(&pe)))
	}
	return false
}

func quoteArg(s string, forceQuote bool) string {
	if !forceQuote && s != "" && !strings.ContainsAny(s, " \t\n\v\"") {
		return s
	}
	var b strings.Builder
	b.WriteByte('"')
	backslashes := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '\\':
			backslashes++
		case '"':
			b.WriteString(strings.Repeat(`\`, backslashes*2+1))
			b.WriteByte('"')
			backslashes = 0
		default:
			if backslashes > 0 {
				b.WriteString(strings.Repeat(`\`, backslashes))
				backslashes = 0
			}
			b.WriteByte(c)
		}
	}
	if backslashes > 0 {
		b.WriteString(strings.Repeat(`\`, backslashes*2))
	}
	b.WriteByte('"')
	return b.String()
}

func quoteCommandLine(exePath string, args ...string) string {
	parts := make([]string, 0, 1+len(args))
	parts = append(parts, quoteArg(exePath, true))
	for _, a := range args {
		parts = append(parts, quoteArg(a, false))
	}
	return strings.Join(parts, " ")
}

// SpawnElevatedInSession launches exePath inside interactive session sid using
// the user's linked elevated token (if split-admin UAC token) without prompting UAC.
// Must be called from a Session 0 SYSTEM service context.
func SpawnElevatedInSession(sid uint32, exePath string, args ...string) (uint32, error) {
	var userTok syscall.Handle
	if ok, _, err := procWTSQueryUserToken.Call(uintptr(sid), uintptr(unsafe.Pointer(&userTok))); ok == 0 {
		return 0, fmt.Errorf("WTSQueryUserToken(session=%d): %w", sid, err)
	}
	defer procCloseHandle.Call(uintptr(userTok))

	srcTok := userTok
	var elevType uint32
	var retLen uint32
	if ok, _, _ := procGetTokenInformation.Call(
		uintptr(userTok),
		tokenElevationTypeClass,
		uintptr(unsafe.Pointer(&elevType)),
		4,
		uintptr(unsafe.Pointer(&retLen)),
	); ok != 0 && elevType == tokenElevationTypeLimited {
		var linkedTok syscall.Handle
		if ok2, _, _ := procGetTokenInformation.Call(
			uintptr(userTok),
			tokenLinkedTokenClass,
			uintptr(unsafe.Pointer(&linkedTok)),
			unsafe.Sizeof(linkedTok),
			uintptr(unsafe.Pointer(&retLen)),
		); ok2 != 0 && linkedTok != 0 {
			srcTok = linkedTok
			defer procCloseHandle.Call(uintptr(linkedTok))
		}
	}

	var primaryTok syscall.Handle
	if ok, _, err := procDuplicateTokenEx.Call(
		uintptr(srcTok),
		maximumAllowed,
		0,
		securityImpersonation,
		tokenPrimary,
		uintptr(unsafe.Pointer(&primaryTok)),
	); ok == 0 {
		return 0, fmt.Errorf("DuplicateTokenEx: %w", err)
	}
	defer procCloseHandle.Call(uintptr(primaryTok))

	if ok, _, err := procSetTokenInformation.Call(
		uintptr(primaryTok),
		tokenSessionIDClass,
		uintptr(unsafe.Pointer(&sid)),
		4,
	); ok == 0 {
		return 0, fmt.Errorf("SetTokenInformation(TokenSessionId=%d): %w", sid, err)
	}

	var env uintptr
	if ok, _, _ := procCreateEnvironmentBlock.Call(uintptr(unsafe.Pointer(&env)), uintptr(userTok), 0); ok != 0 && env != 0 {
		defer procDestroyEnvironmentBlock.Call(env)
	}

	desktopPtr, err := syscall.UTF16PtrFromString(`winsta0\default`)
	if err != nil {
		return 0, err
	}
	exePtr, err := syscall.UTF16PtrFromString(exePath)
	if err != nil {
		return 0, err
	}
	cmdLine, err := syscall.UTF16FromString(quoteCommandLine(exePath, args...))
	if err != nil {
		return 0, err
	}
	workDirPtr, err := syscall.UTF16PtrFromString(filepath.Dir(exePath))
	if err != nil {
		return 0, err
	}

	var si syscall.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Desktop = desktopPtr
	var pi syscall.ProcessInformation

	flags := uint32(createUnicodeEnvironment | createNoWindow)
	if ok, _, err := procCreateProcessAsUserW.Call(
		uintptr(primaryTok),
		uintptr(unsafe.Pointer(exePtr)),
		uintptr(unsafe.Pointer(&cmdLine[0])),
		0,
		0,
		0,
		uintptr(flags),
		env,
		uintptr(unsafe.Pointer(workDirPtr)),
		uintptr(unsafe.Pointer(&si)),
		uintptr(unsafe.Pointer(&pi)),
	); ok == 0 {
		return 0, fmt.Errorf("CreateProcessAsUserW(session=%d): %w", sid, err)
	}
	if pi.Process != 0 {
		procCloseHandle.Call(uintptr(pi.Process))
	}
	if pi.Thread != 0 {
		procCloseHandle.Call(uintptr(pi.Thread))
	}
	return pi.ProcessId, nil
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// WatchAndSpawnDesktopTray monitors the active console session from Session 0
// (--service). Once a user desktop with explorer.exe is active, it spawns the
// elevated silent tray binary with args (typically --tray-only --replace) and
// waits for ctx cancellation (graceful shutdown takeover signal).
func WatchAndSpawnDesktopTray(ctx context.Context, exePath string, args []string, logger *log.Logger) {
	attempts := make(map[uint32]int)
	var lastSID uint32

	for {
		if ctx.Err() != nil {
			return
		}
		sid, ok := FindReadyDesktopSession()
		if !ok {
			if !sleepCtx(ctx, 2*time.Second) {
				return
			}
			continue
		}
		if sid != lastSID {
			lastSID = sid
		}
		if attempts[sid] >= maxRetriesPerSession {
			if !sleepCtx(ctx, 2*time.Second) {
				return
			}
			continue
		}

		// Give Shell_TrayWnd a moment to settle right after logon.
		if !sleepCtx(ctx, 1500*time.Millisecond) {
			return
		}
		attempts[sid]++
		pid, err := SpawnElevatedInSession(sid, exePath, args...)
		if err != nil {
			if logger != nil {
				logger.Printf("会话 %d 自动拉起桌面托盘失败 (%d/%d): %v", sid, attempts[sid], maxRetriesPerSession, err)
			}
			if !sleepCtx(ctx, 10*time.Second) {
				return
			}
			continue
		}
		if logger != nil {
			logger.Printf("已在桌面会话 %d 拉起管理员静默托盘 pid=%d (%d/%d)，等待接管退出信号", sid, pid, attempts[sid], maxRetriesPerSession)
		}
		// Wait for the spawned tray to signal Global\ShenzhouFan_Shutdown.
		if !sleepCtx(ctx, 15*time.Second) {
			return
		}
		if attempts[sid] >= maxRetriesPerSession && logger != nil {
			logger.Printf("会话 %d 已达最大拉起次数 (%d)，继续保持 Session 0 后台控风守护", sid, maxRetriesPerSession)
		} else if !sleepCtx(ctx, 10*time.Second) {
			return
		}
	}
}

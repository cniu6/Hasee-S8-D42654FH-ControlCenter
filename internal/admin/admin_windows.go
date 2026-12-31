//go:build windows

package admin

import (
	"fmt"
	"os"
	"strings"
	"syscall"
	"unsafe"
)

var (
	advapi32                 = syscall.NewLazyDLL("advapi32.dll")
	kernel32                 = syscall.NewLazyDLL("kernel32.dll")
	shell32                  = syscall.NewLazyDLL("shell32.dll")
	procGetCurrentProcess    = kernel32.NewProc("GetCurrentProcess")
	procCloseHandle          = kernel32.NewProc("CloseHandle")
	procOpenProcessToken     = advapi32.NewProc("OpenProcessToken")
	procGetTokenInformation  = advapi32.NewProc("GetTokenInformation")
	procShellExecuteW        = shell32.NewProc("ShellExecuteW")
)

const (
	tokenQuery     = 0x0008
	tokenElevation = 20
	swShowNormal   = 1
)

type tokenElevationInfo struct {
	TokenIsElevated uint32
}

// IsElevated reports whether the current process holds an elevated Administrator token.
func IsElevated() bool {
	proc, _, _ := procGetCurrentProcess.Call()
	var token syscall.Handle
	r, _, _ := procOpenProcessToken.Call(proc, tokenQuery, uintptr(unsafe.Pointer(&token)))
	if r == 0 || token == 0 {
		return false
	}
	defer procCloseHandle.Call(uintptr(token))

	var info tokenElevationInfo
	var retLen uint32
	r, _, _ = procGetTokenInformation.Call(
		uintptr(token),
		tokenElevation,
		uintptr(unsafe.Pointer(&info)),
		uintptr(unsafe.Sizeof(info)),
		uintptr(unsafe.Pointer(&retLen)),
	)
	return r != 0 && info.TokenIsElevated != 0
}

// RelaunchElevated invokes the standard Windows UAC prompt ("runas") for the current executable.
func RelaunchElevated(args []string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	quoted := make([]string, 0, len(args))
	for _, a := range args {
		if strings.ContainsAny(a, " \t\"") {
			quoted = append(quoted, `"`+strings.ReplaceAll(a, `"`, `\"`)+`"`)
		} else {
			quoted = append(quoted, a)
		}
	}
	verbPtr, err := syscall.UTF16PtrFromString("runas")
	if err != nil {
		return err
	}
	exePtr, err := syscall.UTF16PtrFromString(exe)
	if err != nil {
		return err
	}
	paramPtr, err := syscall.UTF16PtrFromString(strings.Join(quoted, " "))
	if err != nil {
		return err
	}
	wd, _ := os.Getwd()
	wdPtr, _ := syscall.UTF16PtrFromString(wd)

	ret, _, callErr := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verbPtr)),
		uintptr(unsafe.Pointer(exePtr)),
		uintptr(unsafe.Pointer(paramPtr)),
		uintptr(unsafe.Pointer(wdPtr)),
		swShowNormal,
	)
	if ret <= 32 {
		return fmt.Errorf("UAC 提权请求被取消或失败 (code=%d): %v", ret, callErr)
	}
	return nil
}

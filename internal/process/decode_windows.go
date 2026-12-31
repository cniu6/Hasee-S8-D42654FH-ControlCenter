//go:build windows

package process

import (
	"syscall"
	"unicode/utf8"
	"unsafe"
)

var (
	kernel32                 = syscall.NewLazyDLL("kernel32.dll")
	procGetOEMCP             = kernel32.NewProc("GetOEMCP")
	procGetACP               = kernel32.NewProc("GetACP")
	procGetSystemDefaultLCID = kernel32.NewProc("GetSystemDefaultLCID")
	procGetLocaleInfoW       = kernel32.NewProc("GetLocaleInfoW")
	procMultiByteToWideChar  = kernel32.NewProc("MultiByteToWideChar")
)

const (
	localeIDefaultANSICodePage = 0x00001004
	localeReturnNumber         = 0x20000000
	utf8CodePage               = 65001
	gbkCodePage                = 936
)

func legacySystemCodePage() uintptr {
	if cp, _, _ := procGetOEMCP.Call(); cp != 0 && cp != utf8CodePage {
		return cp
	}
	if cp, _, _ := procGetACP.Call(); cp != 0 && cp != utf8CodePage {
		return cp
	}
	lcid, _, _ := procGetSystemDefaultLCID.Call()
	if lcid != 0 {
		var cp uint32
		r, _, _ := procGetLocaleInfoW.Call(
			lcid,
			localeIDefaultANSICodePage|localeReturnNumber,
			uintptr(unsafe.Pointer(&cp)),
			uintptr(unsafe.Sizeof(cp)/2),
		)
		if r != 0 && cp != 0 && cp != utf8CodePage {
			return uintptr(cp)
		}
	}
	return gbkCodePage
}

// DecodeOutput converts raw Windows CLI output (UTF-8 or local legacy codepage such as GBK/CP936)
// into clean Go UTF-8 text even when the process manifest sets activeCodePage=UTF-8.
func DecodeOutput(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	if utf8.Valid(b) {
		return string(b)
	}
	cp := legacySystemCodePage()
	n, _, _ := procMultiByteToWideChar.Call(cp, 0, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)), 0, 0)
	if n == 0 {
		return string(b)
	}
	buf := make([]uint16, n)
	n2, _, _ := procMultiByteToWideChar.Call(cp, 0, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)), uintptr(unsafe.Pointer(&buf[0])), n)
	if n2 == 0 {
		return string(b)
	}
	return syscall.UTF16ToString(buf[:n2])
}

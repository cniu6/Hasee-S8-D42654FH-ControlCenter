//go:build windows

package nl5

import (
	"syscall"
	"unsafe"
)

const (
	KeyPath = `SOFTWARE\WOW6432Node\NL5\ControlCenter`

	ValueFanControlStatus = "FanControlStatus"
	ValueFanControlSelect = "FanControlSelect"
	ValueModeBeforeDC     = "ModeBeforeDC"
	ValueWinKey           = "WinKey"
	ValueLEDModule        = "LEDModule"
	ValueUserFan1         = "UserFan1"
	ValueUserFan2         = "UserFan2"
	ValueUserFan3         = "UserFan3"

	hkeyLocalMachine = 0x80000002
	keyRead          = 0x20019
	keySetValue      = 0x0002
	regDWORD         = 4
	regSZ            = 1
)

var (
	advapi32             = syscall.NewLazyDLL("advapi32.dll")
	procRegOpenKeyExW    = advapi32.NewProc("RegOpenKeyExW")
	procRegQueryValueExW = advapi32.NewProc("RegQueryValueExW")
	procRegSetValueExW   = advapi32.NewProc("RegSetValueExW")
	procRegCloseKey      = advapi32.NewProc("RegCloseKey")
)

type State struct {
	Present          bool   `json:"present"`
	FanControlStatus uint32 `json:"fan_control_status"`
	FanControlSelect uint32 `json:"fan_control_select"`
	ModeBeforeDC     uint32 `json:"mode_before_dc"`
	WinKey           uint32 `json:"win_key"`
	LEDModule        uint32 `json:"led_module"`
	UserFan1         string `json:"user_fan_1"`
}

func openKey(access uint32) (syscall.Handle, error) {
	path, err := syscall.UTF16PtrFromString(KeyPath)
	if err != nil {
		return 0, err
	}
	var h syscall.Handle
	r, _, e := procRegOpenKeyExW.Call(uintptr(hkeyLocalMachine), uintptr(unsafe.Pointer(path)), 0, uintptr(access), uintptr(unsafe.Pointer(&h)))
	if r != 0 {
		return 0, e
	}
	return h, nil
}

func readDWORD(h syscall.Handle, name string) (uint32, bool) {
	p, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return 0, false
	}
	var typ, size, val uint32 = 0, 4, 0
	r, _, _ := procRegQueryValueExW.Call(uintptr(h), uintptr(unsafe.Pointer(p)), 0, uintptr(unsafe.Pointer(&typ)), uintptr(unsafe.Pointer(&val)), uintptr(unsafe.Pointer(&size)))
	if r != 0 || typ != regDWORD || size != 4 {
		return 0, false
	}
	return val, true
}

func readString(h syscall.Handle, name string) (string, bool) {
	p, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return "", false
	}
	var typ, size uint32
	r, _, _ := procRegQueryValueExW.Call(uintptr(h), uintptr(unsafe.Pointer(p)), 0, uintptr(unsafe.Pointer(&typ)), 0, uintptr(unsafe.Pointer(&size)))
	if r != 0 || typ != regSZ || size < 2 || size > 4096 {
		return "", false
	}
	buf := make([]uint16, size/2)
	r, _, _ = procRegQueryValueExW.Call(uintptr(h), uintptr(unsafe.Pointer(p)), 0, uintptr(unsafe.Pointer(&typ)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if r != 0 {
		return "", false
	}
	return syscall.UTF16ToString(buf), true
}

func ReadState() State {
	h, err := openKey(keyRead)
	if err != nil {
		return State{}
	}
	defer procRegCloseKey.Call(uintptr(h))
	st := State{Present: true}
	st.FanControlStatus, _ = readDWORD(h, ValueFanControlStatus)
	st.FanControlSelect, _ = readDWORD(h, ValueFanControlSelect)
	st.ModeBeforeDC, _ = readDWORD(h, ValueModeBeforeDC)
	st.WinKey, _ = readDWORD(h, ValueWinKey)
	st.LEDModule, _ = readDWORD(h, ValueLEDModule)
	st.UserFan1, _ = readString(h, ValueUserFan1)
	return st
}

func FanControlStatus() (uint32, bool) {
	h, err := openKey(keyRead)
	if err != nil {
		return 0, false
	}
	defer procRegCloseKey.Call(uintptr(h))
	return readDWORD(h, ValueFanControlStatus)
}

func SetDWORD(name string, value uint32) bool {
	h, err := openKey(keyRead | keySetValue)
	if err != nil {
		return false
	}
	defer procRegCloseKey.Call(uintptr(h))
	p, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return false
	}
	v := value
	r, _, _ := procRegSetValueExW.Call(uintptr(h), uintptr(unsafe.Pointer(p)), 0, uintptr(regDWORD), uintptr(unsafe.Pointer(&v)), 4)
	return r == 0
}

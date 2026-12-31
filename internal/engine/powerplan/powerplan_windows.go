//go:build windows

package powerplan

import (
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"shenzhou_fan/internal/process"
)

type Scheme struct {
	GUID   string `json:"guid"`
	Name   string `json:"name"`
	Active bool   `json:"active"`
}

const (
	accessScheme   uint32 = 16 // ACCESS_SCHEME
	errNoMoreItems uintptr = 259 // ERROR_NO_MORE_ITEMS
)

var (
	powrprof                  = windows.NewLazySystemDLL("powrprof.dll")
	procPowerEnumerate        = powrprof.NewProc("PowerEnumerate")
	procPowerReadFriendlyName = powrprof.NewProc("PowerReadFriendlyName")
	procPowerGetActiveScheme  = powrprof.NewProc("PowerGetActiveScheme")
	procPowerSetActiveScheme  = powrprof.NewProc("PowerSetActiveScheme")
)

var lineRe = regexp.MustCompile(`([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})\s*\(([^)]*)\)(\s*\*)?`)

func formatGUID(g windows.GUID) string {
	return strings.ToLower(strings.Trim(g.String(), "{}"))
}

func readFriendlyName(g windows.GUID) string {
	var bufSize uint32
	ret, _, _ := procPowerReadFriendlyName.Call(
		0,
		uintptr(unsafe.Pointer(&g)),
		0,
		0,
		0,
		uintptr(unsafe.Pointer(&bufSize)),
	)
	if bufSize == 0 || (ret != 0 && ret != uintptr(syscall.ERROR_MORE_DATA)) {
		return ""
	}
	buf := make([]byte, bufSize)
	ret, _, _ = procPowerReadFriendlyName.Call(
		0,
		uintptr(unsafe.Pointer(&g)),
		0,
		0,
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&bufSize)),
	)
	if ret != 0 || bufSize < 2 {
		return ""
	}
	u16 := unsafe.Slice((*uint16)(unsafe.Pointer(&buf[0])), int(bufSize)/2)
	return strings.TrimSpace(windows.UTF16ToString(u16))
}

// List enumerates all Windows power schemes natively via powrprof.dll (UTF-16LE, zero subprocesses),
// falling back to powercfg /list only if the native API returns no schemes and errors unexpectedly.
func List() ([]Scheme, error) {
	var activeGUID windows.GUID
	var hasActive bool
	var activePtr *windows.GUID
	if ret, _, _ := procPowerGetActiveScheme.Call(0, uintptr(unsafe.Pointer(&activePtr))); ret == 0 && activePtr != nil {
		activeGUID = *activePtr
		hasActive = true
		defer windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(activePtr))))
	}

	var list []Scheme
	var lastErr uintptr
	for index := uint32(0); ; index++ {
		var guid windows.GUID
		sz := uint32(unsafe.Sizeof(guid))
		ret, _, _ := procPowerEnumerate.Call(
			0,
			0,
			0,
			uintptr(accessScheme),
			uintptr(index),
			uintptr(unsafe.Pointer(&guid)),
			uintptr(unsafe.Pointer(&sz)),
		)
		if ret == errNoMoreItems {
			break
		}
		if ret != 0 {
			lastErr = ret
			break
		}
		name := readFriendlyName(guid)
		guidStr := formatGUID(guid)
		if name == "" {
			name = guidStr
		}
		list = append(list, Scheme{
			GUID:   guidStr,
			Name:   name,
			Active: hasActive && guid == activeGUID,
		})
	}

	if len(list) == 0 && lastErr != 0 {
		return listPowerCfgFallback()
	}
	return list, nil
}

func listPowerCfgFallback() ([]Scheme, error) {
	cmd := exec.Command("powercfg.exe", "/list")
	cmd.SysProcAttr = process.HiddenSysProcAttr()
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	var list []Scheme
	for _, line := range strings.Split(process.DecodeOutput(out), "\n") {
		if m := lineRe.FindStringSubmatch(line); m != nil {
			list = append(list, Scheme{
				GUID:   strings.ToLower(m[1]),
				Name:   strings.TrimSpace(m[2]),
				Active: strings.TrimSpace(m[3]) == "*",
			})
		}
	}
	return list, nil
}

// SetActive activates a Windows power scheme by GUID natively via PowerSetActiveScheme,
// falling back to powercfg /setactive if needed.
func SetActive(guid string) error {
	guid = strings.TrimSpace(guid)
	if guid == "" {
		return fmt.Errorf("empty power plan guid")
	}
	norm := "{" + strings.Trim(guid, "{}") + "}"
	if g, err := windows.GUIDFromString(norm); err == nil {
		if ret, _, _ := procPowerSetActiveScheme.Call(0, uintptr(unsafe.Pointer(&g))); ret == 0 {
			return nil
		}
	}
	cmd := exec.Command("powercfg.exe", "/setactive", strings.Trim(guid, "{}"))
	cmd.SysProcAttr = process.HiddenSysProcAttr()
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("powercfg /setactive: %w (%s)", err, strings.TrimSpace(process.DecodeOutput(out)))
	}
	return nil
}

// FindByKeyword picks a matching power plan (e.g. "HighPerformance", "Gaming", "Office", "平衡").
func FindByKeyword(schemes []Scheme, keywords ...string) (Scheme, bool) {
	for _, kw := range keywords {
		kwl := strings.ToLower(kw)
		for _, s := range schemes {
			if strings.Contains(strings.ToLower(s.Name), kwl) {
				return s, true
			}
		}
	}
	return Scheme{}, false
}

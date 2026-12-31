//go:build windows

package hwswitch

import (
	"fmt"
	"os/exec"
	"strings"

	"shenzhou_fan/internal/process"
)

// Known Quanta NL5 Camera HWIDs recovered from official Camera.ini.
var CameraHWIDs = []string{
	`USB\VID_0408&PID_2094&REV_0004&MI_00`,
	`USB\VID_0408&PID_209D&REV_0004&MI_00`,
}

type DeviceState struct {
	Found   bool   `json:"found"`
	Enabled bool   `json:"enabled"`
	ID      string `json:"id"`
	Status  string `json:"status"`
}

func QueryCamera() DeviceState {
	for _, id := range CameraHWIDs {
		cmd := exec.Command("pnputil.exe", "/enum-devices", "/instanceid", id)
		cmd.SysProcAttr = process.HiddenSysProcAttr()
		out, err := cmd.Output()
		if err == nil {
			txt := process.DecodeOutput(out)
			if strings.Contains(txt, id) {
				enabled := !strings.Contains(strings.ToLower(txt), "disabled") && !strings.Contains(txt, "已禁用")
				status := "已启用"
				if !enabled {
					status = "已禁用"
				}
				return DeviceState{Found: true, Enabled: enabled, ID: id, Status: status}
			}
		}
	}
	// Fallback search by USB camera VID_0408
	cmd := exec.Command("pnputil.exe", "/enum-devices", "/class", "Camera")
	cmd.SysProcAttr = process.HiddenSysProcAttr()
	out, err := cmd.Output()
	if err == nil {
		txt := process.DecodeOutput(out)
		for _, line := range strings.Split(txt, "\n") {
			if strings.Contains(line, "VID_0408") || strings.Contains(line, `USB\`) {
				parts := strings.SplitN(line, ":", 2)
				if len(parts) == 2 {
					id := strings.TrimSpace(parts[1])
					enabled := !strings.Contains(txt, "已禁用") && !strings.Contains(strings.ToLower(txt), "disabled")
					return DeviceState{Found: true, Enabled: enabled, ID: id, Status: map[bool]string{true: "已启用", false: "已禁用"}[enabled]}
				}
			}
		}
	}
	return DeviceState{Found: false, Status: "未检测到摄像头"}
}

func SetDeviceEnabled(instanceID string, enabled bool) error {
	if instanceID == "" {
		return fmt.Errorf("未指定设备实例 ID")
	}
	verb := "/disable-device"
	if enabled {
		verb = "/enable-device"
	}
	cmd := exec.Command("pnputil.exe", verb, instanceID)
	cmd.SysProcAttr = process.HiddenSysProcAttr()
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("pnputil %s: %w (%s)", verb, err, strings.TrimSpace(process.DecodeOutput(out)))
	}
	return nil
}

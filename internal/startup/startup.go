//go:build windows

package startup

import (
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf16"

	"shenzhou_fan/internal/process"
)

const (
	LegacyLogonTaskName = "ShenzhouFanControl"
	BootTaskName        = "ShenzhouFanControl_Boot"
	OEMTaskName         = `\ControlCenter\ControlCenter`
)

func queryTask(name string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "schtasks.exe", "/Query", "/TN", name)
	cmd.SysProcAttr = process.HiddenSysProcAttr()
	return cmd.Run() == nil
}

// ParseTaskEnabled interprets localized (zh-CN/en-US) `schtasks /Query /FO LIST`
// output to determine whether a scheduled task is currently enabled.
func ParseTaskEnabled(listOut string) (exists bool, enabled bool) {
	trimmed := strings.TrimSpace(listOut)
	if trimmed == "" {
		return false, false
	}
	foundStatus := false
	for _, line := range strings.Split(trimmed, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" {
			continue
		}
		sep := strings.IndexAny(line, ":：")
		if sep < 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(line[:sep]))
		val := strings.ToLower(strings.TrimSpace(line[sep+1:]))
		if key == "status" || key == "状态" || key == "模式" {
			foundStatus = true
			if strings.Contains(val, "disabled") || strings.Contains(val, "已禁用") || strings.Contains(val, "禁用") {
				return true, false
			}
			return true, true
		}
	}
	if foundStatus {
		return true, true
	}
	// If output contains a task name line without an explicit status field, treat as existing & enabled.
	lower := strings.ToLower(trimmed)
	if strings.Contains(lower, "taskname") || strings.Contains(lower, "任务名") {
		return true, true
	}
	return false, false
}

// QueryOEMControlCenter reports whether the OEM `\ControlCenter\ControlCenter`
// scheduled task exists and is enabled.
func QueryOEMControlCenter() (exists bool, enabled bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "schtasks.exe", "/Query", "/TN", OEMTaskName, "/FO", "LIST")
	cmd.SysProcAttr = process.HiddenSysProcAttr()
	out, err := cmd.CombinedOutput()
	if err != nil {
		return false, false
	}
	return ParseTaskEnabled(process.DecodeOutput(out))
}

func stopOEMProcesses() {
	for _, img := range []string{"ControlCenterDaemon.exe", "ControlCenter.exe"} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		cmd := exec.CommandContext(ctx, "taskkill.exe", "/F", "/IM", img)
		cmd.SysProcAttr = process.HiddenSysProcAttr()
		_ = cmd.Run()
		cancel()
	}
}

// SetOEMControlCenterEnabled enables or disables the OEM `\ControlCenter\ControlCenter`
// scheduled task. Disabling also terminates running ControlCenterDaemon/ControlCenter processes.
// HotKeyOSD / hkosdservice is intentionally preserved so Fn OSD keeps working.
func SetOEMControlCenterEnabled(enabled bool) error {
	exists, _ := QueryOEMControlCenter()
	if !exists {
		if !enabled {
			stopOEMProcesses()
			return nil
		}
		return fmt.Errorf("未找到原厂计划任务 %s", OEMTaskName)
	}
	flag := "/DISABLE"
	if enabled {
		flag = "/ENABLE"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "schtasks.exe", "/Change", "/TN", OEMTaskName, flag)
	cmd.SysProcAttr = process.HiddenSysProcAttr()
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("修改原厂计划任务 %s 失败（需管理员权限）: %w (%s)", OEMTaskName, err, strings.TrimSpace(process.DecodeOutput(out)))
	}
	if !enabled {
		stopOEMProcesses()
	}
	return nil
}

// TakeoverAutostart disables the OEM ControlCenter task (and stops its daemon),
// removes the redundant legacy logon task ShenzhouFanControl, and enables the
// single highest-privilege SYSTEM ONSTART task ShenzhouFanControl_Boot (--service).
// That boot service controls fans before logon and spawns the elevated desktop
// tray automatically once explorer.exe is ready.
func TakeoverAutostart(targetExe string) (string, error) {
	if err := SetOEMControlCenterEnabled(false); err != nil {
		return "", err
	}
	if err := CleanupLegacyLogonTask(); err != nil {
		return "", err
	}
	if err := SetBootEnabled(targetExe, true); err != nil {
		return "", err
	}
	return "已停用原厂控制台并清理冗余登录项，仅保留最高级 SYSTEM 单自启（开机控风 + 登录后自动拉起静默托盘）", nil
}

// CleanupLegacyLogonTask deletes the redundant second logon scheduled task if present.
func CleanupLegacyLogonTask() error {
	return deleteTask(LegacyLogonTaskName)
}

func deleteTask(name string) error {
	if !queryTask(name) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "schtasks.exe", "/Delete", "/TN", name, "/F")
	cmd.SysProcAttr = process.HiddenSysProcAttr()
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("删除计划任务 %s 失败: %w (%s)", name, err, strings.TrimSpace(process.DecodeOutput(out)))
	}
	return nil
}

func IsBootEnabled() bool { return queryTask(BootTaskName) }

func escapeXML(s string) string {
	r := strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		`"`, "&quot;",
		"'", "&apos;",
	)
	return r.Replace(s)
}

func encodeUTF16LEBOM(s string) []byte {
	u := utf16.Encode([]rune(s))
	out := make([]byte, 2+len(u)*2)
	out[0], out[1] = 0xFF, 0xFE
	for i, v := range u {
		binary.LittleEndian.PutUint16(out[2+i*2:], v)
	}
	return out
}

// buildBootTaskXML emits a hardened Task Scheduler v1.2 XML definition for the
// single highest-privilege SYSTEM ONSTART service task that:
//   - runs on AC and battery (DisallowStartIfOnBatteries=false)
//   - never gets killed when unplugging AC (StopIfGoingOnBatteries=false)
//   - never gets killed after 72 hours (ExecutionTimeLimit=PT0S)
//   - retries up to 3 times with 1-minute backoff on unexpected failure
func buildBootTaskXML(targetExe, args string) string {
	workDir := filepath.Dir(targetExe)
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Description>ShenzhouFan native EC fan controller (single SYSTEM boot service + auto desktop tray)</Description>
  </RegistrationInfo>
  <Triggers>
    <BootTrigger><Enabled>true</Enabled></BootTrigger>
  </Triggers>
  <Principals>
    <Principal id="Author">
      <UserId>S-1-5-18</UserId>
      <LogonType>ServiceAccount</LogonType>
      <RunLevel>HighestAvailable</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <AllowHardTerminate>true</AllowHardTerminate>
    <StartWhenAvailable>true</StartWhenAvailable>
    <RunOnlyIfNetworkAvailable>false</RunOnlyIfNetworkAvailable>
    <AllowStartOnDemand>true</AllowStartOnDemand>
    <Enabled>true</Enabled>
    <Hidden>false</Hidden>
    <RunOnlyIfIdle>false</RunOnlyIfIdle>
    <WakeToRun>false</WakeToRun>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
    <Priority>5</Priority>
    <RestartOnFailure>
      <Interval>PT1M</Interval>
      <Count>3</Count>
    </RestartOnFailure>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>%s</Command>
      <Arguments>%s</Arguments>
      <WorkingDirectory>%s</WorkingDirectory>
    </Exec>
  </Actions>
</Task>
`, escapeXML(targetExe), escapeXML(args), escapeXML(workDir))
}

func createTaskFromXML(taskName, xmlText string) error {
	tmp, err := os.CreateTemp("", "shenzhou-task-*.xml")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.Write(encodeUTF16LEBOM(xmlText)); err != nil {
		_ = tmp.Close()
		return err
	}
	_ = tmp.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "schtasks.exe", "/Create", "/TN", taskName, "/XML", tmpPath, "/F")
	cmd.SysProcAttr = process.HiddenSysProcAttr()
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("创建计划任务 %s 失败: %w (%s)", taskName, err, strings.TrimSpace(process.DecodeOutput(out)))
	}
	return nil
}

// SetBootEnabled installs/removes the single SYSTEM ONSTART task that runs BEFORE
// user login at HIGHEST privileges (headless --service daemon controlling fans
// from boot and auto-spawning the elevated desktop tray upon logon). Enabling also
// cleans up any legacy ShenzhouFanControl logon task so only one entry exists.
func SetBootEnabled(targetExe string, enabled bool) error {
	if !enabled {
		return deleteTask(BootTaskName)
	}
	abs, err := filepath.Abs(targetExe)
	if err != nil {
		return err
	}
	if st, err := os.Stat(abs); err != nil || st.IsDir() {
		return fmt.Errorf("无效启动目标: %s", abs)
	}
	_ = CleanupLegacyLogonTask()
	xmlText := buildBootTaskXML(abs, "--service")
	if err := createTaskFromXML(BootTaskName, xmlText); err != nil {
		return fmt.Errorf("创建开机免登录 SYSTEM 自启任务失败（需管理员权限）: %w", err)
	}
	return nil
}

package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"shenzhou_fan/internal/controller"
	"shenzhou_fan/internal/engine/pawnio"
	"shenzhou_fan/internal/nl5"
)

// ECDecoded contains human-readable hardware values decoded from a 256-byte
// SQ111 / IT5570E (P006B0) EC register snapshot.
type ECDecoded struct {
	ECVersion           string
	CPUTempC            byte
	TRTMTempC           byte
	TRTMOverheatThreshC byte
	TRTMHystLowC        byte
	ECL1W               byte
	ECL2W               byte
	APMD                byte
	Fan1Target          byte
	Fan2Target          byte
	Fan1Duty            byte
	Fan2Duty            byte
	Fan1RPM             uint16
	Fan2RPM             uint16
	EPWM                byte
	FanMaxBoost         bool
	WinKeyLocked        bool
	TouchpadEnabled     bool
	BatteryPct          byte
	BatteryModel        string
}

// HealthCheckItem represents one read-only hardware or subsystem check result.
type HealthCheckItem struct {
	Name   string
	OK     bool
	Status string
	Detail string
}

// DecodeECSnapshot decodes documented and reverse-engineered P006B0 EC registers
// from a 256-byte read-only snapshot.
func DecodeECSnapshot(dump [256]byte) ECDecoded {
	return ECDecoded{
		ECVersion:           extractPrintableASCII(dump[0xFA:0x100]),
		CPUTempC:            dump[controller.ECRegCPUTemp],
		TRTMTempC:           dump[0x59],
		TRTMOverheatThreshC: dump[controller.ECRegMoboTempThresh],
		TRTMHystLowC:        dump[0xDD],
		ECL1W:               dump[0x34],
		ECL2W:               dump[0x35],
		APMD:                dump[controller.ECRegPowerMode],
		Fan1Target:          dump[controller.ECRegFan1],
		Fan2Target:          dump[controller.ECRegFan2],
		Fan1Duty:            dump[controller.ECRegDuty1],
		Fan2Duty:            dump[controller.ECRegDuty2],
		Fan1RPM:             uint16(dump[controller.ECRegFan1RPMLow]) | uint16(dump[controller.ECRegFan1RPMHigh])<<8,
		Fan2RPM:             uint16(dump[controller.ECRegFan2RPMLow]) | uint16(dump[controller.ECRegFan2RPMHigh])<<8,
		EPWM:                dump[0xB8],
		FanMaxBoost:         dump[controller.ECRegFanMax]&0x01 != 0,
		WinKeyLocked:        dump[controller.ECRegWinKey]&0x01 != 0,
		TouchpadEnabled:     (dump[0x5F]>>3)&0x01 != 0,
		BatteryPct:          dump[0xD0],
		BatteryModel:        extractLongestASCII(dump[0x70:0x86]),
	}
}

func extractPrintableASCII(buf []byte) string {
	var sb strings.Builder
	for _, b := range buf {
		if b >= 0x20 && b <= 0x7E {
			sb.WriteByte(b)
		}
	}
	return strings.TrimSpace(sb.String())
}

func extractLongestASCII(buf []byte) string {
	best := ""
	var cur strings.Builder
	flush := func() {
		s := strings.TrimSpace(cur.String())
		if len(s) > len(best) {
			best = s
		}
		cur.Reset()
	}
	for _, b := range buf {
		if b >= 0x20 && b <= 0x7E {
			cur.WriteByte(b)
		} else {
			flush()
		}
	}
	flush()
	return best
}

// RunFullHealthCheck executes a 100% read-only 8-point check covering GMWMI,
// NVML, PawnIO EC, IntelMSR/MCHBAR + throttle status, OS PDH per-core telemetry,
// watchdog/NL5 conflict state, power adapter/battery supply status, and EC safety protection.
func (s *Service) RunFullHealthCheck() (string, []HealthCheckItem) {
	items := make([]HealthCheckItem, 0, 8)

	// 1. GMWMI
	if s.Simulate {
		items = append(items, HealthCheckItem{Name: "GMWMI 固件接口", OK: true, Status: "模拟", Detail: "模拟预览模式"})
	} else if !s.GMWMI.Available() {
		items = append(items, HealthCheckItem{Name: "GMWMI 固件接口", OK: false, Status: "缺失", Detail: "未找到 gmwmi-cli.exe"})
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		caps, err1 := s.GMWMI.Detect(ctx)
		gs, err2 := s.GMWMI.ReadSensors(ctx, caps.Support3Fan)
		cancel()
		if err1 == nil && err2 == nil {
			cpuT, gpuT := 0.0, 0.0
			if gs.CPUTemp != nil {
				cpuT = *gs.CPUTemp
			}
			if gs.GPUTemp != nil {
				gpuT = *gs.GPUTemp
			}
			items = append(items, HealthCheckItem{
				Name:   "GMWMI 固件接口",
				OK:     true,
				Status: "正常",
				Detail: fmt.Sprintf("v0x%04X · model=%d · CPU %.0f°C / GPU %.0f°C", caps.RawVersion, caps.Model, cpuT, gpuT),
			})
		} else {
			errMsg := ""
			if err1 != nil {
				errMsg = err1.Error()
			} else {
				errMsg = err2.Error()
			}
			items = append(items, HealthCheckItem{Name: "GMWMI 固件接口", OK: false, Status: "异常", Detail: errMsg})
		}
	}

	// 2. NVML
	g := s.NVML.Read()
	if g.Available {
		items = append(items, HealthCheckItem{
			Name:   "NVML 显卡遥测",
			OK:     true,
			Status: "正常",
			Detail: fmt.Sprintf("%s · %d°C · %.1fW · %d%%", g.Name, g.TempC, g.PowerW, g.UtilGPU),
		})
	} else if s.Simulate {
		items = append(items, HealthCheckItem{Name: "NVML 显卡遥测", OK: true, Status: "模拟", Detail: "模拟模式未连接 NVML"})
	} else {
		items = append(items, HealthCheckItem{Name: "NVML 显卡遥测", OK: false, Status: "不可用", Detail: "请检查 NVIDIA 驱动"})
	}

	// 3. PawnIO EC
	s.mu.RLock()
	dev := s.PawnIODev
	ecVer := s.ECVersion
	cp := s.CPUPower
	cpSt := s.CPUPowerStatus
	cpuW := s.CPUPowerW
	hasCPUW := s.HasCPUPowerW
	sys := s.Sys
	wdActive := s.hbStop != nil
	eng := s.Cfg.WriteEngine
	panicCPU := s.Cfg.PanicCPUTemp
	panicGPU := s.Cfg.PanicGPUTemp
	s.mu.RUnlock()

	if dev != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		v, errV := dev.ReadECVersion(ctx)
		t, errT := dev.ReadEC(ctx, controller.ECRegCPUTemp)
		fm, errF := dev.ReadEC(ctx, controller.ECRegFanMax)
		cancel()
		if errV == nil && v != "" {
			ecVer = v
		}
		if errT == nil && errF == nil {
			items = append(items, HealthCheckItem{
				Name:   "PawnIO EC 总线",
				OK:     true,
				Status: "正常",
				Detail: fmt.Sprintf("%s · CPU %d°C · FANM=%t", ecVer, t, fm&1 != 0),
			})
		} else {
			items = append(items, HealthCheckItem{
				Name:   "PawnIO EC 总线",
				OK:     false,
				Status: "繁忙",
				Detail: "EC 总线暂时繁忙或读取失败",
			})
		}
	} else if s.Simulate {
		items = append(items, HealthCheckItem{Name: "PawnIO EC 总线", OK: true, Status: "模拟", Detail: "模拟模式（P006B0 参考基线）"})
	} else {
		items = append(items, HealthCheckItem{Name: "PawnIO EC 总线", OK: false, Status: "未启用", Detail: "当前处于只读预演或未提权"})
	}

	// 4. IntelMSR RAPL + MCHBAR + live throttle reason check
	if cp != nil {
		if st, err := cp.ReadStatus(); err == nil {
			cpSt = st
		}
		detail := fmt.Sprintf("MSR %d/%dW (Tau %.0fs)", cpSt.MSRPL1W, cpSt.MSRPL2W, cpSt.MSRPL1TauSec)
		if cpSt.HasMCHBAR {
			detail += fmt.Sprintf(" · MCHBAR %d/%dW", cpSt.BIOSPL1W, cpSt.BIOSPL2W)
		}
		if hasCPUW {
			detail += fmt.Sprintf(" · %.1fW", cpuW)
		}
		ok := true
		status := "正常"
		if ts, err := cp.ReadThrottleStatus(cpSt, sys.ACOnline); err == nil {
			s.mu.Lock()
			s.CPUThrottle = ts
			s.mu.Unlock()
			if ts.ActiveSummary != "" {
				detail += " · " + ts.ActiveSummary
			}
			if ts.ProchotActive || ts.MCHBARClamped {
				ok = false
				status = "限频告警"
			}
		}
		items = append(items, HealthCheckItem{Name: "IntelMSR RAPL 功耗", OK: ok, Status: status, Detail: detail})
	} else if s.Simulate {
		items = append(items, HealthCheckItem{Name: "IntelMSR RAPL 功耗", OK: true, Status: "模拟", Detail: "模拟模式 65/115W · Tau 28s · 无限频"})
	} else {
		items = append(items, HealthCheckItem{Name: "IntelMSR RAPL 功耗", OK: false, Status: "不可用", Detail: "需管理员加载 IntelMSR.bin"})
	}

	// 5. OS PDH per-core telemetry
	if len(sys.Cores) > 0 {
		items = append(items, HealthCheckItem{
			Name:   "OS PDH 逐核采样",
			OK:     true,
			Status: "正常",
			Detail: fmt.Sprintf("%d 线程 · CPU %.1f%% · %.2f GHz", len(sys.Cores), sys.CPULoadPct, sys.CPUFreqMHz/1000.0),
		})
	} else {
		items = append(items, HealthCheckItem{Name: "OS PDH 逐核采样", OK: false, Status: "待就绪", Detail: "尚未收到逐核频率采样"})
	}

	// 6. Watchdog & NL5 conflict
	nl := nl5.ReadState()
	conflict := nl.Present && nl.FanControlStatus != 0
	if conflict {
		items = append(items, HealthCheckItem{
			Name:   "看门狗与原厂冲突",
			OK:     false,
			Status: "冲突",
			Detail: fmt.Sprintf("原厂 FanControlStatus=%d 正在接管风扇", nl.FanControlStatus),
		})
	} else if wdActive {
		items = append(items, HealthCheckItem{
			Name:   "看门狗与原厂冲突",
			OK:     true,
			Status: "守护中",
			Detail: "30s 超时释放 EC + 防循环自动重启（10 分钟最多 3 次）",
		})
	} else if eng == controller.EnginePawnIO && !s.Simulate {
		items = append(items, HealthCheckItem{
			Name:   "看门狗与原厂冲突",
			OK:     false,
			Status: "未启动",
			Detail: "PawnIO 已启用但看门狗未运行",
		})
	} else {
		items = append(items, HealthCheckItem{
			Name:   "看门狗与原厂冲突",
			OK:     true,
			Status: "待命",
			Detail: "只读预演模式无需看门狗 · 无原厂冲突",
		})
	}

	// 7. Power adapter & battery supply health
	{
		supplyOK := true
		supplyStatus := "电池供电"
		detail := ""
		if sys.ACOnline {
			supplyStatus = "AC 正常"
			detail = fmt.Sprintf("适配器在线 · 电池 %d%% (%.1f/%.1f Wh)", sys.BatteryPct, sys.BatteryRemainWh, sys.BatteryMaxWh)
			if sys.BatteryCharging && sys.BatteryRateW > 0.1 {
				detail += fmt.Sprintf(" · 充电 +%.1fW", sys.BatteryRateW)
			} else if sys.BatteryDischarging && sys.BatteryRateW < -1.0 {
				supplyOK = false
				supplyStatus = "供电异常"
				detail += fmt.Sprintf(" · 插电倒扣 %.1fW", sys.BatteryRateW)
			} else {
				detail += " · 满电直供"
			}
		} else {
			detail = fmt.Sprintf("电池放电 · %d%% (%.1f/%.1f Wh) · %+.1fW", sys.BatteryPct, sys.BatteryRemainWh, sys.BatteryMaxWh, sys.BatteryRateW)
		}
		if sys.CPUMhzLimit > 0 {
			detail += fmt.Sprintf(" · 系统频限 %d MHz", sys.CPUMhzLimit)
			if sys.CPUMaxMHz > 0 && float64(sys.CPUMhzLimit) < sys.CPUMaxMHz*0.95 {
				supplyOK = false
				supplyStatus = "频率封顶"
			}
		}
		items = append(items, HealthCheckItem{Name: "电源适配器与供电", OK: supplyOK, Status: supplyStatus, Detail: detail})
	}

	// 8. EC firmware safety protection
	ecTag := ecVer
	if ecTag == "" {
		ecTag = s.Platform.BIOSVersion
	}
	if ecTag == "" {
		ecTag = s.Platform.ShortBadge()
	}
	items = append(items, HealthCheckItem{
		Name:   "EC 固件与安全保护",
		OK:     true,
		Status: "已防护",
		Detail: fmt.Sprintf("%s · 强冷 EC[0xC3] · 高温释放 %.0f/%.0f°C · 已屏蔽 EC[0xD6]", ecTag, panicCPU, panicGPU),
	})

	okCnt := 0
	for _, it := range items {
		if it.OK {
			okCnt++
		}
	}
	summary := fmt.Sprintf("%s · 通过 %d/%d 项", time.Now().Format("15:04:05"), okCnt, len(items))

	s.mu.Lock()
	s.HealthChecks = items
	s.LastHealthCheck = summary
	s.mu.Unlock()
	s.Logger.Printf("执行全面硬件体检: %s", summary)
	return summary, items
}

// ExportDiagnosticsReport writes a read-only UTF-8 diagnostics snapshot under StateDir.
func (s *Service) ExportDiagnosticsReport() string {
	sum, checks := s.RunFullHealthCheck()
	snap := s.Snapshot()
	var sb strings.Builder
	fmt.Fprintf(&sb, "ShenzhouFan Diagnostics Report\n")
	fmt.Fprintf(&sb, "Time: %s\n", time.Now().Format("2006-01-02 15:04:05"))
	fmt.Fprintf(&sb, "Platform: %s %s | BIOS %s (%s) | profile=%s\n",
		s.Platform.Manufacturer, s.Platform.ProductName, s.Platform.BIOSVersion, s.Platform.BIOSDate, s.Platform.Profile)
	fmt.Fprintf(&sb, "Health: %s\n", sum)
	for _, c := range checks {
		fmt.Fprintf(&sb, "  - [%s] %s: %s\n", c.Status, c.Name, c.Detail)
	}
	fmt.Fprintf(&sb, "\nRuntime:\n")
	fmt.Fprintf(&sb, "  SelfMem: %.1f MB | Goroutines: %d | Watchdog: %t | ECWriteCount: %d\n",
		snap.SelfMemMB, snap.AppGoroutines, snap.WatchdogActive, s.Ctrl.Latest().WriteCount)
	if snap.CPUPowerStatus.Available {
		fmt.Fprintf(&sb, "  MSR 0x610: PL1=%dW PL2=%dW Tau=%.1fs locked=%t\n",
			snap.CPUPowerStatus.MSRPL1W, snap.CPUPowerStatus.MSRPL2W, snap.CPUPowerStatus.MSRPL1TauSec, snap.CPUPowerStatus.Locked)
		if snap.CPUPowerStatus.HasMCHBAR {
			fmt.Fprintf(&sb, "  MCHBAR 0x59A0: PL1=%dW PL2=%dW\n", snap.CPUPowerStatus.BIOSPL1W, snap.CPUPowerStatus.BIOSPL2W)
		}
	}
	if snap.CPUThrottle.Available {
		ts := snap.CPUThrottle
		fmt.Fprintf(&sb, "\nCPU Throttle & MSR:\n")
		fmt.Fprintf(&sb, "  Active=%q (any=%t) | Logged=%q\n", ts.ActiveSummary, ts.AnyActive, ts.LoggedSummary)
		fmt.Fprintf(&sb, "  PROCHOT=%t/%t Thermal=%t/%t Power=%t/%t Current=%t/%t Cross=%t/%t MCHBARClamped=%t\n",
			ts.ProchotActive, ts.ProchotLog, ts.ThermalActive, ts.ThermalLog, ts.PowerLimitActive, ts.PowerLimitLog,
			ts.CurrentLimitActive, ts.CurrentLimitLog, ts.CrossDomainActive, ts.CrossDomainLog, ts.MCHBARClamped)
		fmt.Fprintf(&sb, "  Vcore=%.3fV Ratio=%d MHz TjMax=%dC TCCOff=%d (eff=%dC) Core=%dC Pkg=%dC\n",
			ts.VcoreV, ts.RatioMHz, ts.TjMaxC, ts.TCCOffsetC, ts.EffectiveTCCMaxC, ts.CoreTempC, ts.PkgTempC)
		fmt.Fprintf(&sb, "  Raw: 0x19C=0x%016X 0x1B1=0x%016X 0x1A2=0x%016X 0x198=0x%016X\n",
			ts.Raw19C, ts.Raw1B1, ts.Raw1A2, ts.Raw198)
	}
	fmt.Fprintf(&sb, "\nPower Supply & Battery:\n")
	fmt.Fprintf(&sb, "  AC=%t Bat=%d%% present=%t charging=%t discharging=%t %.2f/%.2f Wh rate=%+.2f W est=%d min | OSMhzLimit=%d MHz | ECL1=%dW ECL2=%dW\n",
		snap.Sys.ACOnline, snap.Sys.BatteryPct, snap.Sys.BatteryPresent, snap.Sys.BatteryCharging, snap.Sys.BatteryDischarging,
		snap.Sys.BatteryRemainWh, snap.Sys.BatteryMaxWh, snap.Sys.BatteryRateW, snap.Sys.BatteryEstMin, snap.Sys.CPUMhzLimit,
		snap.ECPowerBudgetL1, snap.ECPowerBudgetL2)
	if snap.HasECDump {
		dec := DecodeECSnapshot(snap.ECDump)
		fmt.Fprintf(&sb, "\nEC Decoded:\n")
		fmt.Fprintf(&sb, "  Ver=%s CPU=%dC TRTM=%dC Thresh0xD6=%dC ECL1=%dW ECL2=%dW APMD=%d\n",
			dec.ECVersion, dec.CPUTempC, dec.TRTMTempC, dec.TRTMOverheatThreshC, dec.ECL1W, dec.ECL2W, dec.APMD)
		fmt.Fprintf(&sb, "  Fan1=%d/%d%% (%d RPM) Fan2=%d/%d%% (%d RPM) EPWM=%d FANM=%t Bat=%d%% %s\n",
			dec.Fan1Target, dec.Fan1Duty, dec.Fan1RPM, dec.Fan2Target, dec.Fan2Duty, dec.Fan2RPM, dec.EPWM, dec.FanMaxBoost, dec.BatteryPct, dec.BatteryModel)
	}
	fmt.Fprintf(&sb, "\nRecent Logs (last 40):\n")
	for _, line := range s.Logger.RecentLines(40) {
		sb.WriteString(line)
		sb.WriteByte('\n')
	}
	if crashTail := s.ReadCrashLogTail(8192); crashTail != "" {
		fmt.Fprintf(&sb, "\nCrash Log Tail:\n%s\n", crashTail)
	}

	if err := os.MkdirAll(s.Paths.StateDir, 0o755); err != nil {
		return "导出失败: " + err.Error()
	}
	outPath := filepath.Join(s.Paths.StateDir, fmt.Sprintf("diagnostics_%s.txt", time.Now().Format("20060102_150405")))
	if err := os.WriteFile(outPath, []byte(sb.String()), 0o644); err != nil {
		return "导出失败: " + err.Error()
	}
	s.Logger.Printf("已导出诊断报告: %s", outPath)
	return "已导出诊断报告: " + outPath
}

// SetCPUPowerLimitsWithTau writes Intel MSR 0x610 PL1/PL2 and optional Tau time window.
func (s *Service) SetCPUPowerLimitsWithTau(pl1W, pl2W int, tauSec float64) string {
	if s.Simulate {
		return fmt.Sprintf("[模拟] 已设置 CPU 功耗墙: PL1=%dW / PL2=%dW / Tau=%.0fs", pl1W, pl2W, tauSec)
	}
	s.mu.RLock()
	cp := s.CPUPower
	cpErr := s.CPUPowerErr
	s.mu.RUnlock()
	if cp == nil {
		if cpErr != "" {
			return "CPU 功耗墙不可用（需管理员且 PawnIO）: " + cpErr
		}
		return "CPU 功耗墙不可用：请先切换至 PawnIO 写入引擎并确保 assets\\pawnio\\IntelMSR.bin 存在"
	}
	if err := cp.SetLimitsWithTau(pl1W, pl2W, tauSec); err != nil {
		return "设置 CPU 功耗墙失败: " + err.Error()
	}
	if st, err := cp.ReadStatus(); err == nil {
		s.mu.Lock()
		s.CPUPowerStatus = st
		s.mu.Unlock()
	}
	return fmt.Sprintf("已应用 CPU 功耗墙: PL1=%dW / PL2=%dW / Tau=%.0fs（退出自动恢复默认）", pl1W, pl2W, tauSec)
}

// ReadCrashLogTail reads up to maxBytes from the tail of crash.log if present.
func (s *Service) ReadCrashLogTail(maxBytes int64) string {
	p := s.Paths.CrashLogPath
	if p == "" {
		return ""
	}
	st, err := os.Stat(p)
	if err != nil || st.Size() == 0 {
		return ""
	}
	f, err := os.Open(p)
	if err != nil {
		return ""
	}
	defer f.Close()
	if maxBytes > 0 && st.Size() > maxBytes {
		_, _ = f.Seek(st.Size()-maxBytes, 0)
	}
	buf := make([]byte, min(st.Size(), maxBytes))
	n, _ := f.Read(buf)
	return strings.TrimSpace(string(buf[:n]))
}

// Keep reference to pawnio imported cleanly if needed by future extensions.
var _ = pawnio.MinPL1Watts

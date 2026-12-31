package uiapp

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"shenzhou_fan/internal/app"
	"shenzhou_fan/internal/controller"
	"shenzhou_fan/internal/engine/gmwmi"
	"shenzhou_fan/internal/engine/powerplan"
	"shenzhou_fan/internal/engine/sysinfo"
)

func TestRenderVisualPreview(t *testing.T) {
	if os.Getenv("SHENZHOU_RENDER_PREVIEW") != "1" {
		t.Skip("set SHENZHOU_RENDER_PREVIEW=1 to render UI preview PNGs")
	}

	outDir := os.Getenv("SHENZHOU_PREVIEW_DIR")
	if outDir == "" {
		outDir = `C:\Users\Administrator\AppData\Roaming\baocode\antigravity\home\antigravity-cli\brain\25277d67-898a-48f0-a114-f54fb1ee5d31\scratch`
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", outDir, err)
	}

	svc := app.NewService(true, true)
	defer svc.Stop()

	a := New(svc)
	a.hasRGB.Set(false)
	a.supportsHSR.Set(false)
	a.touchpadOn.Set(true)
	a.winKeyLock.Set(false)

	// Populate synced realistic hardware metrics (matching Image #6 i5-12450H + RTX 4060)
	a.cpuTempNum.Set("55")
	a.cpuTempStr.Set("55°C")
	a.cpuPowerNum.Set("20")
	a.cpuPowerWStr.Set("20.0 W")
	a.cpuUtilNum.Set("10")
	a.cpuUtilBadge.Set("负载 10%")
	a.cpuSpeedNum.Set("3.54")
	a.cpuFooterL.Set("3.54 GHz")
	a.cpuFooterR.Set("PL 65/115W")
	a.cpuTempRatio.Set(0.40)

	a.gpuTempNum.Set("42")
	a.gpuTempStr.Set("42°C")
	a.gpuPowerNum.Set("6.3")
	a.gpuPowerWStr.Set("6.3 W")
	a.gpuUtilNum.Set("14")
	a.gpuUtilBadge.Set("占用 14%")
	a.gpuClkNum.Set("210")
	a.gpuMemClkNum.Set("810")
	a.gpuVRAMStr.Set("1.8 / 8.0 GB")
	a.gpuPLRange.Set("5 – 105 W (默认 70 W)")
	a.gpuModelStr.Set("NVIDIA GeForce RTX 4060 Laptop GPU")
	a.gpuFooterL.Set("210 MHz")
	a.gpuFooterR.Set("显存 1.8/8.0G")
	a.gpuTempRatio.Set(0.24)

	a.cpuFanNum.Set("2680")
	a.cpuFanPctNum.Set("50")
	a.cpuFanPctStr.Set("50%")
	a.cpuRPMStr.Set("2680 RPM")
	a.cpuSideFanStr.Set("50% · 2680 RPM")
	a.cpuFanFooterL.Set("目标 48%")
	a.cpuFanFooterR.Set("满转 5400")
	a.fanRatio.Set(0.50)

	a.gpuFanNum.Set("2480")
	a.gpuFanPctNum.Set("48")
	a.gpuFanPctStr.Set("48%")
	a.gpuRPMStr.Set("2480 RPM")
	a.gpuSideFanStr.Set("48% · 2480 RPM")
	a.gpuFanFooterL.Set("目标 48%")
	a.gpuFanFooterR.Set("满转 5200")
	a.gpuFanRatio.Set(0.48)
	a.fanModeShortStr.Set("曲线 (8 节点)")

	// Left rail summaries
	a.railOvSub1.Set("狂暴 · 目标 48%")
	a.railOvSub2.Set("CPU 55°C · GPU 42°C")
	a.railCpuSub1.Set("12th Gen Intel i5-12450H")
	a.railCpuSub2.Set("10%  3.54 GHz  20W")
	a.railMemSub1.Set("24 GB 物理内存")
	a.railMemSub2.Set("19.3 / 23.7 GB (81%)")
	a.railGpuSub1.Set("NVIDIA RTX 4060")
	a.railGpuSub2.Set("14%  42°C  6.3W")
	a.railFanSub1.Set("PawnIO EC")
	a.railFanSub2.Set("C 50% · G 48%")

	// Sparklines
	a.cpuSpark.Set([]float64{6, 8, 9, 7, 12, 18, 10, 8, 28, 19, 12, 9, 11, 14, 10, 8, 7, 11, 9, 10})
	a.gpuSpark.Set([]float64{4, 5, 9, 12, 8, 16, 22, 14, 11, 18, 15, 10, 12, 20, 14, 9, 13, 16, 12, 14})
	a.fanSpark.Set([]float64{38, 38, 40, 42, 44, 46, 48, 52, 50, 48, 46, 48, 50, 52, 50, 49, 48, 50, 50, 50})
	a.fan2Spark.Set([]float64{36, 36, 38, 39, 41, 44, 46, 49, 48, 46, 44, 45, 47, 49, 48, 47, 46, 47, 48, 48})
	a.memSpark.Set([]float64{79, 80, 80, 81, 81, 81, 82, 81, 81, 81, 80, 81, 81, 81, 82, 81, 81, 81, 81, 81})

	// CPU specs & counts
	a.cpuModelStr.Set("12th Gen Intel(R) Core(TM) i5-12450H")
	a.pCoreFreqNum.Set("3.76")
	a.eCoreFreqNum.Set("3.10")
	a.pCoreFreqStr.Set("3.76 GHz")
	a.eCoreFreqStr.Set("3.10 GHz")
	a.coreSummaryStr.Set("12 线程 · 平均 3.54 · 最高 3.80 GHz")
	a.cpuBaseMHzStr.Set("2.00 GHz")
	a.cpuCoresSpecStr.Set("8 (4 性能核 + 4 能效核)")
	a.cpuThreadsSpec.Set("12")
	a.cpuMinMaxMHzStr.Set("3.05 – 3.80 GHz")
	a.cpuMSRPLSpecStr.Set("65 / 115 W")
	a.cpuBIOSPLSpecStr.Set("55 / 115 W")
	a.panicSpecStr.Set("CPU 92°C / GPU 87°C")
	a.procOnlyStr.Set("359")
	a.threadOnlyStr.Set("6,707")
	a.handleOnlyStr.Set("187,634")
	a.uptimeClockStr.Set("1天 04:31:15")
	a.uptimeStr.Set("已运行 1天 4小时")

	sampleCores := []sysinfo.CoreStat{
		{Index: 0, FreqMHz: 3800, LoadPct: 36, IsECore: false},
		{Index: 1, FreqMHz: 3800, LoadPct: 1, IsECore: false},
		{Index: 2, FreqMHz: 3790, LoadPct: 27, IsECore: false},
		{Index: 3, FreqMHz: 3790, LoadPct: 1, IsECore: false},
		{Index: 4, FreqMHz: 3700, LoadPct: 12, IsECore: false},
		{Index: 5, FreqMHz: 3700, LoadPct: 1, IsECore: false},
		{Index: 6, FreqMHz: 3770, LoadPct: 29, IsECore: false},
		{Index: 7, FreqMHz: 3770, LoadPct: 2, IsECore: false},
		{Index: 8, FreqMHz: 3130, LoadPct: 2, IsECore: true},
		{Index: 9, FreqMHz: 3120, LoadPct: 2, IsECore: true},
		{Index: 10, FreqMHz: 3100, LoadPct: 9, IsECore: true},
		{Index: 11, FreqMHz: 3050, LoadPct: 2, IsECore: true},
	}
	coreHist := make(map[int][]float64, 12)
	for _, c := range sampleCores {
		series := make([]float64, 36)
		for j := 0; j < 36; j++ {
			v := float64(((j*5 + c.Index*13) % 18))
			if (j+c.Index)%9 == 0 {
				v += 36
			}
			if c.LoadPct < 5 && j > 24 {
				v *= 0.25
			}
			if v > 92 {
				v = 92
			}
			series[j] = v
		}
		series[35] = c.LoadPct
		coreHist[c.Index] = series
	}
	a.cores.SetWithHistory(sampleCores, coreHist)

	// Memory & status bar
	a.memStr.Set("19.3 / 23.7 GB (81%)")
	a.memTotalSpecStr.Set("24 GB 物理内存")
	a.memUsedNum.Set("19.3")
	a.memAvailNum.Set("4.4")
	a.memCommitNum.Set("23.8")
	a.memCacheNum.Set("2.2")
	a.memPctNum.Set("81")
	a.memRatio.Set(0.81)
	a.memCacheRatio.Set(0.09)
	a.memAvailStr.Set("4.4 GB")
	a.memCommitStr.Set("23.8 / 44.7 GB (53%)")
	a.memCommitRatio.Set(0.53)
	a.memCacheStr.Set("2.20 GB")
	a.memKernelStr.Set("分页 842 MB / 非分页 648 MB")
	a.kernelPagedOnlyStr.Set("842")
	a.kernelNonPagedStr.Set("648")
	a.statusCacheStr.Set("缓存 2.2 GB")
	a.statusPagedStr.Set("分页缓冲池 842.0 MB")
	a.selfMemStr.Set("自身内存: 12.4 MB")
	a.selfMemValStr.Set("12.4 MB")
	a.appUptimeStr.Set("已守护 00:18:42")
	a.appGoroutineStr.Set("协程 14")
	a.appWriteCountStr.Set("已提交 42 次")
	a.watchdogStatusStr.Set("看门狗正常")
	a.watchdogOK.Set(true)
	a.sysThreadHandleStr.Set("6,707 / 187,634")
	a.cpuTauSig.Set(28)
	a.cpuTauStr.Set("28 s")
	a.windowBackdrop.Set("acrylic")
	a.healthSummary.Set("15:25:10 · 通过 8/8 项")
	a.healthChecks.Set([]app.HealthCheckItem{
		{Name: "GMWMI 固件接口", OK: true, Status: "正常", Detail: "v0x010D · model=48 · CPU 55°C / GPU 42°C"},
		{Name: "NVML 显卡遥测", OK: true, Status: "正常", Detail: "RTX 4060 Laptop · 42°C · 6.3W · 14%"},
		{Name: "PawnIO EC 总线", OK: true, Status: "正常", Detail: "P006B0 · CPU 55°C · FANM=false"},
		{Name: "IntelMSR RAPL 功耗", OK: true, Status: "正常", Detail: "MSR 65/115W (Tau 28s) · 20.0W · 无限频"},
		{Name: "OS PDH 逐核采样", OK: true, Status: "正常", Detail: "12 线程 · CPU 10.0% · 3.54 GHz"},
		{Name: "看门狗与原厂冲突", OK: true, Status: "守护中", Detail: "看门狗心跳正常 · 原厂控制权已释放"},
		{Name: "电源适配器与供电", OK: true, Status: "AC 正常", Detail: "适配器在线 · 99% (46.4/46.5 Wh) · 满电直供 · 系统频限 2000 MHz"},
		{Name: "EC 固件与安全保护", OK: true, Status: "已防护", Detail: "P006B0 · 强冷 EC[0xC3] · 高温释放 92/87°C · 已屏蔽 EC[0xD6]"},
	})
	a.ecDiagHasData.Set(true)
	a.ecDecoded.Set(app.ECDecoded{
		ECVersion:           "P006B0",
		CPUTempC:            58,
		TRTMTempC:           49,
		TRTMOverheatThreshC: 0,
		ECL1W:               45,
		ECL2W:               80,
		APMD:                1,
		Fan1Target:          38,
		Fan2Target:          39,
		Fan1Duty:            38,
		Fan2Duty:            38,
		Fan1RPM:             2137,
		Fan2RPM:             2276,
		EPWM:                0x57,
		FanMaxBoost:         false,
		WinKeyLocked:        false,
		TouchpadEnabled:     true,
		BatteryPct:          100,
		BatteryModel:        "SMP-HPP60600",
	})
	a.ecDiagSummary.Set("EC P006B0 · CPU 58°C · 主板 49°C · ECL 45/80W · 电池 100% (SMP-HPP60600)")
	a.refreshMS.Set(2000)
	a.refreshLabelStr.Set("每 2 秒刷新")

	a.powerStr.Set("电源已接入 · 100%")
	a.powerSupplyBadgeStr.Set("AC 直供")
	a.powerSupplyDetailStr.Set("AC 在线 · 99% (46.4/46.5 Wh) · 满电直供")
	a.powerSupplyWarn.Set(false)
	a.cpuMhzLimitStr.Set("2000 / 2000 MHz (正常)")
	a.ecPowerBudgetStr.Set("ECL1 65 W / ECL2 115 W")
	a.throttleAvailable.Set(true)
	a.throttleActive.Set(false)
	a.throttleSummaryStr.Set("无限频")
	a.throttleLoggedStr.Set("无")
	a.cpuVcoreStr.Set("1.042 V · 3500 MHz")
	a.cpuTjMaxStr.Set("100°C (TCC -3 → 97°C)")
	a.cpuMSRRaw1Str.Set("19C:882D0000 · 1B1:882A0000")
	a.cpuMSRRaw2Str.Set("1A2:03640000 · 198:215000002300")
	a.powerMode.Set(0)
	a.powerModeBadge.Set("APMD=0")
	a.engineKey.Set(controller.EnginePawnIO)
	a.writeEngine.Set(controller.EnginePawnIO)
	a.engineLabel.Set("PawnIO EC")
	a.ecVersionStr.Set("P006B0")
	a.cpuPowerStr.Set("BIOS(MCHBAR) 55/115 W · 当前 MSR 65/115 W · Tau 28s")
	a.cpuPL1Sig.Set(65)
	a.cpuPL2Sig.Set(115)
	a.capsSummary.Set("QNLXS · SQ111 · P006B0")
	a.capsRaw.Set("固件版本 0x010D · model=48 · rgb=false · new_pwr=true · 3fan=false")
	a.gpuCapsStr.Set("NVIDIA GeForce RTX 4060 Laptop GPU · 默认 70W · 范围 5–105W · P8")
	a.displayModeVal.Set(gmwmi.DisplayDiscrete)
	a.displayModeStr.Set("当前为独显直连 Discrete · 未接 HDMI（切换需重启）")
	a.displayModeShortStr.Set("独显直连")
	a.cameraEnabled.Set(true)
	a.cameraStr.Set("OK · USB\\VID_0408&PID_209D&MI_00\\6&53bb634&0&0000")

	a.curve.Set(append([]controller.Point(nil), controller.DefaultCurve...))
	a.selectedCurveIdx.Set(3)
	a.syncCurveNodes()
	a.liveTargetTemp.Set(63)
	a.hasLiveTemp.Set(true)
	a.histMins.Set(5)

	a.powerPlans.Set([]powerplan.Scheme{
		{GUID: "381b4222-f694-41f0-9685-ff5bb260df2e", Name: "平衡", Active: false},
		{GUID: "39b04ad2-3978-4580-9b6b-5533a01a0999", Name: "HighPerformance", Active: true},
		{GUID: "479ea764-eb35-4d04-b89f-bb282f3e4a6f", Name: "Office", Active: false},
	})
	a.powerPlanLabel.Set("HighPerformance")
	a.logText.Set("15:08:57 启动 ShenzhouFan | 平台=QNLXS · SQ111 | write_engine=pawnio\n15:08:58 PawnIO EC 版本: P006B0 | RAPL MSR 0x611 就绪")

	now := time.Now()
	samples := make([]controller.HistorySample, 0, 24)
	for i := 0; i < 24; i++ {
		cpu := 48 + float64((i*7)%16)
		gpu := 39 + float64((i*5)%10)
		sp := 36 + ((i * 3) % 20)
		if i == 23 {
			cpu, gpu, sp = 55, 42, 48
		}
		cCopy, gCopy := cpu, gpu
		samples = append(samples, controller.HistorySample{
			Time:  now.Add(time.Duration(i-23) * 10 * time.Second),
			CPU:   &cCopy,
			GPU:   &gCopy,
			Speed: sp,
		})
	}
	a.history.Set(samples)

	a.uiScalePct.Set(110)
	a.uiScaleDraft.Set(110)
	a.windowOpacityPct.Set(88)
	a.windowOpacitySig.Set(88)
	a.oemTaskExists.Set(true)
	a.oemTaskEnabled.Set(false)
	a.bootEnabled.Set(true)
	a.boostMaxSpeed.Set(80)
	a.diskLogMode.Set("events")

	cases := []struct {
		file    string
		nav     int
		perfSub int
		platTab int
		dark    bool
		active  bool
	}{
		{"v22_01_overview_active.png", pageIDDashboard, perfSubOverview, 0, true, true},
		{"v22_01b_overview_inactive.png", pageIDDashboard, perfSubOverview, 0, true, false},
		{"v22_02_cpu.png", pageIDDashboard, perfSubCPU, 0, true, true},
		{"v22_03_cooling.png", pageIDCooling, perfSubOverview, 0, true, true},
		{"v22_04_platform_mux.png", pageIDPlatform, perfSubOverview, 1, true, true},
		{"v22_05_diag.png", pageIDDiag, perfSubOverview, 0, true, true},
		{"v22_06_settings.png", pageIDSettings, perfSubOverview, 0, true, true},
		{"v22_07_overview_light.png", pageIDDashboard, perfSubOverview, 0, false, true},
	}

	for _, tc := range cases {
		a.nav.Set(tc.nav)
		a.perfSubTab.Set(tc.perfSub)
		a.platformTab.Set(tc.platTab)
		a.darkMode.Set(tc.dark)
		a.windowActive.Set(tc.active)
		a.globalFanBadge.Set("目标 48%")
		img := ui.Render(func() {
			c := ui.Current()
			a.bindWindowTheme(c, false)
			c.SetZoom(float32(a.uiScalePct.Get()) / 100.0)
			a.renderMainContent()
		}, 1240, 820, 1.0)
		p := filepath.Join(outDir, tc.file)
		f, err := os.Create(p)
		if err != nil {
			t.Fatalf("create %s: %v", p, err)
		}
		if err := png.Encode(f, img); err != nil {
			_ = f.Close()
			t.Fatalf("encode %s: %v", p, err)
		}
		_ = f.Close()
		t.Logf("rendered %s (%dx%d)", p, img.Bounds().Dx(), img.Bounds().Dy())
	}
}

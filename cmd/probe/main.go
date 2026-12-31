package main

import (
	"context"
	"encoding/hex"
	"fmt"
	"os"
	"time"

	"shenzhou_fan/internal/controller"
	"shenzhou_fan/internal/engine/gmwmi"
	"shenzhou_fan/internal/engine/nvml"
	"shenzhou_fan/internal/engine/pawnio"
	"shenzhou_fan/internal/engine/sysinfo"
	"shenzhou_fan/internal/nl5"
	"shenzhou_fan/internal/paths"
	"shenzhou_fan/internal/platform"
)

// Pure read-only SQ111 diagnostic probe. Never writes to fan/EC/MSR/CMOS registers.
func main() {
	p := paths.Discover(controller.AppName)
	info := platform.Detect()
	fmt.Printf("=== Platform ===\n%s | %s | BIOS %s (%s) | profile=%s\n%s\n\n",
		info.Manufacturer, info.ProductName, info.BIOSVersion, info.BIOSDate, info.Profile, info.ProfileNote)

	si := sysinfo.New()
	_ = si.Read()
	time.Sleep(300 * time.Millisecond)
	sys := si.Read()
	fmt.Printf("=== OS Telemetry (no kernel driver) ===\nCPU %.1f%% | %.0f/%.0f MHz (OS MhzLimit=%d MHz) | RAM %.1f/%.1f GB (%d%%) | AC=%t Bat=%d%%\n",
		sys.CPULoadPct, sys.CPUFreqMHz, sys.CPUMaxMHz, sys.CPUMhzLimit, sys.MemUsedGB, sys.MemTotalGB, sys.MemLoadPct, sys.ACOnline, sys.BatteryPct)
	fmt.Printf("Power Supply: present=%t charging=%t discharging=%t | %.2f/%.2f Wh | rate=%+.2f W | est=%d min\n\n",
		sys.BatteryPresent, sys.BatteryCharging, sys.BatteryDischarging, sys.BatteryRemainWh, sys.BatteryMaxWh, sys.BatteryRateW, sys.BatteryEstMin)

	nv := nvml.New()
	if nv != nil {
		gs := nv.Read()
		fmt.Printf("=== NVML ===\n%s | %d°C | GPU %d%% | %d/%d MHz | %.1fW | VRAM %d/%d MB\n\n",
			gs.Name, gs.TempC, gs.UtilGPU, gs.ClockCore, gs.ClockMem, gs.PowerW, gs.MemUsedMB, gs.MemTotalMB)
		nv.Close()
	}

	st := nl5.ReadState()
	fmt.Printf("=== NL5 Registry ===\npresent=%t FanControlStatus=%d FanControlSelect=%d ModeBeforeDC=%d WinKey=%d LEDModule=%d\n\n",
		st.Present, st.FanControlStatus, st.FanControlSelect, st.ModeBeforeDC, st.WinKey, st.LEDModule)

	gc := gmwmi.NewClient(p.GMWMICli, false, nil)
	if gc.Available() {
		fmt.Println("=== RW_GMWMI (read-only presets; GET 0x0202 skipped — writes CMOS 0xB0) ===")
		for _, pr := range gmwmi.ReadOnlyPresets {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			buf, err := gc.Transfer(ctx, gmwmi.NewRequest(pr.A0, pr.A1, 0, 0, 0))
			cancel()
			if err != nil {
				fmt.Printf("  %-12s (0x%04X/0x%04X): ERR %v\n", pr.Label, pr.A0, pr.A1, err)
				continue
			}
			fmt.Printf("  %-12s (0x%04X/0x%04X): a0=0x%04X a1=0x%04X a2=%d(0x%X) a3=%d a4=%d a5=%d | %s\n",
				pr.Label, pr.A0, pr.A1, buf.A0(), buf.A1(), buf.A2(), buf.A2(), buf.A3(), buf.A4(), buf.A5(), hex.EncodeToString(buf[:16]))
			if pr.A1 == gmwmi.SubCapabilities {
				caps := gmwmi.ParseCapabilities(buf)
				fmt.Printf("     -> caps: valid=%t model=%d new_pwr=%t 3fan=%t has_rgb=%t\n", caps.Valid, caps.Model, caps.IsNewPowerMode, caps.Support3Fan, caps.HasRGBKeyboard)
			}
			if pr.A1 == gmwmi.SubDisplayMode {
				ds := gmwmi.ParseDisplayStatus(buf)
				fmt.Printf("     -> mux: mode=%d (1=Hybrid 2=Discrete 3=UMA) hdmi=%t boot=%d\n", ds.Mode, ds.HDMIPlugged, ds.BootMode)
			}
		}
		fmt.Println()
	} else {
		fmt.Printf("=== RW_GMWMI ===\nGmwmiCli.exe not found at %s\n\n", p.GMWMICli)
	}

	fmt.Println("=== PawnIO EC (read-only, bus-arbitrated) ===")
	dev, err := pawnio.Open(p.PawnIOModule, nil)
	if err != nil {
		fmt.Printf("  PawnIO open skipped/failed: %v\n", err)
		fmt.Println("  (Tip: run this probe in an Administrator terminal to inspect EC 0x2C..0xFF)")
	} else {
		ctxVer, cancelVer := context.WithTimeout(context.Background(), 3*time.Second)
		if ecVer, verr := dev.ReadECVersion(ctxVer); verr == nil {
			fmt.Printf("  EC Version (0xFA..0xFF) = %q\n", ecVer)
		} else {
			fmt.Printf("  EC Version read failed: %v\n", verr)
		}
		cancelVer()

		regs := []byte{0x2C, 0x2D, 0x2E, 0x2F, 0x34, 0x35, 0x50, 0x58, 0x59, 0x5F, 0x95, 0xB0, 0xB1, 0xB2, 0xB3, 0xB8, 0xC3, 0xD6}
		for _, r := range regs {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			v, rerr := dev.ReadECStable(ctx, r)
			cancel()
			note := ""
			switch r {
			case 0x34, 0x35:
				note = " (ECL1/ECL2)"
			case 0x50:
				note = fmt.Sprintf(" (WinKey locked=%t)", v&1 != 0)
			case 0x5F:
				note = fmt.Sprintf(" (Touchpad ENTP=%t)", (v>>3)&1 != 0)
			case 0x95:
				note = " (APMD: 0狂暴/1游戏/2办公)"
			case 0xB8:
				note = " (EPWM)"
			case 0xC3:
				note = fmt.Sprintf(" (MaxFan FANM=%t)", v&1 != 0)
			case 0xD6:
				note = fmt.Sprintf(" (FANE=%t FAND=%t)", (v>>2)&1 != 0, (v>>3)&1 != 0)
			}
			fmt.Printf("  EC[0x%02X] = 0x%02X (%d)%s err=%v\n", r, v, v, note, rerr)
		}
		_ = dev.Close()
	}

	fmt.Println("\n=== PawnIO CPU Power (IntelMSR / IntelMCHBAR, read-only) ===")
	cp, err := pawnio.OpenCPUPower(p.PawnIOMSRModule, p.PawnIOMCHBARModule, nil)
	if err != nil {
		fmt.Printf("  CPUPower open skipped/failed: %v\n", err)
		os.Exit(0)
	}
	defer cp.Close()
	if cps, err := cp.ReadStatus(); err == nil {
		fmt.Printf("  MSR 0x610: PL1=%dW PL2=%dW locked=%t unit=%.4fW\n", cps.MSRPL1W, cps.MSRPL2W, cps.Locked, cps.PowerUnitW)
		if cps.HasMCHBAR {
			fmt.Printf("  MCHBAR 0x59A0: PL1=%dW PL2=%dW\n", cps.BIOSPL1W, cps.BIOSPL2W)
		} else {
			fmt.Println("  MCHBAR 0x59A0: unavailable")
		}
		time.Sleep(300 * time.Millisecond)
		if w, ok := cp.ReadPackagePowerW(); ok {
			fmt.Printf("  MSR 0x611 Package Power: %.1f W\n", w)
		} else {
			fmt.Println("  MSR 0x611 Package Power: unavailable")
		}
		if ts, terr := cp.ReadThrottleStatus(cps, sys.ACOnline); terr == nil {
			fmt.Printf("  MSR Throttle: active=%q (any=%t) | logged=%q\n", ts.ActiveSummary, ts.AnyActive, ts.LoggedSummary)
			fmt.Printf("  MSR Perf/Therm: Vcore=%.3fV Ratio=%d MHz | TjMax=%d°C TCCOff=%d (eff=%d°C) Core=%d°C Pkg=%d°C\n",
				ts.VcoreV, ts.RatioMHz, ts.TjMaxC, ts.TCCOffsetC, ts.EffectiveTCCMaxC, ts.CoreTempC, ts.PkgTempC)
			fmt.Printf("  MSR Raw: 0x19C=0x%016X 0x1B1=0x%016X 0x1A2=0x%016X 0x198=0x%016X\n",
				ts.Raw19C, ts.Raw1B1, ts.Raw1A2, ts.Raw198)
		} else {
			fmt.Printf("  MSR Throttle read error: %v\n", terr)
		}
	} else {
		fmt.Printf("  CPUPower ReadStatus error: %v\n", err)
	}
}

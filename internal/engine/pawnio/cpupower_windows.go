//go:build windows

package pawnio

import (
	"fmt"
	"log"
	"math"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	msrPerfStatus      uint64 = 0x198
	msrThermStatus     uint64 = 0x19C
	msrTempTarget      uint64 = 0x1A2
	msrPkgThermStatus  uint64 = 0x1B1
	msrPowerUnit       uint64 = 0x606
	msrPkgPowerLimit   uint64 = 0x610
	msrPkgEnergyStatus uint64 = 0x611
	mchbarPkgPowerLim  uint64 = 0x59A0
	powerLimitMask     uint64 = 0x7FFF | (0x7FFF << 32)

	// Official SHA-256 digests from namazso/PawnIO.Modules 0.2.11 (LGPL-2.1).
	intelMSRSHA256    = "d6ed85d65ab17a22f813ef98207d6d537155ee2ded5976a21cb48413c9b92e5f"
	intelMCHBARSHA256 = "3f82b832d99b4aac37d2a20fdb7c9baa2a3bc0488612c9019c9484eb0e8a6eae"

	MinPL1Watts = 15
	MaxPL1Watts = 65
	MinPL2Watts = 30
	MaxPL2Watts = 115
)

// CPUPowerStatus reports both the MSR copy (software override) and the read-only
// MCHBAR copy (platform/BIOS power mode limit). Effective CPU limit = min(MSR, MCHBAR).
type CPUPowerStatus struct {
	Available   bool   `json:"available"`
	HasMCHBAR   bool   `json:"has_mchbar"`
	MSRPL1W       int     `json:"msr_pl1_w"`
	MSRPL2W       int     `json:"msr_pl2_w"`
	MSRPL1TauSec  float64 `json:"msr_pl1_tau_sec"`
	BIOSPL1W      int     `json:"bios_pl1_w"`
	BIOSPL2W      int     `json:"bios_pl2_w"`
	BIOSPL1TauSec float64 `json:"bios_pl1_tau_sec"`
	Locked        bool    `json:"locked"`
	Overridden    bool    `json:"overridden"`
	PowerUnitW    float64 `json:"power_unit_w"`
}

const (
	powerLimitTauMask uint64 = 0x7F << 17
	minTauSec                = 1.0
	maxTauSec                = 56.0
)

// DecodePowerUnit extracts watts-per-LSB from Intel MSR_RAPL_POWER_UNIT (0x606).
func DecodePowerUnit(msr606 uint64) float64 {
	exp := msr606 & 0xF
	return 1.0 / float64(uint64(1)<<exp)
}

// DecodeEnergyUnit extracts joules-per-LSB from Intel MSR_RAPL_POWER_UNIT (0x606 bits 8..12).
func DecodeEnergyUnit(msr606 uint64) float64 {
	exp := (msr606 >> 8) & 0x1F
	if exp == 0 {
		return 1.0 / 16384.0
	}
	return 1.0 / float64(uint64(1)<<exp)
}

// DecodeTimeUnit extracts seconds-per-LSB from Intel MSR_RAPL_POWER_UNIT (0x606 bits 16..19).
func DecodeTimeUnit(msr606 uint64) float64 {
	exp := (msr606 >> 16) & 0xF
	if exp == 0 {
		return 1.0 / 1024.0
	}
	return 1.0 / float64(uint64(1)<<exp)
}

// DecodeTimeWindowSec extracts PL1 time window (Tau) in seconds from MSR 0x610 / MCHBAR 0x59A0.
func DecodeTimeWindowSec(raw uint64, timeUnitSec float64) float64 {
	if timeUnitSec <= 0 {
		timeUnitSec = 1.0 / 1024.0
	}
	y := (raw >> 17) & 0x1F
	z := (raw >> 22) & 0x03
	return (1.0 + float64(z)/4.0) * math.Exp2(float64(y)) * timeUnitSec
}

// EncodeTimeWindowField finds the closest valid Intel Tau encoding <= sec (clamped to [1, 56]s)
// and returns the shifted bits 23:17 field for MSR 0x610.
func EncodeTimeWindowField(sec, timeUnitSec float64) uint64 {
	if timeUnitSec <= 0 {
		timeUnitSec = 1.0 / 1024.0
	}
	if sec < minTauSec {
		sec = minTauSec
	} else if sec > maxTauSec {
		sec = maxTauSec
	}
	var bestField uint64
	bestVal := -1.0
	for y := uint64(0); y <= 31; y++ {
		for z := uint64(0); z <= 3; z++ {
			val := (1.0 + float64(z)/4.0) * math.Exp2(float64(y)) * timeUnitSec
			if val <= sec+1e-9 && val > bestVal {
				bestVal = val
				bestField = ((z << 5) | y) << 17
			}
		}
	}
	return bestField
}

// CalcPackagePowerW computes Intel RAPL package power in watts from two 32-bit
// MSR_PKG_ENERGY_STATUS (0x611) samples, safely handling unsigned wraparound.
func CalcPackagePowerW(prevRaw, curRaw uint32, energyUnitJ float64, dt time.Duration) (float64, bool) {
	if energyUnitJ <= 0 || dt < 100*time.Millisecond || dt > 30*time.Second {
		return 0, false
	}
	delta := curRaw - prevRaw
	w := float64(delta) * energyUnitJ / dt.Seconds()
	if math.IsNaN(w) || math.IsInf(w, 0) || w < 0 || w > 250 {
		return 0, false
	}
	return w, true
}

// DecodePowerLimits extracts PL1 (bits 0..14) and PL2 (bits 32..46) in whole watts.
func DecodePowerLimits(raw uint64, unitW float64) (pl1W, pl2W int) {
	if unitW <= 0 {
		unitW = 0.125
	}
	pl1Raw := raw & 0x7FFF
	pl2Raw := (raw >> 32) & 0x7FFF
	return int(math.Round(float64(pl1Raw) * unitW)), int(math.Round(float64(pl2Raw) * unitW))
}

// ComposePowerLimits updates only PL1 and PL2 magnitude fields in MSR 0x610,
// preserving enable, clamp, lock, and time-window (Tau) bits untouched.
func ComposePowerLimits(orig uint64, pl1W, pl2W int, unitW float64) uint64 {
	if unitW <= 0 {
		unitW = 0.125
	}
	pl1 := uint64(math.Round(float64(pl1W)/unitW)) & 0x7FFF
	pl2 := uint64(math.Round(float64(pl2W)/unitW)) & 0x7FFF
	return (orig &^ powerLimitMask) | pl1 | (pl2 << 32)
}

// ComposePowerLimitsWithTau updates PL1, PL2, and (when tauSec >= 1.0) the PL1
// time window field (bits 23:17) while preserving enable/clamp/lock bits.
func ComposePowerLimitsWithTau(orig uint64, pl1W, pl2W int, tauSec float64, unitW, timeUnitSec float64) uint64 {
	out := ComposePowerLimits(orig, pl1W, pl2W, unitW)
	if tauSec >= minTauSec {
		out = (out &^ powerLimitTauMask) | EncodeTimeWindowField(tauSec, timeUnitSec)
	}
	return out
}

// CPUPower accesses IntelMSR.bin (required) and IntelMCHBAR.bin (optional read-only)
// via the signed PawnIO driver. It never touches the ACPI EC bus.
type CPUPower struct {
	msrHandle     syscall.Handle
	mchbarHandle  syscall.Handle
	origMSR0x610  *uint64
	powerUnitW    float64
	energyUnitJ   float64
	timeUnitSec   float64
	prevEnergy    uint32
	prevEnergyAt  time.Time
	hasPrevEnergy bool
	mu            sync.Mutex
	logger        *log.Logger
}

func OpenCPUPower(msrPath, mchbarPath string, logger *log.Logger) (*CPUPower, error) {
	if logger == nil {
		logger = log.Default()
	}
	msrMod, err := loadVerifiedModule(msrPath, intelMSRSHA256, "IntelMSR.bin")
	if err != nil {
		return nil, err
	}
	msrH, err := openPawnDevice(logger)
	if err != nil {
		return nil, err
	}
	if _, err := deviceIoControl(msrH, ioctlLoadBin, msrMod, nil); err != nil {
		procCloseHandle.Call(uintptr(msrH))
		return nil, fmt.Errorf("加载 IntelMSR.bin 失败: %w", err)
	}

	var mchH syscall.Handle
	if mchbarPath != "" {
		if mchMod, err := loadVerifiedModule(mchbarPath, intelMCHBARSHA256, "IntelMCHBAR.bin"); err == nil {
			if h, err := openPawnDeviceRaw(); err == nil {
				if _, err := deviceIoControl(h, ioctlLoadBin, mchMod, nil); err == nil {
					mchH = h
				} else {
					procCloseHandle.Call(uintptr(h))
					logger.Printf("加载 IntelMCHBAR.bin 失败（忽略，仅保留 MSR）: %v", err)
				}
			}
		} else {
			logger.Printf("跳过 IntelMCHBAR.bin: %v", err)
		}
	}

	cp := &CPUPower{
		msrHandle:    msrH,
		mchbarHandle: mchH,
		logger:       logger,
	}
	if u, err := cp.readMSR(msrPowerUnit); err == nil {
		cp.powerUnitW = DecodePowerUnit(u)
		cp.energyUnitJ = DecodeEnergyUnit(u)
		cp.timeUnitSec = DecodeTimeUnit(u)
	} else {
		cp.powerUnitW = 0.125
		cp.energyUnitJ = 1.0 / 16384.0
		cp.timeUnitSec = 1.0 / 1024.0
	}
	// Seed initial RAPL energy counter so the first telemetry tick returns live wattage.
	if raw, err := cp.readMSR(msrPkgEnergyStatus); err == nil {
		cp.prevEnergy = uint32(raw)
		cp.prevEnergyAt = time.Now()
		cp.hasPrevEnergy = true
	}
	return cp, nil
}

// ReadPackagePowerW samples Intel MSR_PKG_ENERGY_STATUS (0x611) and returns
// average CPU package wattage since the previous call. Never touches the EC bus.
func (c *CPUPower) ReadPackagePowerW() (float64, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.msrHandle == 0 {
		return 0, false
	}
	if c.energyUnitJ <= 0 {
		if u, err := c.readMSR(msrPowerUnit); err == nil {
			c.powerUnitW = DecodePowerUnit(u)
			c.energyUnitJ = DecodeEnergyUnit(u)
		} else {
			c.energyUnitJ = 1.0 / 16384.0
		}
	}
	raw, err := c.readMSR(msrPkgEnergyStatus)
	if err != nil {
		return 0, false
	}
	cur := uint32(raw)
	now := time.Now()
	var w float64
	var ok bool
	if c.hasPrevEnergy {
		w, ok = CalcPackagePowerW(c.prevEnergy, cur, c.energyUnitJ, now.Sub(c.prevEnergyAt))
	}
	c.prevEnergy = cur
	c.prevEnergyAt = now
	c.hasPrevEnergy = true
	return w, ok
}

func (c *CPUPower) readMSR(idx uint64) (uint64, error) {
	res, err := pawnExecute(c.msrHandle, "ioctl_read_msr", []int64{int64(idx)}, 1)
	if err != nil {
		return 0, err
	}
	return uint64(res[0]), nil
}

func (c *CPUPower) writeMSR(idx, val uint64) error {
	_, err := pawnExecute(c.msrHandle, "ioctl_write_msr", []int64{int64(idx), int64(val)}, 0)
	return err
}

// CPUThrottleStatus decodes read-only IntelMSR throttle flags, voltage, clock
// ratio, and TjMax/TCC offset (strictly using verified IntelMSR.bin allowlist).
type CPUThrottleStatus struct {
	Available          bool    `json:"available"`
	AnyActive          bool    `json:"any_active"`
	ProchotActive      bool    `json:"prochot_active"`
	ProchotLog         bool    `json:"prochot_log"`
	ThermalActive      bool    `json:"thermal_active"`
	ThermalLog         bool    `json:"thermal_log"`
	PowerLimitActive   bool    `json:"power_limit_active"`
	PowerLimitLog      bool    `json:"power_limit_log"`
	CurrentLimitActive bool    `json:"current_limit_active"`
	CurrentLimitLog    bool    `json:"current_limit_log"`
	CrossDomainActive  bool    `json:"cross_domain_active"`
	CrossDomainLog     bool    `json:"cross_domain_log"`
	MCHBARClamped      bool    `json:"mchbar_clamped"`
	VcoreV             float64 `json:"vcore_v"`
	RatioMHz           int     `json:"ratio_mhz"`
	TjMaxC             int     `json:"tj_max_c"`
	TCCOffsetC         int     `json:"tcc_offset_c"`
	EffectiveTCCMaxC   int     `json:"effective_tcc_max_c"`
	CoreTempC          int     `json:"core_temp_c"`
	PkgTempC           int     `json:"pkg_temp_c"`
	ActiveSummary      string  `json:"active_summary"`
	LoggedSummary      string  `json:"logged_summary"`
	Raw19C             uint64  `json:"raw_19c"`
	Raw1B1             uint64  `json:"raw_1b1"`
	Raw1A2             uint64  `json:"raw_1a2"`
	Raw198             uint64  `json:"raw_198"`
}

// DecodeThrottleStatus decodes IA32_THERM_STATUS (0x19C), IA32_PACKAGE_THERM_STATUS (0x1B1),
// MSR_TEMPERATURE_TARGET (0x1A2), and IA32_PERF_STATUS (0x198) plus MCHBAR/AC clamp state.
func DecodeThrottleStatus(r19C, r1B1, r1A2, r198 uint64, pl CPUPowerStatus, acOnline bool) CPUThrottleStatus {
	ts := CPUThrottleStatus{
		Available:          true,
		Raw19C:             r19C,
		Raw1B1:             r1B1,
		Raw1A2:             r1A2,
		Raw198:             r198,
		ProchotActive:      (r19C&(1<<2)) != 0 || (r1B1&(1<<2)) != 0,
		ProchotLog:         (r19C&(1<<3)) != 0 || (r1B1&(1<<3)) != 0,
		ThermalActive:      (r19C&(1<<0)) != 0 || (r1B1&(1<<0)) != 0 || (r19C&(1<<4)) != 0 || (r1B1&(1<<4)) != 0,
		ThermalLog:         (r19C&(1<<1)) != 0 || (r1B1&(1<<1)) != 0 || (r19C&(1<<5)) != 0 || (r1B1&(1<<5)) != 0,
		PowerLimitActive:   (r19C&(1<<10)) != 0 || (r1B1&(1<<10)) != 0,
		PowerLimitLog:      (r19C&(1<<11)) != 0 || (r1B1&(1<<11)) != 0,
		CurrentLimitActive: (r19C & (1 << 12)) != 0,
		CurrentLimitLog:    (r19C & (1 << 13)) != 0,
		CrossDomainActive:  (r19C & (1 << 14)) != 0,
		CrossDomainLog:     (r19C & (1 << 15)) != 0,
		MCHBARClamped:      acOnline && pl.HasMCHBAR && pl.BIOSPL1W > 0 && pl.BIOSPL1W < 30,
	}

	tj := int((r1A2 >> 16) & 0xFF)
	tccOff := int((r1A2 >> 24) & 0x3F)
	if tj >= 60 && tj <= 125 {
		ts.TjMaxC = tj
		ts.TCCOffsetC = tccOff
		if tccOff >= 0 && tccOff < tj {
			ts.EffectiveTCCMaxC = tj - tccOff
		}
		if (r19C & (1 << 31)) != 0 {
			dro := int((r19C >> 16) & 0x7F)
			if dro >= 0 && dro < tj {
				ts.CoreTempC = tj - dro
			}
		}
		pkgDro := int((r1B1 >> 16) & 0x7F)
		if pkgDro > 0 && pkgDro < tj {
			ts.PkgTempC = tj - pkgDro
		}
	}

	ratio := int((r198 >> 8) & 0xFF)
	if ratio > 0 && ratio <= 80 {
		ts.RatioMHz = ratio * 100
	}
	vRaw := (r198 >> 32) & 0xFFFF
	if vRaw > 0 {
		v := float64(vRaw) / 8192.0
		if v >= 0.3 && v <= 1.8 {
			ts.VcoreV = v
		}
	}

	var active []string
	if ts.ProchotActive {
		active = append(active, "PROCHOT#")
	}
	if ts.ThermalActive {
		active = append(active, "温度墙")
	}
	if ts.PowerLimitActive {
		active = append(active, "功耗墙")
	}
	if ts.CurrentLimitActive {
		active = append(active, "电流墙")
	}
	if ts.CrossDomainActive {
		active = append(active, "跨域限频")
	}
	if ts.MCHBARClamped {
		active = append(active, fmt.Sprintf("MCHBAR %dW", pl.BIOSPL1W))
	}
	ts.AnyActive = len(active) > 0
	if ts.AnyActive {
		ts.ActiveSummary = strings.Join(active, " / ")
	} else {
		ts.ActiveSummary = "无限频"
	}

	var logged []string
	if ts.ProchotLog {
		logged = append(logged, "PROCHOT#")
	}
	if ts.ThermalLog {
		logged = append(logged, "温度墙")
	}
	if ts.PowerLimitLog {
		logged = append(logged, "功耗墙")
	}
	if ts.CurrentLimitLog {
		logged = append(logged, "电流墙")
	}
	if ts.CrossDomainLog {
		logged = append(logged, "跨域限频")
	}
	if len(logged) > 0 {
		ts.LoggedSummary = strings.Join(logged, " / ")
	} else {
		ts.LoggedSummary = "无"
	}
	return ts
}

// ReadThrottleStatus reads only the verified allowlisted IntelMSR registers
// (0x19C, 0x1B1, 0x1A2, 0x198) to detect live throttle reasons, Vcore, and TjMax.
func (c *CPUPower) ReadThrottleStatus(pl CPUPowerStatus, acOnline bool) (CPUThrottleStatus, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.msrHandle == 0 {
		return CPUThrottleStatus{}, fmt.Errorf("IntelMSR 未连接")
	}
	r19C, err1 := c.readMSR(msrThermStatus)
	r1B1, err2 := c.readMSR(msrPkgThermStatus)
	r1A2, err3 := c.readMSR(msrTempTarget)
	r198, err4 := c.readMSR(msrPerfStatus)
	if err1 != nil && err2 != nil && err3 != nil && err4 != nil {
		return CPUThrottleStatus{}, err1
	}
	return DecodeThrottleStatus(r19C, r1B1, r1A2, r198, pl, acOnline), nil
}

// ReadStatus reports both the MSR copy and optional MCHBAR copy of package power limits.
func (c *CPUPower) ReadStatus() (CPUPowerStatus, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.msrHandle == 0 {
		return CPUPowerStatus{}, fmt.Errorf("IntelMSR 未连接")
	}
	if c.powerUnitW <= 0 || c.timeUnitSec <= 0 {
		if u, err := c.readMSR(msrPowerUnit); err == nil {
			c.powerUnitW = DecodePowerUnit(u)
			c.timeUnitSec = DecodeTimeUnit(u)
		} else {
			if c.powerUnitW <= 0 {
				c.powerUnitW = 0.125
			}
			if c.timeUnitSec <= 0 {
				c.timeUnitSec = 1.0 / 1024.0
			}
		}
	}
	raw, err := c.readMSR(msrPkgPowerLimit)
	if err != nil {
		return CPUPowerStatus{}, err
	}
	pl1, pl2 := DecodePowerLimits(raw, c.powerUnitW)
	st := CPUPowerStatus{
		Available:    true,
		MSRPL1W:      pl1,
		MSRPL2W:      pl2,
		MSRPL1TauSec: DecodeTimeWindowSec(raw, c.timeUnitSec),
		Locked:       (raw & (1 << 63)) != 0,
		Overridden:   c.origMSR0x610 != nil,
		PowerUnitW:   c.powerUnitW,
	}
	if c.mchbarHandle != 0 {
		if res, err := pawnExecute(c.mchbarHandle, "ioctl_read_qword", []int64{int64(mchbarPkgPowerLim)}, 1); err == nil {
			mraw := uint64(res[0])
			bp1, bp2 := DecodePowerLimits(mraw, c.powerUnitW)
			st.HasMCHBAR = true
			st.BIOSPL1W = bp1
			st.BIOSPL2W = bp2
			st.BIOSPL1TauSec = DecodeTimeWindowSec(mraw, c.timeUnitSec)
		}
	}
	return st, nil
}

func (c *CPUPower) SetLimits(pl1W, pl2W int) error {
	return c.SetLimitsWithTau(pl1W, pl2W, 0)
}

func (c *CPUPower) SetLimitsWithTau(pl1W, pl2W int, tauSec float64) error {
	if pl1W < MinPL1Watts || pl1W > MaxPL1Watts {
		return fmt.Errorf("PL1 必须在 %d–%d W 之间", MinPL1Watts, MaxPL1Watts)
	}
	if pl2W < MinPL2Watts || pl2W > MaxPL2Watts {
		return fmt.Errorf("PL2 必须在 %d–%d W 之间", MinPL2Watts, MaxPL2Watts)
	}
	if pl2W < pl1W {
		return fmt.Errorf("PL2 (%dW) 不能低于 PL1 (%dW)", pl2W, pl1W)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.msrHandle == 0 {
		return fmt.Errorf("IntelMSR 未连接")
	}
	cur, err := c.readMSR(msrPkgPowerLimit)
	if err != nil {
		return err
	}
	if cur&(1<<63) != 0 {
		return fmt.Errorf("MSR 0x610 已被 BIOS 锁定（bit63=1），无法通过软件修改")
	}
	if c.origMSR0x610 == nil {
		orig := cur
		c.origMSR0x610 = &orig
	}
	wanted := ComposePowerLimitsWithTau(cur, pl1W, pl2W, tauSec, c.powerUnitW, c.timeUnitSec)
	if wanted == cur {
		return nil
	}
	if err := c.writeMSR(msrPkgPowerLimit, wanted); err != nil {
		return err
	}
	c.logger.Printf("已设置 CPU MSR 0x610: PL1=%dW PL2=%dW Tau=%.1fs (raw=0x%016X)", pl1W, pl2W, DecodeTimeWindowSec(wanted, c.timeUnitSec), wanted)
	return nil
}

func (c *CPUPower) Restore() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.msrHandle == 0 || c.origMSR0x610 == nil {
		return nil
	}
	orig := *c.origMSR0x610
	if err := c.writeMSR(msrPkgPowerLimit, orig); err != nil {
		return err
	}
	c.logger.Printf("已恢复原始 CPU MSR 0x610=0x%016X", orig)
	c.origMSR0x610 = nil
	return nil
}

func (c *CPUPower) Close() error {
	if c == nil {
		return nil
	}
	_ = c.Restore()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.mchbarHandle != 0 {
		procCloseHandle.Call(uintptr(c.mchbarHandle))
		c.mchbarHandle = 0
	}
	if c.msrHandle != 0 {
		procCloseHandle.Call(uintptr(c.msrHandle))
		c.msrHandle = 0
	}
	return nil
}

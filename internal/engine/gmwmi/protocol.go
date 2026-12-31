package gmwmi

import "encoding/binary"

const (
	BufferSize = 32

	CmdRead  = 0xFA00
	CmdWrite = 0xFB00

	// Complete command matrix verified against official ControlCenter.exe AND SQ111 DSDT WSAA.
	SubLED            = 0x0100 // FA00: get_led | FB00: SetSingleDevice / SetAllLEDDevice
	SubSensors        = 0x0200 // FA00: CPU/GPU temp, RPM, LKCL | FB00: a2=0 -> DWNK (WinKey); a2=1 writes EC[0xD6] (UNSAFE on P006B0 — disabled)
	SubCapabilities   = 0x0201 // FA00: CheckBIOSVersion / model (48=non-RGB, 49+=RGB)
	SubHardwareStatus = 0x0202 // FA00: ENTP/AWMI/HSR/DDS | FB00: a2=1 TPON / a2=0 TPOF (Touchpad)
	SubDisplayMode    = 0x0203 // FA00: GetDisplayStatus | FB00: SetDisplayControl (1=Hybrid, 2=Discrete, 3=UMA)
	SubHSR            = 0x0204 // FA00: GetHSRStatus | FB00: SetHSRStatus (only if HWStatus.SupportsHSR)
	SubFanData        = 0x0205 // FA00: returns 1 (NLXB default table) | FB00: no-op on SQ111 DSDT
	SubFanMode        = 0x0206 // FA00/FB00: no-op on SQ111 DSDT (kept for newer NLXB revisions)
	SubSysSensors     = 0x0207 // FA00: 3-fan SYS sensors (not present on SQ111)
	SubPowerMode      = 0x0300 // FA00: read EC[0x95] APMD | FB00: SetPowerMode (0=狂暴, 1=游戏, 2=办公)
	SubClearEvent     = 0x0400 // FB00: SetEventStatus

	PowerModeHighPerf = 0
	PowerModeGaming   = 1
	PowerModeOffice   = 2

	// Display MUX values verified from SQ111 DSDT WSAA (+0836..+08CB) and ControlCenter.exe.
	DisplayHybrid   = 1
	DisplayDiscrete = 2
	DisplayUMA      = 3
)

// Buffer is the 32-byte little-endian payload for root\wmi:RW_GMWMI.BufferBytes.
type Buffer [BufferSize]byte

func (b *Buffer) A0() uint16 { return binary.LittleEndian.Uint16(b[0:2]) }
func (b *Buffer) A1() uint16 { return binary.LittleEndian.Uint16(b[2:4]) }
func (b *Buffer) A2() uint32 { return binary.LittleEndian.Uint32(b[4:8]) }
func (b *Buffer) A3() uint32 { return binary.LittleEndian.Uint32(b[8:12]) }
func (b *Buffer) A4() uint32 { return binary.LittleEndian.Uint32(b[12:16]) }
func (b *Buffer) A5() uint32 { return binary.LittleEndian.Uint32(b[16:20]) }
func (b *Buffer) A6() uint32 { return binary.LittleEndian.Uint32(b[20:24]) }
func (b *Buffer) A7() uint32 { return binary.LittleEndian.Uint32(b[24:28]) }

func (b *Buffer) SetA0(v uint16) { binary.LittleEndian.PutUint16(b[0:2], v) }
func (b *Buffer) SetA1(v uint16) { binary.LittleEndian.PutUint16(b[2:4], v) }
func (b *Buffer) SetA2(v uint32) { binary.LittleEndian.PutUint32(b[4:8], v) }
func (b *Buffer) SetA3(v uint32) { binary.LittleEndian.PutUint32(b[8:12], v) }
func (b *Buffer) SetA4(v uint32) { binary.LittleEndian.PutUint32(b[12:16], v) }
func (b *Buffer) SetA5(v uint32) { binary.LittleEndian.PutUint32(b[16:20], v) }
func (b *Buffer) SetA6(v uint32) { binary.LittleEndian.PutUint32(b[20:24], v) }

func NewRequest(a0, a1 uint16, a2, a3, a4 uint32) Buffer {
	var b Buffer
	b.SetA0(a0)
	b.SetA1(a1)
	b.SetA2(a2)
	b.SetA3(a3)
	b.SetA4(a4)
	return b
}

func NewRequestA6(a0, a1 uint16, a2, a3, a4, a5, a6 uint32) Buffer {
	b := NewRequest(a0, a1, a2, a3, a4)
	b.SetA5(a5)
	b.SetA6(a6)
	return b
}

type Capabilities struct {
	RawVersion       uint16 `json:"raw_version"`
	RawA1            uint16 `json:"raw_a1"`
	Model            uint32 `json:"model"`
	RawA3            uint32 `json:"raw_a3"`
	UserFanSupported bool   `json:"user_fan_supported"`
	IsNewPowerMode   bool   `json:"is_new_power_mode"`
	Support3Fan      bool   `json:"support_3fan"`
	HasRGBKeyboard   bool   `json:"has_rgb_keyboard"`
	Valid            bool   `json:"valid"`
}

func ParseCapabilities(b Buffer) Capabilities {
	v := b.A0()
	m := b.A2()
	valid := v != 0 && v != CmdRead
	hasRGB := false
	if valid {
		// Exact non-RGB SKU IDs from ControlCenter.exe HiddenLEDControlPage & SQ111 DSDT (RGBK==0 -> 48).
		switch m {
		case 48, 51, 53, 55:
			hasRGB = false
		default:
			hasRGB = true
		}
	}
	return Capabilities{
		RawVersion:       v,
		RawA1:            b.A1(),
		Model:            m,
		RawA3:            b.A3(),
		UserFanSupported: v >= 0x0200,
		IsNewPowerMode:   v >= 0x0106,
		Support3Fan:      m == 52 || m == 53,
		HasRGBKeyboard:   hasRGB,
		Valid:            valid,
	}
}

// HardwareStatus is decoded from 0xFA00 / 0x0202 (SQ111 DSDT WSAA +01F8..+02C8).
type HardwareStatus struct {
	RawVersion      uint16 `json:"raw_version"`
	TouchpadEnabled bool   `json:"touchpad_enabled"` // EC[0x5F].b3 ENTP
	AdapterStatus   uint32 `json:"adapter_status"`   // EC[0xAD] AWMI
	SupportsHSR     bool   `json:"supports_hsr"`     // a4 == 2
	SupportsDDS     bool   `json:"supports_dds"`     // a6 == 2
	Valid           bool   `json:"valid"`
}

func ParseHardwareStatus(b Buffer) HardwareStatus {
	v := b.A0()
	return HardwareStatus{
		RawVersion:      v,
		TouchpadEnabled: b.A2() != 0,
		AdapterStatus:   b.A3(),
		SupportsHSR:     b.A4() == 2,
		SupportsDDS:     b.A6() == 2,
		Valid:           v != 0 && v != CmdRead,
	}
}

// DisplayStatus is decoded from 0xFA00 / 0x0203 (SQ111 DSDT WSAA +02CB..+0398).
type DisplayStatus struct {
	Mode        uint32 `json:"mode"`         // 1=Hybrid, 2=Discrete, 3=UMA
	HDMIPlugged bool   `json:"hdmi_plugged"` // a3 != 0
	BootMode    uint32 `json:"boot_mode"`    // a4
}

func ParseDisplayStatus(b Buffer) DisplayStatus {
	return DisplayStatus{
		Mode:        b.A2(),
		HDMIPlugged: b.A3() != 0,
		BootMode:    b.A4(),
	}
}

type Sensors struct {
	CPUTemp *float64 `json:"cpu_temp"`
	GPUTemp *float64 `json:"gpu_temp"`
	SysTemp *float64 `json:"sys_temp"`
	CPURPM  *uint16  `json:"cpu_rpm"`
	GPURPM  *uint16  `json:"gpu_rpm"`
	SysRPM  *uint16  `json:"sys_rpm"`
}

func tempPtr(v uint32) *float64 {
	t := float64(byte(v))
	if t <= 0 || t > 130 {
		return nil
	}
	return &t
}

func rpmPtr(v uint32) *uint16 {
	r := uint16(v)
	if r == 0 || r > 12000 {
		return nil
	}
	return &r
}

func ParseSensors(b Buffer) Sensors {
	return Sensors{
		CPUTemp: tempPtr(b.A2()),
		GPUTemp: tempPtr(b.A3()),
		CPURPM:  rpmPtr(b.A4()),
		GPURPM:  rpmPtr(b.A5()),
	}
}

func ParseSysSensors(b Buffer) (*float64, *uint16) {
	return tempPtr(b.A2()), rpmPtr(b.A3())
}

// CommandPreset is used by the Diagnostics raw frame console.
type CommandPreset struct {
	Label    string
	ReadOnly bool
	A0       uint16
	A1       uint16
	Desc     string
}

// Note: SubHardwareStatus (0xFA00/0x0202) is intentionally excluded from ReadOnlyPresets
// because SQ111 DSDT WSAA writes CMOS 0xB0 and EC DDSS even on a GET 0x0202 request.
var ReadOnlyPresets = []CommandPreset{
	{Label: "能力探测", ReadOnly: true, A0: CmdRead, A1: SubCapabilities, Desc: "BIOS WMI 版本、机型代号与 RGB/风扇支持"},
	{Label: "传感器", ReadOnly: true, A0: CmdRead, A1: SubSensors, Desc: "CPU/GPU 温度与转速 RPM"},
	{Label: "显示模式", ReadOnly: true, A0: CmdRead, A1: SubDisplayMode, Desc: "MUX 当前状态 (1=混合 2=独显直连 3=纯核显)"},
	{Label: "性能模式", ReadOnly: true, A0: CmdRead, A1: SubPowerMode, Desc: "当前硬件性能档位 EC[0x95] APMD (0狂暴/1游戏/2办公)"},
	{Label: "HSR 高刷", ReadOnly: true, A0: CmdRead, A1: SubHSR, Desc: "屏幕刷新率切换状态"},
	{Label: "默认风扇表", ReadOnly: true, A0: CmdRead, A1: SubFanData, Desc: "BIOS 出厂风扇参数编号"},
	{Label: "LED 状态", ReadOnly: true, A0: CmdRead, A1: SubLED, Desc: "键盘背光/分区 RGB 状态"},
}

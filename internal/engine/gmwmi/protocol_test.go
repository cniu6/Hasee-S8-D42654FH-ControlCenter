package gmwmi

import "testing"

func TestBufferRoundTrip(t *testing.T) {
	b := NewRequest(CmdWrite, SubFanData, 60, 70, 255)
	if b.A0() != CmdWrite || b.A1() != SubFanData || b.A2() != 60 || b.A3() != 70 || b.A4() != 255 {
		t.Fatalf("unexpected buffer fields: a0=0x%X a1=0x%X a2=%d a3=%d a4=%d", b.A0(), b.A1(), b.A2(), b.A3(), b.A4())
	}
}

func TestWinKeyAndFanBoostFrames(t *testing.T) {
	lock := WinKeyRequest(true)
	if lock.A0() != CmdWrite || lock.A1() != SubSensors || lock.A2() != 0 || lock.A6() != 1 {
		t.Fatalf("WinKey lock mismatch: a0=0x%X a1=0x%X a2=%d a6=%d", lock.A0(), lock.A1(), lock.A2(), lock.A6())
	}
	unlock := WinKeyRequest(false)
	if unlock.A0() != CmdWrite || unlock.A1() != SubSensors || unlock.A2() != 0 || unlock.A6() != 0 {
		t.Fatalf("WinKey unlock mismatch: a0=0x%X a1=0x%X a2=%d a6=%d", unlock.A0(), unlock.A1(), unlock.A2(), unlock.A6())
	}

	boostOn := FanBoostRequest(true)
	if boostOn.A0() != CmdWrite || boostOn.A1() != SubSensors || boostOn.A2() != 1 || boostOn.A6() != 0 {
		t.Fatalf("FanBoost ON mismatch: a0=0x%X a1=0x%X a2=%d a6=%d", boostOn.A0(), boostOn.A1(), boostOn.A2(), boostOn.A6())
	}
	boostOff := FanBoostRequest(false)
	if boostOff.A0() != CmdWrite || boostOff.A1() != SubSensors || boostOff.A2() != 1 || boostOff.A6() != 1 {
		t.Fatalf("FanBoost OFF mismatch: a0=0x%X a1=0x%X a2=%d a6=%d", boostOff.A0(), boostOff.A1(), boostOff.A2(), boostOff.A6())
	}

	cli := NewClient("nonexistent.exe", false, nil)
	if _, err := cli.SetFanBoost(t.Context(), true); err == nil {
		t.Fatalf("SetFanBoost(true) must refuse unsafe WMI 0xFB00/0x0200 (a2=1) frame")
	}
	if _, err := cli.SetFanBoost(t.Context(), false); err == nil {
		t.Fatalf("SetFanBoost(false) must refuse unsafe WMI 0xFB00/0x0200 (a2=1) frame")
	}
}

func TestParseCapabilities(t *testing.T) {
	var b48 Buffer
	b48.SetA0(0x010D)
	b48.SetA2(48)
	c48 := ParseCapabilities(b48)
	if !c48.Valid || !c48.IsNewPowerMode || c48.UserFanSupported || c48.Support3Fan || c48.HasRGBKeyboard {
		t.Fatalf("unexpected SQ111 model=48 caps: %+v", c48)
	}

	var b49 Buffer
	b49.SetA0(0x0201)
	b49.SetA2(49)
	c49 := ParseCapabilities(b49)
	if !c49.Valid || !c49.UserFanSupported || !c49.HasRGBKeyboard {
		t.Fatalf("unexpected model=49 caps: %+v", c49)
	}

	var b52 Buffer
	b52.SetA0(0x0201)
	b52.SetA2(52)
	c52 := ParseCapabilities(b52)
	if !c52.Support3Fan || !c52.HasRGBKeyboard {
		t.Fatalf("unexpected model=52 caps: %+v", c52)
	}
}

func TestParseHardwareAndDisplayStatus(t *testing.T) {
	var hw Buffer
	hw.SetA0(0x0114)
	hw.SetA2(0) // ENTP=0
	hw.SetA3(1) // AWMI=1
	hw.SetA4(1) // HSR not supported
	hw.SetA6(0) // DDS not supported
	hs := ParseHardwareStatus(hw)
	if !hs.Valid || hs.TouchpadEnabled || hs.AdapterStatus != 1 || hs.SupportsHSR || hs.SupportsDDS {
		t.Fatalf("unexpected hw status: %+v", hs)
	}

	hw.SetA2(1)
	hw.SetA4(2)
	hw.SetA6(2)
	hs2 := ParseHardwareStatus(hw)
	if !hs2.TouchpadEnabled || !hs2.SupportsHSR || !hs2.SupportsDDS {
		t.Fatalf("unexpected hw2 status: %+v", hs2)
	}

	var dm Buffer
	dm.SetA2(DisplayDiscrete)
	dm.SetA3(1)
	dm.SetA4(DisplayDiscrete)
	ds := ParseDisplayStatus(dm)
	if ds.Mode != DisplayDiscrete || !ds.HDMIPlugged || ds.BootMode != DisplayDiscrete {
		t.Fatalf("unexpected display status: %+v", ds)
	}
}

func TestParseSensors(t *testing.T) {
	var b Buffer
	b.SetA2(65)
	b.SetA3(58)
	b.SetA4(3400)
	b.SetA5(3100)
	s := ParseSensors(b)
	if s.CPUTemp == nil || *s.CPUTemp != 65 || s.GPUTemp == nil || *s.GPUTemp != 58 {
		t.Fatalf("unexpected temps: %+v", s)
	}
	if s.CPURPM == nil || *s.CPURPM != 3400 || s.GPURPM == nil || *s.GPURPM != 3100 {
		t.Fatalf("unexpected rpm: %+v", s)
	}
}

func TestReadOnlyPresetsExcludes0202(t *testing.T) {
	for _, p := range ReadOnlyPresets {
		if p.A1 == SubHardwareStatus {
			t.Fatalf("ReadOnlyPresets must NOT include SubHardwareStatus (0x0202): SQ111 DSDT writes CMOS 0xB0 on read")
		}
	}
}

func TestParseBoostEvent(t *testing.T) {
	if on, ok := ParseBoostEvent("00030001"); !ok || !on {
		t.Fatalf("expected boost ON, got on=%t ok=%t", on, ok)
	}
	if on, ok := ParseBoostEvent("00030000"); !ok || on {
		t.Fatalf("expected boost OFF, got on=%t ok=%t", on, ok)
	}
	if _, ok := ParseBoostEvent("00050001"); ok {
		t.Fatalf("adapter event must not match boost")
	}
}

//go:build windows

package powerctl

import (
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"

	"shenzhou_fan/internal/process"
)

const (
	SubProcessor    = "54533251-82be-4824-96c1-47b60b740d00"
	guidMinThrottle = "893dee8e-2bef-41e0-89c6-b55d0929964c"
	guidMaxThrottle = "bc5038f7-23e0-4960-96da-33abaf5935ec"
	guidBoostMode   = "be337238-0d82-4146-a960-4f3749d470c7"
	guidEPP         = "36687f9e-e3a5-4dbf-b1dc-15eb381c6863"

	SubPCIe  = "501a4d13-42af-4429-9fd1-a8218c268e20"
	guidASPM = "ee12f906-d277-404b-b6da-e5fa1a576df5"
)

var BoostModes = []string{
	"0: 禁用睿频",
	"1: 启用",
	"2: 积极",
	"3: 高效启用",
	"4: 高效积极",
	"5: 保底积极",
	"6: 保底高效积极",
}

type State struct {
	MinPct    int
	MaxPct    int
	BoostMode int
	EPPPct    int
	ASPMMode  int
}

var acRe = regexp.MustCompile(`(?:当前交流电源设置索引|Current AC Power Setting Index):\s*0x([0-9a-fA-F]+)`)

func querySetting(sub, setting string) int {
	cmd := exec.Command("powercfg.exe", "/qh", "SCHEME_CURRENT", sub, setting)
	cmd.SysProcAttr = process.HiddenSysProcAttr()
	out, err := cmd.Output()
	if err != nil {
		return -1
	}
	if m := acRe.FindStringSubmatch(process.DecodeOutput(out)); m != nil {
		v, err := strconv.ParseInt(m[1], 16, 32)
		if err == nil {
			return int(v)
		}
	}
	return -1
}

func ReadState() State {
	return State{
		MinPct:    querySetting(SubProcessor, guidMinThrottle),
		MaxPct:    querySetting(SubProcessor, guidMaxThrottle),
		BoostMode: querySetting(SubProcessor, guidBoostMode),
		EPPPct:    querySetting(SubProcessor, guidEPP),
		ASPMMode:  querySetting(SubPCIe, guidASPM),
	}
}

func setSetting(sub, setting string, acVal, dcVal int) error {
	c1 := exec.Command("powercfg.exe", "/setacvalueindex", "SCHEME_CURRENT", sub, setting, strconv.Itoa(acVal))
	c1.SysProcAttr = process.HiddenSysProcAttr()
	if out, err := c1.CombinedOutput(); err != nil {
		return fmt.Errorf("AC 设置失败: %w (%s)", err, strings.TrimSpace(process.DecodeOutput(out)))
	}
	c2 := exec.Command("powercfg.exe", "/setdcvalueindex", "SCHEME_CURRENT", sub, setting, strconv.Itoa(dcVal))
	c2.SysProcAttr = process.HiddenSysProcAttr()
	_, _ = c2.CombinedOutput()
	c3 := exec.Command("powercfg.exe", "/setactive", "SCHEME_CURRENT")
	c3.SysProcAttr = process.HiddenSysProcAttr()
	if out, err := c3.CombinedOutput(); err != nil {
		return fmt.Errorf("应用电源方案失败: %w (%s)", err, strings.TrimSpace(process.DecodeOutput(out)))
	}
	return nil
}

func SetCPUMaxPct(pct int) error {
	return setSetting(SubProcessor, guidMaxThrottle, clamp(pct, 5, 100), clamp(pct, 5, 100))
}

func SetCPUMinPct(pct int) error {
	return setSetting(SubProcessor, guidMinThrottle, clamp(pct, 5, 100), clamp(pct, 5, 100))
}

func SetBoostMode(mode int) error {
	return setSetting(SubProcessor, guidBoostMode, clamp(mode, 0, 6), clamp(mode, 0, 6))
}

func SetEPP(pct int) error {
	return setSetting(SubProcessor, guidEPP, clamp(pct, 0, 100), clamp(pct, 0, 100))
}

func SetASPM(mode int) error {
	return setSetting(SubPCIe, guidASPM, clamp(mode, 0, 2), clamp(mode, 0, 2))
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

//go:build windows

package gpuclk

import (
	"fmt"
	"os/exec"
	"strconv"
	"strings"

	"shenzhou_fan/internal/process"
)

type Caps struct {
	Available  bool
	Name       string
	MinW       float64
	MaxW       float64
	DefaultW   float64
	DrawW      float64
	LimitW     float64
	MaxCoreMHz int
	MaxMemMHz  int
	PState     string
}

func Query() Caps {
	cmd := exec.Command("nvidia-smi.exe",
		"--query-gpu=name,power.draw,power.limit,power.min_limit,power.max_limit,power.default_limit,clocks.max.gr,clocks.max.mem,pstate",
		"--format=csv,noheader,nounits")
	cmd.SysProcAttr = process.HiddenSysProcAttr()
	out, err := cmd.Output()
	if err != nil {
		return Caps{}
	}
	line := strings.TrimSpace(strings.Split(process.DecodeOutput(out), "\n")[0])
	parts := strings.Split(line, ",")
	if len(parts) < 9 {
		return Caps{}
	}
	pf := func(i int) float64 {
		v, _ := strconv.ParseFloat(strings.TrimSpace(parts[i]), 64)
		return v
	}
	pi := func(i int) int {
		v, _ := strconv.Atoi(strings.TrimSpace(parts[i]))
		return v
	}
	return Caps{
		Available:  true,
		Name:       strings.TrimSpace(parts[0]),
		DrawW:      pf(1),
		LimitW:     pf(2),
		MinW:       pf(3),
		MaxW:       pf(4),
		DefaultW:   pf(5),
		MaxCoreMHz: pi(6),
		MaxMemMHz:  pi(7),
		PState:     strings.TrimSpace(parts[8]),
	}
}

func SetPowerLimitW(watts int) error {
	cmd := exec.Command("nvidia-smi.exe", "-pl", strconv.Itoa(watts))
	cmd.SysProcAttr = process.HiddenSysProcAttr()
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("nvidia-smi -pl %d 失败（需管理员且 VBIOS 支持）: %s", watts, strings.TrimSpace(process.DecodeOutput(out)))
	}
	return nil
}

func LockCoreClock(minMHz, maxMHz int) error {
	if minMHz < 210 {
		minMHz = 210
	}
	if maxMHz < minMHz {
		maxMHz = minMHz
	}
	cmd := exec.Command("nvidia-smi.exe", "-lgc", fmt.Sprintf("%d,%d", minMHz, maxMHz))
	cmd.SysProcAttr = process.HiddenSysProcAttr()
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("锁定 GPU 核心频率失败（需管理员）: %s", strings.TrimSpace(process.DecodeOutput(out)))
	}
	return nil
}

func ResetCoreClock() error {
	cmd := exec.Command("nvidia-smi.exe", "-rgc")
	cmd.SysProcAttr = process.HiddenSysProcAttr()
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("重置 GPU 核心频率失败: %s", strings.TrimSpace(process.DecodeOutput(out)))
	}
	return nil
}

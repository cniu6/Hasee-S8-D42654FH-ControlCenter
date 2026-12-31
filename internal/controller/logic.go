package controller

import (
	"math"
	"time"
)

const (
	AppName = "ShenzhouFan"

	ECRegFan1        = byte(0x2C)
	ECRegFan2        = byte(0x2D)
	ECRegDuty1       = byte(0x2E)
	ECRegDuty2       = byte(0x2F)
	ECRegWinKey      = byte(0x50) // bit 0 = DWNK (1=locked)
	ECRegCPUTemp     = byte(0x58)
	ECRegPowerMode   = byte(0x95) // APMD (0=狂暴, 1=游戏, 2=办公)
	ECRegFan1RPMLow  = byte(0xB0)
	ECRegFan1RPMHigh = byte(0xB1)
	ECRegFan2RPMLow  = byte(0xB2)
	ECRegFan2RPMHigh = byte(0xB3)
	ECRegFanMax         = byte(0xC3) // bit 0 = FANM (verified P006B0 hardware Max-Fan Boost; always read-modify-write)
	ECRegMoboTempThresh = byte(0xD6) // DO NOT WRITE FOR BOOST: P006B0 compares TRTM (0x59) >= 0xD6 and triggers overheat SCI 0xF1
	ECReleaseValue      = byte(0xFF)

	// Verified P006B0 full-scale RPM factors (XRAM[0x04A7]=0x36=54, XRAM[0x04A8]=0x34=52).
	Fan1MaxRPM = 5400
	Fan2MaxRPM = 5200

	ControlModeCurve  = "curve"
	ControlModeTarget = "target"
	ControlModeManual = "manual"

	EngineDryRun = "dryrun"
	EnginePawnIO = "pawnio"
	EngineGMWMI  = "gmwmi"

	SensorAuto   = "auto"
	SensorGMWMI  = "gmwmi"
	SensorLHM    = "lhm"
	SensorPawnIO = "pawnio"

	SamplesPerCycle      = 6
	DefaultPollInterval  = time.Second
	HysteresisTemp       = 1.5
	PanicReleaseMargin   = 5.0
	HeartbeatInterval    = 10 * time.Second
	NoTempFailSafeCycles = 3
	HistoryMaxSamples    = 28800 // 8 hours @ 1 Hz

	MinCurvePoints     = 3
	MaxCurvePoints     = 12
	DefaultCurvePoints = 8
	CurveTempMin       = 30.0
	CurveTempMax       = 100.0
	CurveSpeedMin      = 0.0
	CurveSpeedMax      = 100.0

	DefaultStrategy = "weighted"
)

// Point is [temperatureC, speedPercent].
type Point [2]float64

func (p Point) Temp() float64  { return p[0] }
func (p Point) Speed() float64 { return p[1] }

type Strategy struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}

type Preset struct {
	Key      string  `json:"key"`
	Label    string  `json:"label"`
	Curve    []Point `json:"curve"`
	Strategy string  `json:"strategy"`
}

var DefaultCurve = []Point{{35, 22}, {45, 30}, {55, 40}, {63, 52}, {70, 64}, {77, 78}, {84, 90}, {90, 100}}

var Strategies = []Strategy{
	{Key: "weighted", Label: "加权 (70% CPU + 30% GPU)"},
	{Key: "max", Label: "取最大 max(CPU, GPU)"},
	{Key: "cpu", Label: "仅 CPU"},
	{Key: "gpu", Label: "仅 GPU"},
}

var BuiltinPresets = []Preset{
	{Key: "silent", Label: "静音曲线", Curve: []Point{{35, 10}, {45, 18}, {55, 25}, {63, 34}, {70, 44}, {77, 56}, {84, 72}, {90, 88}}, Strategy: "weighted"},
	{Key: "balanced", Label: "均衡曲线", Curve: []Point{{35, 22}, {45, 30}, {55, 40}, {63, 52}, {70, 64}, {77, 78}, {84, 90}, {90, 100}}, Strategy: "weighted"},
	{Key: "performance", Label: "激进曲线", Curve: []Point{{35, 32}, {45, 44}, {55, 56}, {63, 68}, {70, 80}, {75, 90}, {80, 96}, {85, 100}}, Strategy: "max"},
	{Key: "fine10", Label: "10 节点精细", Curve: []Point{{35, 18}, {42, 24}, {48, 30}, {54, 38}, {60, 48}, {66, 58}, {72, 70}, {78, 82}, {84, 92}, {90, 100}}, Strategy: "weighted"},
	{Key: "ultra12", Label: "12 节点极细", Curve: []Point{{35, 16}, {40, 20}, {45, 25}, {50, 31}, {55, 38}, {60, 46}, {65, 55}, {70, 64}, {75, 74}, {80, 84}, {85, 93}, {90, 100}}, Strategy: "weighted"},
}

type TargetConfig struct {
	Temp       float64 `json:"temp"`
	Hysteresis float64 `json:"hysteresis"`
	KP         float64 `json:"kp"`
	Bias       int     `json:"bias"`
	Min        int     `json:"min"`
	Max        int     `json:"max"`
	UpStep     int     `json:"up_step"`
	DownStep   int     `json:"down_step"`
}

func DefaultTargetConfig() TargetConfig {
	return TargetConfig{Temp: 66, Hysteresis: 4, KP: 5, Bias: 55, Min: 45, Max: 100, UpStep: 30, DownStep: 10}
}

func NormalizeTargetConfig(t TargetConfig) TargetConfig {
	if t == (TargetConfig{}) {
		return DefaultTargetConfig()
	}
	if t.Temp == 0 {
		t.Temp = 66
	}
	t.Temp = clampF(t.Temp, 40, 95)
	if t.Hysteresis == 0 {
		t.Hysteresis = 4
	}
	t.Hysteresis = clampF(t.Hysteresis, 1, 10)
	if t.KP == 0 {
		t.KP = 5
	}
	t.KP = clampF(t.KP, 1, 20)
	t.Bias = clampI(t.Bias, 0, 100)
	t.Min = clampI(t.Min, 0, 100)
	if t.Max <= 0 {
		t.Max = 100
	}
	t.Max = clampI(t.Max, t.Min, 100)
	if t.UpStep <= 0 {
		t.UpStep = 30
	}
	if t.DownStep <= 0 {
		t.DownStep = 10
	}
	t.UpStep = clampI(t.UpStep, 1, 100)
	t.DownStep = clampI(t.DownStep, 1, 100)
	return t
}

func TargetControlStep(current int, temp float64, cfg TargetConfig, applied bool) int {
	if !applied {
		current = cfg.Bias
	}
	if math.Abs(temp-cfg.Temp) <= cfg.Hysteresis {
		return clampI(current, 0, 100)
	}
	desired := clampI(int(math.Round(float64(cfg.Bias)+cfg.KP*(temp-cfg.Temp))), cfg.Min, cfg.Max)
	if desired > current && desired-current > cfg.UpStep {
		desired = current + cfg.UpStep
	} else if desired < current && current-desired > cfg.DownStep {
		desired = current - cfg.DownStep
	}
	return clampI(desired, 0, 100)
}

func ValidStrategy(s string) bool {
	for _, st := range Strategies {
		if st.Key == s {
			return true
		}
	}
	return false
}

func CombineTemps(strategy string, cpu, gpu *float64) *float64 {
	switch strategy {
	case "cpu":
		return copyF(cpu)
	case "gpu":
		return copyF(gpu)
	case "max":
		if cpu == nil {
			return copyF(gpu)
		}
		if gpu == nil {
			return copyF(cpu)
		}
		v := math.Max(*cpu, *gpu)
		return &v
	default: // weighted
		if cpu == nil {
			return copyF(gpu)
		}
		if gpu == nil {
			return copyF(cpu)
		}
		v := 0.7*(*cpu) + 0.3*(*gpu)
		return &v
	}
}

func InterpolateCurve(curve []Point, temp float64) float64 {
	if len(curve) == 0 {
		return 50
	}
	if temp <= curve[0].Temp() {
		return curve[0].Speed()
	}
	last := curve[len(curve)-1]
	if temp >= last.Temp() {
		return last.Speed()
	}
	for i := 1; i < len(curve); i++ {
		p0, p1 := curve[i-1], curve[i]
		if temp <= p1.Temp() {
			dt := p1.Temp() - p0.Temp()
			if dt <= 0 {
				return p1.Speed()
			}
			return p0.Speed() + (temp-p0.Temp())/dt*(p1.Speed()-p0.Speed())
		}
	}
	return last.Speed()
}

func ClampSpeed(v float64) int {
	return clampI(int(math.Round(v)), 0, 100)
}

func clampF(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func clampI(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func copyF(p *float64) *float64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

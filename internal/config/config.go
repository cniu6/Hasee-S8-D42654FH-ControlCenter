package config

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"shenzhou_fan/internal/controller"
)

const (
	MaxPresets     = 24
	MaxPresetLabel = 40
)

type PresetConfig struct {
	Label    string             `json:"label"`
	Curve    []controller.Point `json:"curve"`
	Strategy string             `json:"strategy"`
}

type Config struct {
	Curve             []controller.Point      `json:"curve"`
	Strategy          string                  `json:"strategy"`
	ControlMode       string                  `json:"control_mode"`
	Target            controller.TargetConfig `json:"target"`
	ManualSpeed       int                     `json:"manual_speed"`
	WriteEngine       string                  `json:"write_engine"`     // pawnio | dryrun
	SensorEngine      string                  `json:"sensor_engine"`    // auto | gmwmi | lhm | pawnio
	BoostAtMax        bool                    `json:"boost_at_max"`     // auto-engage EC[0xC3].b0 (FANM) Max-Fan when target >= 95% (or cap when BoostMaxSpeed < 100)
	BoostMaxSpeed     int                     `json:"boost_max_speed"`  // 60..100, default 100 (100=hardware FANM, <100=quiet capped EC[0x2C/0x2D])
	TurboLinkBoost    bool                    `json:"turbo_link_boost"` // engage Max-Fan when switching to 狂暴 mode
	BoostAutoOff      string                  `json:"boost_auto_off"`   // off | 3m | 5m | 10m | temp50 | temp55
	DiskLogMode       string                  `json:"disk_log_mode"`    // off | events | verbose (default events)
	PanicCPUTemp      float64                 `json:"panic_cpu_temp"`
	PanicGPUTemp      float64                 `json:"panic_gpu_temp"`
	LinkPowerPlan     bool                    `json:"link_power_plan"`
	PowerMode         int                     `json:"power_mode"` // 0=HighPerf, 1=Gaming, 2=Office
	Theme             string                  `json:"theme"`              // dark | light
	WindowBackdrop    string                  `json:"window_backdrop"`    // acrylic | mica | tabbed | solid
	WindowOpacityPct  int                     `json:"window_opacity_pct"` // 60..100, default 88
	UIScalePct        int                     `json:"ui_scale_pct"`       // 10..250, default 110
	HistoryMinutes    int                     `json:"history_minutes"`
	AutoElevate       bool                    `json:"auto_elevate"`      // default true: always elevate via UAC
	MinimizeToTray    bool                    `json:"minimize_to_tray"`
	RefreshIntervalMS int                     `json:"refresh_interval_ms"` // UI + OS telemetry refresh interval (default 2000ms)
	PollIntervalMS    int                     `json:"poll_interval_ms"`
	SamplesPerCycle   int                     `json:"samples_per_cycle"`
	HeartbeatSec      int                     `json:"heartbeat_sec"`
	HysteresisTemp    float64                 `json:"hysteresis_temp"`
	ProcessPriority   string                  `json:"process_priority"`  // normal | above_normal | high
	MemLimitMB        int                     `json:"mem_limit_mb"`      // Go soft memory limit
	AutoTrimMinutes   int                     `json:"auto_trim_minutes"` // 0=off
	ShowHUD           bool                    `json:"show_hud"`
	ActivePreset      string                  `json:"active_preset"`
	Presets           map[string]PresetConfig `json:"presets"`
}

func Default() Config {
	return Config{
		Curve:           cloneCurve(controller.DefaultCurve),
		Strategy:        controller.DefaultStrategy,
		ControlMode:     controller.ControlModeCurve,
		Target:          controller.DefaultTargetConfig(),
		ManualSpeed:     50,
		WriteEngine:     controller.EnginePawnIO,
		SensorEngine:    controller.SensorAuto,
		BoostAtMax:      true,
		BoostMaxSpeed:   100,
		TurboLinkBoost:  false,
		BoostAutoOff:    "5m",
		DiskLogMode:     "events",
		PanicCPUTemp:    92,
		PanicGPUTemp:    87,
		LinkPowerPlan:   true,
		PowerMode:       1,
		Theme:           "dark",
		WindowBackdrop:   "acrylic",
		WindowOpacityPct: 88,
		UIScalePct:       110,
		HistoryMinutes:   5,
		AutoElevate:     true,
		MinimizeToTray:    true,
		RefreshIntervalMS: 2000,
		PollIntervalMS:    2000,
		SamplesPerCycle:   3,
		HeartbeatSec:    10,
		HysteresisTemp:  1.5,
		ProcessPriority: "above_normal",
		MemLimitMB:      64,
		AutoTrimMinutes: 5,
		ShowHUD:         false,
		ActivePreset:    "balanced",
		Presets:         defaultPresets(),
	}
}

func Load(path string) (Config, []string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Default(), nil
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		bak := fmt.Sprintf("%s.corrupted.%d", path, time.Now().Unix())
		_ = os.WriteFile(bak, data, 0o644)
		return Default(), []string{bak}
	}
	return Normalize(cfg), nil
}

// Save writes atomically via a unique temp file to avoid multi-process collisions.
func Save(path string, cfg Config) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(Normalize(cfg), "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "config-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	_ = tmp.Close()
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

func Normalize(c Config) Config {
	def := Default()
	c.Curve = normalizeCurve(c.Curve)
	if !controller.ValidStrategy(c.Strategy) {
		c.Strategy = controller.DefaultStrategy
	}
	switch c.ControlMode {
	case controller.ControlModeCurve, controller.ControlModeTarget, controller.ControlModeManual:
	default:
		c.ControlMode = controller.ControlModeCurve
	}
	c.Target = controller.NormalizeTargetConfig(c.Target)
	if c.ManualSpeed < 0 {
		c.ManualSpeed = 0
	} else if c.ManualSpeed > 100 {
		c.ManualSpeed = 100
	}
	switch c.WriteEngine {
	case controller.EngineDryRun, controller.EnginePawnIO:
	case controller.EngineGMWMI:
		// 0xFB00/0x0205 is a no-op on SQ111 DSDT; migrate cleanly to PawnIO.
		c.WriteEngine = controller.EnginePawnIO
	default:
		c.WriteEngine = controller.EnginePawnIO
	}
	switch c.SensorEngine {
	case controller.SensorAuto, controller.SensorGMWMI, controller.SensorLHM, controller.SensorPawnIO:
	default:
		c.SensorEngine = controller.SensorAuto
	}
	if c.BoostMaxSpeed == 0 {
		c.BoostMaxSpeed = 100
	} else if c.BoostMaxSpeed < 60 {
		c.BoostMaxSpeed = 60
	} else if c.BoostMaxSpeed > 100 {
		c.BoostMaxSpeed = 100
	}
	switch c.BoostAutoOff {
	case "off", "3m", "5m", "10m", "temp50", "temp55":
	default:
		c.BoostAutoOff = "5m"
	}
	switch c.DiskLogMode {
	case "off", "events", "verbose":
	default:
		c.DiskLogMode = "events"
	}
	if c.PanicCPUTemp < 80 || c.PanicCPUTemp > 98 {
		c.PanicCPUTemp = 92
	}
	if c.PanicGPUTemp < 75 || c.PanicGPUTemp > 92 {
		c.PanicGPUTemp = 87
	}
	if c.PowerMode < 0 || c.PowerMode > 2 {
		c.PowerMode = 1
	}
	if c.Theme != "light" {
		c.Theme = "dark"
	}
	switch c.WindowBackdrop {
	case "acrylic", "mica", "tabbed", "solid":
	default:
		c.WindowBackdrop = "acrylic"
	}
	if c.WindowOpacityPct == 0 {
		c.WindowOpacityPct = 88
	} else if c.WindowOpacityPct < 60 {
		c.WindowOpacityPct = 60
	} else if c.WindowOpacityPct > 100 {
		c.WindowOpacityPct = 100
	}
	if c.UIScalePct == 0 {
		c.UIScalePct = 110
	} else if c.UIScalePct < 10 {
		c.UIScalePct = 10
	} else if c.UIScalePct > 250 {
		c.UIScalePct = 250
	}
	if c.HistoryMinutes < 1 {
		c.HistoryMinutes = 5
	} else if c.HistoryMinutes > 480 {
		c.HistoryMinutes = 480
	}
	if c.RefreshIntervalMS < 500 || c.RefreshIntervalMS > 10000 {
		c.RefreshIntervalMS = 2000
	}
	if c.PollIntervalMS < 250 || c.PollIntervalMS > 5000 {
		c.PollIntervalMS = 2000
	}
	if c.SamplesPerCycle < 1 || c.SamplesPerCycle > 12 {
		c.SamplesPerCycle = 6
	}
	if c.HeartbeatSec < 5 || c.HeartbeatSec > 60 {
		c.HeartbeatSec = 10
	}
	if c.HysteresisTemp < 0.5 || c.HysteresisTemp > 5.0 {
		c.HysteresisTemp = 1.5
	}
	switch c.ProcessPriority {
	case "normal", "above_normal", "high":
	default:
		c.ProcessPriority = "above_normal"
	}
	if c.MemLimitMB < 16 || c.MemLimitMB > 512 {
		c.MemLimitMB = 64
	}
	if c.AutoTrimMinutes < 0 || c.AutoTrimMinutes > 120 {
		c.AutoTrimMinutes = 5
	}
	c.Presets = normalizePresets(c.Presets)
	if _, ok := c.Presets[c.ActivePreset]; !ok {
		c.ActivePreset = def.ActivePreset
	}
	return c
}

func (c Config) Clone() Config {
	out := c
	out.Curve = cloneCurve(c.Curve)
	out.Presets = make(map[string]PresetConfig, len(c.Presets))
	for k, v := range c.Presets {
		out.Presets[k] = PresetConfig{Label: v.Label, Curve: cloneCurve(v.Curve), Strategy: v.Strategy}
	}
	return out
}

func ApplyPreset(c *Config, key string) bool {
	p, ok := c.Presets[key]
	if !ok {
		return false
	}
	c.ActivePreset = key
	c.Curve = cloneCurve(p.Curve)
	c.Strategy = p.Strategy
	c.ControlMode = controller.ControlModeCurve
	return true
}

func SavePreset(c *Config, key string) bool {
	p, ok := c.Presets[key]
	if !ok {
		return false
	}
	c.Presets[key] = PresetConfig{Label: p.Label, Curve: cloneCurve(c.Curve), Strategy: c.Strategy}
	c.ActivePreset = key
	return true
}

func AddPreset(c *Config, label string) (string, bool) {
	if len(c.Presets) >= MaxPresets {
		return "", false
	}
	label = sanitizeLabel(label)
	if label == "" {
		label = "自定义方案"
	}
	key := ""
	for i := 1; i < 1000; i++ {
		cand := fmt.Sprintf("custom%d", i)
		if _, ok := c.Presets[cand]; !ok {
			key = cand
			break
		}
	}
	if key == "" {
		return "", false
	}
	c.Presets[key] = PresetConfig{Label: label, Curve: cloneCurve(c.Curve), Strategy: c.Strategy}
	c.ActivePreset = key
	return key, true
}

func IsBuiltin(key string) bool {
	for _, p := range controller.BuiltinPresets {
		if p.Key == key {
			return true
		}
	}
	return false
}

func RestorePreset(c *Config, key string) bool {
	for _, p := range controller.BuiltinPresets {
		if p.Key == key {
			c.Presets[key] = PresetConfig{Label: p.Label, Curve: cloneCurve(p.Curve), Strategy: p.Strategy}
			if c.ActivePreset == key {
				c.Curve = cloneCurve(p.Curve)
				c.Strategy = p.Strategy
				c.ControlMode = controller.ControlModeCurve
			}
			return true
		}
	}
	return false
}

func DeletePreset(c *Config, key string) bool {
	if IsBuiltin(key) {
		return false
	}
	if _, ok := c.Presets[key]; !ok {
		return false
	}
	delete(c.Presets, key)
	if c.ActivePreset == key {
		ApplyPreset(c, "balanced")
	}
	return true
}

func sanitizeLabel(s string) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) > MaxPresetLabel {
		r = r[:MaxPresetLabel]
	}
	return string(r)
}

func defaultPresets() map[string]PresetConfig {
	m := make(map[string]PresetConfig, len(controller.BuiltinPresets))
	for _, p := range controller.BuiltinPresets {
		m[p.Key] = PresetConfig{Label: p.Label, Curve: cloneCurve(p.Curve), Strategy: p.Strategy}
	}
	return m
}

func normalizePresets(raw map[string]PresetConfig) map[string]PresetConfig {
	out := defaultPresets()
	for k, v := range raw {
		if k == "" {
			continue
		}
		strat := v.Strategy
		if !controller.ValidStrategy(strat) {
			strat = controller.DefaultStrategy
		}
		label := sanitizeLabel(v.Label)
		if label == "" {
			label = k
		}
		// Migrate legacy built-in labels so they never clash with hardware APMD modes.
		switch k {
		case "silent":
			if label == "静音" {
				label = "静音曲线"
			}
		case "balanced":
			if label == "平衡" {
				label = "均衡曲线"
			}
		case "performance":
			if label == "性能" {
				label = "激进曲线"
			}
		}
		out[k] = PresetConfig{Label: label, Curve: normalizeCurve(v.Curve), Strategy: strat}
	}
	return out
}

func normalizeCurve(raw []controller.Point) []controller.Point {
	if len(raw) < controller.MinCurvePoints || len(raw) > controller.MaxCurvePoints {
		return cloneCurve(controller.DefaultCurve)
	}
	pts := make([]controller.Point, 0, len(raw))
	for _, p := range raw {
		if math.IsNaN(p[0]) || math.IsInf(p[0], 0) || math.IsNaN(p[1]) || math.IsInf(p[1], 0) {
			return cloneCurve(controller.DefaultCurve)
		}
		t := math.Round(math.Max(controller.CurveTempMin, math.Min(controller.CurveTempMax, p[0]))*10) / 10
		s := math.Round(math.Max(controller.CurveSpeedMin, math.Min(controller.CurveSpeedMax, p[1]))*10) / 10
		pts = append(pts, controller.Point{t, s})
	}
	sort.Slice(pts, func(i, j int) bool { return pts[i][0] < pts[j][0] })
	for i := 1; i < len(pts); i++ {
		if pts[i][0] <= pts[i-1][0] {
			pts[i][0] = math.Min(controller.CurveTempMax, pts[i-1][0]+1)
		}
	}
	// Back-propagate if clamping at CurveTempMax caused trailing nodes to collide.
	for i := len(pts) - 2; i >= 0; i-- {
		if pts[i][0] >= pts[i+1][0] {
			pts[i][0] = math.Max(controller.CurveTempMin, pts[i+1][0]-1)
		}
	}
	return pts
}

func cloneCurve(c []controller.Point) []controller.Point {
	out := make([]controller.Point, len(c))
	copy(out, c)
	return out
}

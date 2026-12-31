package controller

import (
	"context"
	"log"
	"math"
	"sync"
	"sync/atomic"
	"time"
)

// SensorSnapshot is fed into the controller on each tick.
type SensorSnapshot struct {
	CPU    *float64
	GPU    *float64
	CPURPM *uint16
	GPURPM *uint16
	SysRPM *uint16
	Duty1  *uint8
	Duty2  *uint8
}

// HistorySample records one timestamped point for trend charts.
type HistorySample struct {
	Time       time.Time
	CPU        *float64
	GPU        *float64
	TargetTemp *float64
	Speed      int
	CPURPM     *uint16
	GPURPM     *uint16
}

// Latest is the thread-safe UI snapshot of controller status.
type Latest struct {
	CPU         *float64
	GPU         *float64
	TargetTemp  *float64
	Speed       int
	CPURPM      *uint16
	GPURPM      *uint16
	SysRPM      *uint16
	Duty1       *uint8
	Duty2       *uint8
	Mode        string
	Engine      string
	BoostActive bool
	SafetyHold  bool
	FailSafe    bool
	WriteOK     bool
	WriteCount  uint64
	LastECWrite time.Time
	UpdatedAt   time.Time
}

type FanBackend interface {
	Name() string
	WriteCaps(ctx context.Context, fan1, fan2 byte) (ok1, ok2 bool)
	Release(ctx context.Context) (ok1, ok2 bool)
}

// BoostBackend is an optional extension implemented by backends that support
// hardware Max-Fan Boost (EC[0xC3].b0 FANM on SQ111/P006B0).
type BoostBackend interface {
	SetBoost(ctx context.Context, on bool) bool
}

type Settings struct {
	Curve           []Point
	Strategy        string
	ControlMode     string
	Target          TargetConfig
	ManualSpeed     int
	BoostAtMax      bool
	BoostMaxSpeed   int // 60..100 (100=hardware FANM, <100=capped closed-loop WriteCaps)
	ManualBoost     bool
	RoutineLog      func(format string, v ...any)
	PanicCPU        float64
	PanicGPU        float64
	PollInterval    time.Duration
	SamplesPerCycle int
	Heartbeat       time.Duration
	Hysteresis      float64
}

// Controller drives the closed-loop fan controller with hysteresis, heartbeat,
// panic release, no-temp fail-safe, and independent dual-fan write/release tracking.
type Controller struct {
	readSensors func() SensorSnapshot
	logger      *log.Logger

	mu          sync.RWMutex
	settings    Settings
	version     uint64
	backend     FanBackend
	latest      Latest
	history     []HistorySample
	onAlert     func(msg string)
	writeMu     sync.Mutex
	nudge       chan struct{}
	ctx         context.Context
	cancel      context.CancelFunc
	done        chan struct{}
	fan1Applied bool
	fan2Applied bool
	boostActive bool
	writeCount  atomic.Uint64
}

func New(readSensors func() SensorSnapshot, backend FanBackend, settings Settings, logger *log.Logger) *Controller {
	if logger == nil {
		logger = log.Default()
	}
	if settings.PollInterval <= 0 {
		settings.PollInterval = DefaultPollInterval
	}
	if settings.SamplesPerCycle <= 0 {
		settings.SamplesPerCycle = SamplesPerCycle
	}
	if settings.Heartbeat <= 0 {
		settings.Heartbeat = HeartbeatInterval
	}
	if settings.Hysteresis <= 0 {
		settings.Hysteresis = HysteresisTemp
	}
	if settings.PanicCPU <= 0 {
		settings.PanicCPU = 92
	}
	if settings.PanicGPU <= 0 {
		settings.PanicGPU = 87
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Controller{
		readSensors: readSensors,
		backend:     backend,
		settings:    settings,
		logger:      logger,
		history:     make([]HistorySample, 0, 600),
		nudge:       make(chan struct{}, 1),
		ctx:         ctx,
		cancel:      cancel,
		done:        make(chan struct{}),
	}
}

func (c *Controller) SetAlertHandler(fn func(msg string)) {
	c.mu.Lock()
	c.onAlert = fn
	c.mu.Unlock()
}

func (c *Controller) SetBackend(b FanBackend) {
	c.writeMu.Lock()
	old := c.backend
	if old != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		if bb, ok := old.(BoostBackend); ok && c.boostActive {
			bb.SetBoost(ctx, false)
		}
		old.Release(ctx)
		cancel()
	}
	c.backend = b
	c.fan1Applied = false
	c.fan2Applied = false
	c.boostActive = false
	c.writeMu.Unlock()
	c.mu.Lock()
	c.version++
	c.mu.Unlock()
	c.kick()
}

func (c *Controller) UpdateSettings(s Settings) {
	if s.PollInterval <= 0 {
		s.PollInterval = DefaultPollInterval
	}
	if s.SamplesPerCycle <= 0 {
		s.SamplesPerCycle = SamplesPerCycle
	}
	if s.Heartbeat <= 0 {
		s.Heartbeat = HeartbeatInterval
	}
	if s.Hysteresis <= 0 {
		s.Hysteresis = HysteresisTemp
	}
	s.Curve = append([]Point(nil), s.Curve...)
	c.mu.Lock()
	c.settings = s
	c.version++
	c.mu.Unlock()
	c.kick()
}

func (c *Controller) kick() {
	select {
	case c.nudge <- struct{}{}:
	default:
	}
}

func (c *Controller) Start() { go c.run() }

func (c *Controller) Stop() {
	c.cancel()
	select {
	case <-c.done:
	case <-time.After(2 * time.Second):
	}
	c.ReleaseNow("退出控制器，释放风扇至 BIOS 自动曲线")
}

func (c *Controller) ReleaseNow(reason string) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.backend == nil {
		return
	}
	c.logger.Print(reason)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if bb, ok := c.backend.(BoostBackend); ok {
		_ = bb.SetBoost(ctx, false)
	}
	ok1, ok2 := c.backend.Release(ctx)
	c.fan1Applied = !ok1 && c.fan1Applied
	c.fan2Applied = !ok2 && c.fan2Applied
	c.boostActive = false
	if !ok1 || !ok2 {
		c.logger.Printf("释放风扇部分失败: fan1=%t fan2=%t", ok1, ok2)
	}
}

func (c *Controller) Latest() Latest {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.latest
}

func (c *Controller) HistorySince(d time.Duration) []HistorySample {
	cutoff := time.Now().Add(-d)
	c.mu.RLock()
	defer c.mu.RUnlock()
	start := 0
	for start < len(c.history) && c.history[start].Time.Before(cutoff) {
		start++
	}
	out := make([]HistorySample, len(c.history)-start)
	copy(out, c.history[start:])
	return out
}

// LatestAndHistory returns the latest reading and the history window under one
// read lock so KPI cards, sidebar, and trend chart legend never drift out of sync.
func (c *Controller) LatestAndHistory(d time.Duration) (Latest, []HistorySample) {
	cutoff := time.Now().Add(-d)
	c.mu.RLock()
	defer c.mu.RUnlock()
	start := 0
	for start < len(c.history) && c.history[start].Time.Before(cutoff) {
		start++
	}
	out := make([]HistorySample, len(c.history)-start)
	copy(out, c.history[start:])
	return c.latest, out
}

func (c *Controller) snapshotSettings() (Settings, uint64) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	s := c.settings
	s.Curve = append([]Point(nil), c.settings.Curve...)
	return s, c.version
}

func (c *Controller) emitAlert(msg string) {
	c.mu.RLock()
	fn := c.onAlert
	c.mu.RUnlock()
	if fn != nil {
		fn(msg)
	}
}

func (c *Controller) backendName() string {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.backend == nil {
		return "none"
	}
	return c.backend.Name()
}

func (c *Controller) record(snap SensorSnapshot, targetTemp *float64, speed int, mode string, boost, safety, failsafe, writeOK bool, lastWrite time.Time) {
	now := time.Now()
	c.mu.Lock()
	c.latest = Latest{
		CPU:         copyF(snap.CPU),
		GPU:         copyF(snap.GPU),
		TargetTemp:  copyF(targetTemp),
		Speed:       speed,
		CPURPM:      snap.CPURPM,
		GPURPM:      snap.GPURPM,
		SysRPM:      snap.SysRPM,
		Duty1:       snap.Duty1,
		Duty2:       snap.Duty2,
		Mode:        mode,
		Engine:      c.latest.Engine,
		BoostActive: boost,
		SafetyHold:  safety,
		FailSafe:    failsafe,
		WriteOK:     writeOK,
		WriteCount:  c.writeCount.Load(),
		LastECWrite: lastWrite,
		UpdatedAt:   now,
	}
	c.history = append(c.history, HistorySample{
		Time:       now,
		CPU:        copyF(snap.CPU),
		GPU:        copyF(snap.GPU),
		TargetTemp: copyF(targetTemp),
		Speed:      speed,
		CPURPM:     snap.CPURPM,
		GPURPM:     snap.GPURPM,
	})
	if len(c.history) > HistoryMaxSamples {
		excess := len(c.history) - HistoryMaxSamples
		copy(c.history, c.history[excess:])
		c.history = c.history[:HistoryMaxSamples]
	}
	c.mu.Unlock()
}

func (c *Controller) run() {
	defer close(c.done)
	currentSpeed := 50
	applied := false
	lastWrite := time.Time{}
	var lastCommittedTemp *float64
	var lastAppliedVersion uint64
	noTempCycles := 0
	failsafe := false
	safetyHold := false
	boostEngaged := false
	writeOK := true

	timer := time.NewTimer(time.Second)
	defer timer.Stop()

	for {
		st, ver := c.snapshotSettings()
		engName := c.backendName()
		c.mu.Lock()
		c.latest.Engine = engName
		c.mu.Unlock()

		samplesPer := st.SamplesPerCycle
		if samplesPer <= 0 {
			samplesPer = SamplesPerCycle
		}
		cycleTemps := make([]float64, 0, samplesPer)
		maxCPU, maxGPU := -1.0, -1.0
		interrupted := false
		mode := modeLabel(st, boostEngaged, safetyHold, failsafe)

		for i := 0; i < samplesPer; i++ {
			select {
			case <-c.ctx.Done():
				return
			default:
			}
			snap := c.readSensors()
			if snap.CPU != nil && *snap.CPU > maxCPU {
				maxCPU = *snap.CPU
			}
			if snap.GPU != nil && *snap.GPU > maxGPU {
				maxGPU = *snap.GPU
			}
			tt := CombineTemps(st.Strategy, snap.CPU, snap.GPU)
			if tt != nil {
				cycleTemps = append(cycleTemps, *tt)
			}
			c.record(snap, tt, currentSpeed, mode, boostEngaged, safetyHold, failsafe, writeOK, lastWrite)

			timer.Reset(st.PollInterval)
			select {
			case <-timer.C:
			case <-c.nudge:
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				interrupted = true
				i = samplesPer
			case <-c.ctx.Done():
				return
			}
		}

		st, ver = c.snapshotSettings()
		panicNow := st.ControlMode != ControlModeManual && (maxCPU >= st.PanicCPU || maxGPU >= st.PanicGPU)
		if panicNow {
			if !safetyHold {
				c.logger.Printf("高温硬保护触发 CPU=%.1f GPU=%.1f -> 释放 0xFF", maxCPU, maxGPU)
				c.emitAlert("高温保护已触发，交还 EC 原厂曲线")
			}
			safetyHold = true
		}

		var avgTemp *float64
		target := currentSpeed
		skipWrite := false

		if safetyHold {
			released := maxCPU < st.PanicCPU-PanicReleaseMargin && maxGPU < st.PanicGPU-PanicReleaseMargin
			if panicNow || !released {
				target = int(ECReleaseValue)
				lastCommittedTemp = nil
				mode = "safety"
			} else {
				safetyHold = false
				c.logger.Printf("高温保护解除 CPU=%.1f GPU=%.1f", maxCPU, maxGPU)
				if currentSpeed > 100 {
					currentSpeed = 100
				}
			}
		}

		if !safetyHold {
			switch {
			case st.ControlMode == ControlModeManual:
				target = st.ManualSpeed
				lastCommittedTemp = nil
				noTempCycles = 0
				failsafe = false
				mode = "manual"
			case st.ControlMode == ControlModeTarget && len(cycleTemps) > 0:
				noTempCycles = 0
				failsafe = false
				ct := math.Max(maxCPU, maxGPU)
				if ct < 0 {
					ct = avg(cycleTemps)
				}
				avgTemp = &ct
				target = TargetControlStep(currentSpeed, ct, st.Target, applied)
				lastCommittedTemp = nil
				mode = "target"
			case len(cycleTemps) > 0:
				if failsafe {
					c.logger.Print("温度恢复，重新接管风扇控制")
				}
				noTempCycles = 0
				failsafe = false
				a := avg(cycleTemps)
				avgTemp = &a
				hyst := st.Hysteresis
				if hyst <= 0 {
					hyst = HysteresisTemp
				}
				hb := st.Heartbeat
				if hb <= 0 {
					hb = HeartbeatInterval
				}
				settled := lastCommittedTemp != nil && math.Abs(a-*lastCommittedTemp) < hyst && lastAppliedVersion == ver
				heartbeatDue := lastWrite.IsZero() || time.Since(lastWrite) >= hb
				if settled && !heartbeatDue {
					skipWrite = true
				}
				target = ClampSpeed(InterpolateCurve(st.Curve, a))
				mode = "auto:" + st.Strategy
			default:
				if !interrupted {
					noTempCycles++
					if noTempCycles >= NoTempFailSafeCycles && !failsafe {
						failsafe = true
						if applied {
							c.ReleaseNow("连续无有效温度，自动释放风扇控制权交还 BIOS")
							applied = false
							lastWrite = time.Now()
						}
						c.emitAlert("温度传感器连续无数据，已交还固件控制")
					}
				}
				skipWrite = true
			}
		}

		hb2 := st.Heartbeat
		if hb2 <= 0 {
			hb2 = HeartbeatInterval
		}
		heartbeatDue := lastWrite.IsZero() || time.Since(lastWrite) >= hb2

		// Resolve boost speed cap (100 = native hardware FANM, 60..99 = quiet closed-loop WriteCaps).
		boostCap := st.BoostMaxSpeed
		if boostCap <= 0 || boostCap > 100 {
			boostCap = 100
		}
		routineLog := st.RoutineLog
		if routineLog == nil {
			routineLog = c.logger.Printf
		}

		// Quiet boost mode (<100%): use boostCap as a floor, always taking max(curve/target, boostCap).
		// When high temperature pushes the curve above boostCap (up to 100% / hardware FANM),
		// the higher cooling demand always wins.
		if !safetyHold && st.ManualBoost && boostCap < 100 {
			if failsafe || target < boostCap {
				target = boostCap
				mode = "boost"
			}
			skipWrite = false
		}

		// Real hardware Max-Fan Boost (EC[0xC3].b0 FANM on P006B0):
		// engaged for manual 100% boost, or when BoostAtMax allows high-temp curve to hit >=95% (90% hysteresis).
		wantBoost := !safetyHold && ((st.ManualBoost && boostCap >= 100) || (st.BoostAtMax && (!skipWrite || boostEngaged) && (target >= 95 || (boostEngaged && target >= 90))))

		if wantBoost {
			if !boostEngaged || lastAppliedVersion != ver || heartbeatDue {
				wasEngaged := boostEngaged
				c.writeMu.Lock()
				var okB, ok1, ok2 bool
				if c.backend != nil {
					if bb, ok := c.backend.(BoostBackend); ok {
						okB = bb.SetBoost(c.ctx, true)
					} else {
						okB = true
					}
					ok1, ok2 = c.backend.Release(c.ctx)
					c.fan1Applied = ok1
					c.fan2Applied = ok2
					if okB {
						c.boostActive = true
					}
				}
				c.writeMu.Unlock()
				if okB {
					boostEngaged = true
				}
				if okB && ok1 && ok2 {
					applied = true
					writeOK = true
					currentSpeed = 100
					mode = "boost"
					lastWrite = time.Now()
					lastAppliedVersion = ver
					if c.backendName() != EngineDryRun {
						c.writeCount.Add(1)
					}
					if !wasEngaged {
						routineLog("强冷满速已生效 engine=%s (EC[0xC3].b0 FANM=1 + 释放 0x2C/0x2D)", c.backendName())
					}
				} else {
					writeOK = false
					c.logger.Printf("强冷满速下发失败/部分失败 engine=%s boost=%t fan1=%t fan2=%t", c.backendName(), okB, ok1, ok2)
				}
			}
			continue
		}

		forceAfterBoost := false
		needClearBoost := boostEngaged || !applied || lastAppliedVersion != ver
		if needClearBoost {
			clearOK := true
			c.writeMu.Lock()
			if bb, ok := c.backend.(BoostBackend); ok {
				clearOK = bb.SetBoost(c.ctx, false)
			}
			if clearOK {
				c.boostActive = false
			}
			c.writeMu.Unlock()
			if clearOK {
				if boostEngaged {
					forceAfterBoost = true
					skipWrite = false
				}
				boostEngaged = false
			} else {
				writeOK = false
				c.logger.Printf("强冷关闭失败 engine=%s，将在下个周期重试", c.backendName())
			}
		}

		if !skipWrite && (forceAfterBoost || !applied || target != currentSpeed || heartbeatDue || lastAppliedVersion != ver) {
			c.writeMu.Lock()
			var ok1, ok2 bool
			if c.backend != nil {
				if target == int(ECReleaseValue) {
					if bb, ok := c.backend.(BoostBackend); ok {
						_ = bb.SetBoost(c.ctx, false)
					}
					ok1, ok2 = c.backend.Release(c.ctx)
					c.boostActive = false
				} else {
					ok1, ok2 = c.backend.WriteCaps(c.ctx, byte(target), byte(target))
				}
				c.fan1Applied = ok1
				c.fan2Applied = ok2
			}
			c.writeMu.Unlock()

			if ok1 && ok2 {
				prevApplied := applied
				prevSpeed := currentSpeed
				applied = true
				writeOK = true
				currentSpeed = target
				lastWrite = time.Now()
				lastAppliedVersion = ver
				if avgTemp != nil {
					v := *avgTemp
					lastCommittedTemp = &v
				}
				if c.backendName() != EngineDryRun {
					c.writeCount.Add(1)
				}
				// Suppress repetitive heartbeat logs when target speed did not change.
				if !prevApplied || target != prevSpeed || forceAfterBoost {
					routineLog("闭环目标转速提交成功 engine=%s mode=%s val=%d (0x%02X)", c.backendName(), mode, target, target)
				}
			} else {
				writeOK = false
				lastCommittedTemp = nil
				c.logger.Printf("风扇提交失败/部分失败 engine=%s fan1=%t fan2=%t val=%d", c.backendName(), ok1, ok2, target)
				c.emitAlert("风扇写入失败，请检查权限或后端")
			}
		}
	}
}

func modeLabel(st Settings, boost, safety, failsafe bool) string {
	if safety || failsafe {
		return "safety"
	}
	if boost || st.ManualBoost {
		return "boost"
	}
	if st.ControlMode == ControlModeManual {
		return "manual"
	}
	if st.ControlMode == ControlModeTarget {
		return "target"
	}
	return "auto:" + st.Strategy
}

func avg(vs []float64) float64 {
	var s float64
	for _, v := range vs {
		s += v
	}
	return s / float64(len(vs))
}

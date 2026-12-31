package controller

import (
	"context"
	"math"
	"sync"
	"testing"
	"time"
)

func TestInterpolateCurve(t *testing.T) {
	c := DefaultCurve
	if len(c) != DefaultCurvePoints {
		t.Fatalf("DefaultCurve len = %d, want %d", len(c), DefaultCurvePoints)
	}
	if got := InterpolateCurve(c, 30); got != 22 {
		t.Fatalf("below min: got %v want 22", got)
	}
	if got := InterpolateCurve(c, 99); got != 100 {
		t.Fatalf("above max: got %v want 100", got)
	}
	if got := InterpolateCurve(c, 40); math.Abs(got-26) > 0.01 {
		t.Fatalf("midpoint 40C: got %v want 26", got)
	}
	if got := InterpolateCurve(c, 50); math.Abs(got-35) > 0.01 {
		t.Fatalf("midpoint 50C: got %v want 35", got)
	}

	// 3-point minimum curve
	c3 := []Point{{40, 20}, {70, 60}, {90, 100}}
	if got := InterpolateCurve(c3, 55); math.Abs(got-40) > 0.01 {
		t.Fatalf("3-point midpoint: got %v want 40", got)
	}

	// 12-point maximum curve
	c12 := []Point{
		{30, 10}, {36, 15}, {42, 22}, {48, 28}, {54, 36}, {60, 44},
		{66, 54}, {72, 65}, {78, 76}, {84, 86}, {90, 94}, {96, 100},
	}
	if got := InterpolateCurve(c12, 63); math.Abs(got-49) > 0.01 {
		t.Fatalf("12-point midpoint: got %v want 49", got)
	}
}

func TestTargetControlStep(t *testing.T) {
	cfg := DefaultTargetConfig()
	// Inside deadband: stays at bias when not yet applied
	if got := TargetControlStep(0, 66, cfg, false); got != cfg.Bias {
		t.Fatalf("deadband init: got %d want %d", got, cfg.Bias)
	}
	// Hot jump capped by UpStep (+30)
	if got := TargetControlStep(45, 90, cfg, true); got != 75 {
		t.Fatalf("upstep clamp: got %d want 75", got)
	}
	// Cool drop capped by DownStep (-10)
	if got := TargetControlStep(80, 45, cfg, true); got != 70 {
		t.Fatalf("downstep clamp: got %d want 70", got)
	}
}

func TestCombineTemps(t *testing.T) {
	cpu, gpu := 80.0, 50.0
	if got := *CombineTemps("weighted", &cpu, &gpu); math.Abs(got-71) > 0.01 {
		t.Fatalf("weighted: got %v want 71", got)
	}
	if got := *CombineTemps("max", &cpu, &gpu); got != 80 {
		t.Fatalf("max: got %v want 80", got)
	}
	if got := *CombineTemps("gpu", &cpu, &gpu); got != 50 {
		t.Fatalf("gpu: got %v want 50", got)
	}
	if got := CombineTemps("cpu", nil, &gpu); got != nil {
		t.Fatalf("expected nil, got %v", *got)
	}
}

type partialBoostBackend struct {
	mu           sync.Mutex
	failRelease  bool
	boostCalls   []bool
	writeTargets []byte
}

func (b *partialBoostBackend) Name() string { return "mock" }
func (b *partialBoostBackend) WriteCaps(_ context.Context, f1, _ byte) (bool, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.writeTargets = append(b.writeTargets, f1)
	return true, true
}
func (b *partialBoostBackend) Release(_ context.Context) (bool, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.failRelease {
		return false, false
	}
	return true, true
}
func (b *partialBoostBackend) SetBoost(_ context.Context, on bool) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.boostCalls = append(b.boostCalls, on)
	return true
}

func TestControllerClearsBoostAfterPartialFailure(t *testing.T) {
	var mu sync.Mutex
	temp := 95.0
	read := func() SensorSnapshot {
		mu.Lock()
		v := temp
		mu.Unlock()
		return SensorSnapshot{CPU: &v}
	}
	be := &partialBoostBackend{failRelease: true}
	st := Settings{
		Curve:           []Point{{40, 30}, {50, 30}, {70, 60}, {80, 85}, {90, 100}},
		Strategy:        "cpu",
		ControlMode:     ControlModeCurve,
		BoostAtMax:      true,
		PanicCPU:        99,
		PanicGPU:        99,
		PollInterval:    10 * time.Millisecond,
		SamplesPerCycle: 1,
		Heartbeat:       10 * time.Second,
		Hysteresis:      1,
	}
	c := New(read, be, st, nil)
	c.Start()
	defer c.Stop()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		be.mu.Lock()
		hasOn := len(be.boostCalls) > 0 && be.boostCalls[0]
		be.mu.Unlock()
		if hasOn {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	be.mu.Lock()
	if len(be.boostCalls) == 0 || !be.boostCalls[0] {
		be.mu.Unlock()
		t.Fatalf("expected SetBoost(true) to be called at 95C")
	}
	be.failRelease = false
	be.mu.Unlock()

	mu.Lock()
	temp = 38.0
	mu.Unlock()
	c.UpdateSettings(st)

	sawOff := false
	saw30 := false
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		be.mu.Lock()
		for _, on := range be.boostCalls {
			if !on {
				sawOff = true
			}
		}
		for _, v := range be.writeTargets {
			if v == 30 {
				saw30 = true
			}
		}
		be.mu.Unlock()
		if sawOff && saw30 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !sawOff {
		t.Fatalf("expected SetBoost(false) to be called after partial boost failure")
	}
	if !saw30 {
		t.Fatalf("expected WriteCaps(30, 30) to be committed after clearing boost")
	}
}

func TestControllerCappedBoostTakesMaxWithCurve(t *testing.T) {
	var mu sync.Mutex
	temp := 45.0
	read := func() SensorSnapshot {
		mu.Lock()
		v := temp
		mu.Unlock()
		return SensorSnapshot{CPU: &v}
	}
	be := &partialBoostBackend{}
	st := Settings{
		Curve:           []Point{{40, 30}, {50, 30}, {70, 60}, {78, 90}, {90, 100}},
		Strategy:        "cpu",
		ControlMode:     ControlModeCurve,
		BoostAtMax:      true,
		BoostMaxSpeed:   80,
		ManualBoost:     true,
		PanicCPU:        95,
		PanicGPU:        95,
		PollInterval:    10 * time.Millisecond,
		SamplesPerCycle: 1,
		Heartbeat:       10 * time.Second,
		Hysteresis:      1,
	}
	c := New(read, be, st, nil)
	c.Start()
	defer c.Stop()

	waitFor := func(cond func() bool, msg string) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			be.mu.Lock()
			ok := cond()
			be.mu.Unlock()
			if ok {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		be.mu.Lock()
		defer be.mu.Unlock()
		t.Fatalf("%s (boostCalls=%+v writeTargets=%+v)", msg, be.boostCalls, be.writeTargets)
	}

	// Stage 1: 45°C -> curve 30%, boost floor 80% wins (WriteCaps(80,80), no FANM).
	waitFor(func() bool {
		for _, v := range be.writeTargets {
			if v == 80 {
				return true
			}
		}
		return false
	}, "expected WriteCaps(80, 80) at 45C")
	be.mu.Lock()
	for _, on := range be.boostCalls {
		if on {
			be.mu.Unlock()
			t.Fatalf("expected SetBoost(true) NOT called at 45C, got %+v", be.boostCalls)
		}
	}
	be.mu.Unlock()

	// Stage 2: 78°C -> curve 90% > boost floor 80%, curve wins (WriteCaps(90,90), no FANM).
	mu.Lock()
	temp = 78.0
	mu.Unlock()
	waitFor(func() bool {
		for _, v := range be.writeTargets {
			if v == 90 {
				return true
			}
		}
		return false
	}, "expected WriteCaps(90, 90) at 78C")
	be.mu.Lock()
	for _, on := range be.boostCalls {
		if on {
			be.mu.Unlock()
			t.Fatalf("expected SetBoost(true) NOT called at 78C, got %+v", be.boostCalls)
		}
	}
	be.mu.Unlock()

	// Stage 3: 90°C -> curve 100% >= 95% with BoostAtMax=true -> hardware FANM engages.
	mu.Lock()
	temp = 90.0
	mu.Unlock()
	waitFor(func() bool {
		for _, on := range be.boostCalls {
			if on {
				return true
			}
		}
		return false
	}, "expected SetBoost(true) at 90C when curve hits 100%")
}

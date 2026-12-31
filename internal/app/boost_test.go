package app

import (
	"testing"
	"time"

	"shenzhou_fan/internal/config"
)

func TestCheckBoostAutoOff(t *testing.T) {
	f := func(v float64) *float64 { return &v }

	if off, _ := checkBoostAutoOff("off", 30*time.Minute, f(40), f(35)); off {
		t.Fatalf("off rule must never auto-disable")
	}
	if off, _ := checkBoostAutoOff("3m", 2*time.Minute+59*time.Second, f(80), f(70)); off {
		t.Fatalf("3m rule triggered early")
	}
	if off, _ := checkBoostAutoOff("3m", 3*time.Minute, f(80), f(70)); !off {
		t.Fatalf("3m rule should trigger at 3m")
	}
	if off, _ := checkBoostAutoOff("5m", 5*time.Minute, f(80), f(70)); !off {
		t.Fatalf("5m rule should trigger at 5m")
	}
	if off, _ := checkBoostAutoOff("temp50", 20*time.Second, f(42), f(38)); off {
		t.Fatalf("temp50 must honor 30s minimum run guard")
	}
	if off, _ := checkBoostAutoOff("temp50", 40*time.Second, f(48), f(56)); off {
		t.Fatalf("temp50 must wait for GPU <= 50C too")
	}
	if off, _ := checkBoostAutoOff("temp50", 40*time.Second, f(48), f(42)); !off {
		t.Fatalf("temp50 should trigger when both <= 50C after 30s")
	}
}

func TestConfigBoostAutoOffNormalize(t *testing.T) {
	def := config.Default()
	if def.BoostAutoOff != "5m" {
		t.Fatalf("default BoostAutoOff = %q, want 5m", def.BoostAutoOff)
	}
	bad := def
	bad.BoostAutoOff = "invalid"
	if got := config.Normalize(bad).BoostAutoOff; got != "5m" {
		t.Fatalf("invalid BoostAutoOff normalized to %q, want 5m", got)
	}
	explicitOff := def
	explicitOff.BoostAutoOff = "off"
	if got := config.Normalize(explicitOff).BoostAutoOff; got != "off" {
		t.Fatalf("explicit off should persist, got %q", got)
	}
}

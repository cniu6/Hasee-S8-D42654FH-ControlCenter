package config

import "testing"

func TestDefaultAndNormalizeUIScaleAndOpacity(t *testing.T) {
	def := Default()
	if def.UIScalePct != 110 {
		t.Fatalf("default UIScalePct = %d, want 110", def.UIScalePct)
	}
	if def.WindowOpacityPct != 88 {
		t.Fatalf("default WindowOpacityPct = %d, want 88", def.WindowOpacityPct)
	}

	cases := []struct {
		name        string
		inScale     int
		wantScale   int
		inOpacity   int
		wantOpacity int
	}{
		{"zero uses defaults", 0, 110, 0, 88},
		{"below min clamps", 3, 10, 15, 60},
		{"min exact", 10, 10, 60, 60},
		{"mid valid", 125, 125, 92, 92},
		{"above max clamps", 400, 250, 150, 100},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := Default()
			c.UIScalePct = tc.inScale
			c.WindowOpacityPct = tc.inOpacity
			got := Normalize(c)
			if got.UIScalePct != tc.wantScale {
				t.Fatalf("UIScalePct = %d, want %d", got.UIScalePct, tc.wantScale)
			}
			if got.WindowOpacityPct != tc.wantOpacity {
				t.Fatalf("WindowOpacityPct = %d, want %d", got.WindowOpacityPct, tc.wantOpacity)
			}
		})
	}
}

func TestNormalizeBoostMaxSpeedAndDiskLogMode(t *testing.T) {
	def := Default()
	if def.BoostMaxSpeed != 100 || def.DiskLogMode != "events" {
		t.Fatalf("unexpected defaults: boost=%d log=%q", def.BoostMaxSpeed, def.DiskLogMode)
	}
	c := Default()
	c.BoostMaxSpeed = 20
	c.DiskLogMode = "invalid"
	got := Normalize(c)
	if got.BoostMaxSpeed != 60 || got.DiskLogMode != "events" {
		t.Fatalf("clamp/default failed: boost=%d log=%q", got.BoostMaxSpeed, got.DiskLogMode)
	}
	c.BoostMaxSpeed = 0
	c.DiskLogMode = "off"
	got = Normalize(c)
	if got.BoostMaxSpeed != 100 || got.DiskLogMode != "off" {
		t.Fatalf("zero/off failed: boost=%d log=%q", got.BoostMaxSpeed, got.DiskLogMode)
	}
	c.BoostMaxSpeed = 140
	got = Normalize(c)
	if got.BoostMaxSpeed != 100 {
		t.Fatalf("upper clamp failed: boost=%d", got.BoostMaxSpeed)
	}
}

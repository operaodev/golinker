package golinker

import "testing"

func TestAnalogCurvePresets(t *testing.T) {
	want := map[AnalogCurvePreset]AnalogCurve{
		AnalogCurvePresetDefault: AnalogCurveDefault,
		AnalogCurvePresetQuick:   AnalogCurveQuick,
		AnalogCurvePresetSlow:    AnalogCurveSlow,
		AnalogCurvePresetSmooth:  AnalogCurveSmooth,
		AnalogCurvePresetFine:    AnalogCurveFine,
	}
	for preset, expected := range want {
		curve, ok := preset.Preset()
		if !ok || curve != expected {
			t.Fatalf("preset %d = %v, %v; want %v, true", preset, curve, ok, expected)
		}
		if got := curve.PresetOf(); got != preset {
			t.Fatalf("curve %v reads as preset %d, want %d", curve, got, preset)
		}
	}
	if _, ok := AnalogCurvePresetCustom.Preset(); ok {
		t.Fatal("custom must not have fixed values")
	}
}

func TestAnalogCurvePointsStayOrdered(t *testing.T) {
	curve := AnalogCurveDefault.WithFirst(AnalogCurvePoint{X: 220, Y: 240})
	if want := (AnalogCurve{170, 170, 170, 170}); curve != want {
		t.Fatalf("first point = %v, want it clamped to %v", curve, want)
	}
	curve = AnalogCurveDefault.WithSecond(AnalogCurvePoint{X: 40, Y: 40})
	if want := (AnalogCurve{85, 85, 85, 85}); curve != want {
		t.Fatalf("second point = %v, want it clamped to %v", curve, want)
	}
	curve = AnalogCurveDefault.WithFirst(AnalogCurvePoint{X: 100, Y: 120})
	if want := (AnalogCurve{100, 120, 170, 170}); curve != want {
		t.Fatalf("first point = %v, want both axes moved to %v", curve, want)
	}
}

func TestNewAnalogCurveAllowsFreeFormPoints(t *testing.T) {
	first := AnalogCurvePoint{X: 40, Y: 20}
	second := AnalogCurvePoint{X: 200, Y: 230}
	want := AnalogCurve{40, 20, 200, 230}
	if got := NewAnalogCurve(first, second); got != want {
		t.Fatalf("curve = %v, want %v", got, want)
	}
	if got := NewAnalogCurve(second, first); got != want {
		t.Fatalf("reversed curve = %v, want %v", got, want)
	}
	if !want.Valid() {
		t.Fatal("a custom curve with x1 != y1 was rejected")
	}
}

func TestAnalogCurveValidRejectsRestJump(t *testing.T) {
	valid := []AnalogCurve{
		AnalogCurveDefault,
		AnalogCurveQuick,
		AnalogCurveSlow,
		AnalogCurveSmooth,
		AnalogCurveFine,
		{0, 0, 170, 170},
	}
	for _, curve := range valid {
		if !curve.Valid() {
			t.Fatalf("valid curve %v was rejected", curve)
		}
	}
	invalid := []AnalogCurve{
		{0, 85, 170, 255},
		{0, 128, 210, 255},
		{170, 85, 85, 170},
		{85, 170, 170, 85},
	}
	for _, curve := range invalid {
		if curve.Valid() {
			t.Fatalf("invalid curve %v was accepted", curve)
		}
	}
}

package golinker

import (
	"math"
	"testing"
	"time"
)

func almost(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestAxisRadialDeadzoneAndRescale(t *testing.T) {
	p := NewAxisProcessor(AxisConfig{Deadzone: 0.25, DeadzoneMode: DeadzoneRadial, Rescale: true, Clamp: true})
	if got := p.Apply2D(Vector2{0.1, 0.1}); got != (Vector2{}) {
		t.Fatalf("inside deadzone = %+v", got)
	}
	got := p.Apply2D(Vector2{0.5, 0})
	if !almost(got.X, 1.0/3.0) {
		t.Fatalf("rescaled x = %v, want 0.3333", got.X)
	}
}

func TestAxisAxialDeadzone(t *testing.T) {
	p := NewAxisProcessor(AxisConfig{Deadzone: 0.2, DeadzoneMode: DeadzoneAxial, Rescale: true})
	got := p.Apply2D(Vector2{0.1, -0.6})
	if got.X != 0 || !almost(got.Y, -0.5) {
		t.Fatalf("result = %+v", got)
	}
}

func TestAxisSwapInvertScaleCurve(t *testing.T) {
	p := NewAxisProcessor(AxisConfig{
		Scale: [3]float64{2, 0.5, 1}, Invert: [3]bool{false, true, false},
		SwapXY: true, Curve: 2, Clamp: true,
	})
	got := p.Apply2D(Vector2{0.5, 0.8})
	// Swap: (0.8, 0.5), scale: (1.6, 0.25), curve: (1, 0.0625),
	// invert Y: (1, -0.0625).
	if !almost(got.X, 1) || !almost(got.Y, -0.0625) {
		t.Fatalf("result = %+v", got)
	}
}

func TestAxisCustomPoints(t *testing.T) {
	p := NewAxisProcessor(AxisConfig{Points: []CurvePoint{
		{Input: 0, Output: 0},
		{Input: 0.5, Output: 0.2},
		{Input: 1, Output: 1},
	}})
	if got := p.ApplyScalar(0.5); !almost(got, 0.2) {
		t.Fatalf("midpoint = %v, want 0.2", got)
	}
	if got := p.ApplyScalar(-0.25); !almost(got, -0.1) {
		t.Fatalf("negative curve = %v, want -0.1", got)
	}
}

func TestAxisScalarSmoothing(t *testing.T) {
	p := NewAxisProcessor(AxisConfig{Smoothing: 100 * time.Millisecond})
	t0 := time.Unix(100, 0)
	if got := p.ApplyScalarAt(1, t0); got != 1 {
		t.Fatalf("first sample = %v", got)
	}
	got := p.ApplyScalarAt(0, t0.Add(100*time.Millisecond))
	want := math.Exp(-1)
	if !almost(got, want) {
		t.Fatalf("smoothed = %v, want %v", got, want)
	}
	p.Reset()
	if got := p.ApplyScalarAt(0, t0); got != 0 {
		t.Fatalf("after reset = %v", got)
	}
}

func TestAxis3D(t *testing.T) {
	p := NewAxisProcessor(AxisConfig{Deadzone: 0.2, DeadzoneMode: DeadzoneRadial, Rescale: true})
	got := p.Apply3D(Vector3{0, 0, 0.6})
	if !almost(got.Z, 0.5) || got.X != 0 || got.Y != 0 {
		t.Fatalf("result = %+v", got)
	}
}

func TestStickSettingsRoundTrip(t *testing.T) {
	raw := make([]byte, 15)
	raw[0] = 14
	copy(raw[1:], []byte{10, 20, 1, 2, 3, 4, 0x04, 30, 40, 5, 6, 7, 8, 0x04})
	s, err := ParseStickSettings(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Swap || s.Left.Center != 10 || s.Right.Curve[3] != 8 {
		t.Fatalf("settings = %+v", s)
	}
	s.Left.InvertX = true
	s.Right.InvertY = true
	encoded := s.Encode()
	back, err := ParseStickSettings(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if !back.Left.InvertX || !back.Right.InvertY || !back.Swap {
		t.Fatalf("flags not preserved: %+v", back)
	}
}

func TestTriggerSettingsRoundTrip(t *testing.T) {
	raw := make([]byte, 15)
	raw[0] = 14
	copy(raw[1:], []byte{11, 22, 1, 2, 3, 4, 0, 33, 44, 5, 6, 7, 8, 0})
	s, err := ParseTriggerSettings(raw)
	if err != nil {
		t.Fatal(err)
	}
	if s.Left.Center != 11 || s.Right.Curve[3] != 8 || s.Swap {
		t.Fatalf("settings = %+v", s)
	}
	s.Swap = true
	back, err := ParseTriggerSettings(s.Encode())
	if err != nil {
		t.Fatal(err)
	}
	if !back.Swap {
		t.Fatal("swap flag not encoded")
	}
}

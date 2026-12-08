package golinker

import (
	"math"
	"sort"
	"time"
)

// Vector2 is a normalized two-axis input.
type Vector2 struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// Vector3 is a normalized three-axis input, used for IMU data.
type Vector3 struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	Z float64 `json:"z"`
}

// DeadzoneMode selects how the deadzone is applied.
type DeadzoneMode uint8

const (
	// DeadzoneNone disables the deadzone.
	DeadzoneNone DeadzoneMode = iota
	// DeadzoneAxial applies the deadzone independently to every axis.
	DeadzoneAxial
	// DeadzoneRadial applies a circular/spherical deadzone.
	DeadzoneRadial
)

// CurvePoint is one point of a custom response curve. Input and Output are
// normalized in 0..1; sign is applied automatically.
type CurvePoint struct {
	Input  float64 `json:"input"`
	Output float64 `json:"output"`
}

// AxisConfig configures normalized analog input processing. It is shared by
// joysticks, triggers and the gyroscope. Inputs are expected in -1..1
// (triggers may use 0..1). Scale entries equal to zero default to 1.
// Points, when it has at least two entries, overrides Curve.
type AxisConfig struct {
	Deadzone     float64       `json:"deadzone"`
	DeadzoneMode DeadzoneMode  `json:"deadzone_mode"`
	Rescale      bool          `json:"rescale"`
	Scale        [3]float64    `json:"scale"`
	Invert       [3]bool       `json:"invert"`
	SwapXY       bool          `json:"swap_xy"`
	Curve        float64       `json:"curve"`
	Points       []CurvePoint  `json:"points,omitempty"`
	Smoothing    time.Duration `json:"smoothing"`
	Clamp        bool          `json:"clamp"`
}

// AxisProcessor applies AxisConfig while keeping smoothing state. A processor
// should be used for one stream/dimension at a time. Methods are not safe for
// concurrent use.
type AxisProcessor struct {
	cfg      AxisConfig
	last     Vector3
	lastTime time.Time
	hasLast  bool
}

// NewAxisProcessor creates a processor and normalizes its configuration.
func NewAxisProcessor(cfg AxisConfig) *AxisProcessor {
	cfg.Deadzone = min(max(cfg.Deadzone, 0), 0.999)
	for i := range cfg.Scale {
		if cfg.Scale[i] == 0 {
			cfg.Scale[i] = 1
		}
	}
	if cfg.Curve <= 0 {
		cfg.Curve = 1
	}
	cfg.Points = normalizeCurvePoints(cfg.Points)
	return &AxisProcessor{cfg: cfg}
}

// normalizeCurvePoints clamps inputs to 0..1, sorts them, and drops
// configurations with fewer than two points.
func normalizeCurvePoints(points []CurvePoint) []CurvePoint {
	if len(points) < 2 {
		return nil
	}

	pts := append([]CurvePoint(nil), points...)
	for i := range pts {
		pts[i].Input = min(max(pts[i].Input, 0), 1)
	}
	sort.SliceStable(pts, func(i, j int) bool { return pts[i].Input < pts[j].Input })

	return pts
}

// Config returns the normalized configuration.
func (p *AxisProcessor) Config() AxisConfig { return p.cfg }

// Reset clears smoothing state.
func (p *AxisProcessor) Reset() {
	p.last = Vector3{}
	p.lastTime = time.Time{}
	p.hasLast = false
}

// ApplyScalar processes one scalar input (for example a trigger).
func (p *AxisProcessor) ApplyScalar(v float64) float64 {
	return p.ApplyScalarAt(v, time.Now())
}

// ApplyScalarAt is ApplyScalar with an explicit timestamp, for tests and
// variable-rate sources.
func (p *AxisProcessor) ApplyScalarAt(v float64, now time.Time) float64 {
	out := p.process(Vector3{X: v}, 1, now)
	return out.X
}

// Apply2D processes a joystick vector.
func (p *AxisProcessor) Apply2D(v Vector2) Vector2 {
	return p.Apply2DAt(v, time.Now())
}

// Apply2DAt is Apply2D with an explicit timestamp.
func (p *AxisProcessor) Apply2DAt(v Vector2, now time.Time) Vector2 {
	out := p.process(Vector3{X: v.X, Y: v.Y}, 2, now)
	return Vector2{X: out.X, Y: out.Y}
}

// Apply3D processes a three-axis vector such as calibrated gyroscope data.
func (p *AxisProcessor) Apply3D(v Vector3) Vector3 {
	return p.Apply3DAt(v, time.Now())
}

// Apply3DAt is Apply3D with an explicit timestamp.
func (p *AxisProcessor) Apply3DAt(v Vector3, now time.Time) Vector3 {
	return p.process(v, 3, now)
}

func clampUnit(v float64) float64 {
	if v < -1 {
		return -1
	}
	if v > 1 {
		return 1
	}
	return v
}

func applyCurve(v float64, exponent float64, points []CurvePoint) float64 {
	if v == 0 {
		return 0
	}
	sign := 1.0
	if v < 0 {
		sign = -1
		v = -v
	}
	if len(points) >= 2 {
		if v <= points[0].Input {
			return sign * points[0].Output
		}
		for i := range len(points) - 1 {
			next := points[i+1]
			if v <= next.Input {
				span := next.Input - points[i].Input
				if span <= 0 {
					return sign * next.Output
				}
				t := (v - points[i].Input) / span
				return sign * (points[i].Output + t*(next.Output-points[i].Output))
			}
		}
		return sign * points[len(points)-1].Output
	}
	if exponent == 1 {
		return sign * v
	}
	return sign * math.Pow(v, exponent)
}

func (p *AxisProcessor) process(v Vector3, dims int, now time.Time) Vector3 {
	v.X = clampUnit(v.X)
	if dims >= 2 {
		v.Y = clampUnit(v.Y)
	}
	if dims >= 3 {
		v.Z = clampUnit(v.Z)
	}

	// Deadzone before scaling so the physical center stays centered.
	switch p.cfg.DeadzoneMode {
	case DeadzoneRadial:
		var mag float64
		switch dims {
		case 1:
			mag = math.Abs(v.X)
		case 2:
			mag = math.Hypot(v.X, v.Y)
		default:
			mag = math.Sqrt(v.X*v.X + v.Y*v.Y + v.Z*v.Z)
		}
		if p.cfg.Deadzone > 0 {
			if mag <= p.cfg.Deadzone {
				v = Vector3{}
			} else if p.cfg.Rescale {
				scale := (mag - p.cfg.Deadzone) / (1 - p.cfg.Deadzone) / mag
				v.X *= scale
				if dims >= 2 {
					v.Y *= scale
				}
				if dims >= 3 {
					v.Z *= scale
				}
			}
		}
	case DeadzoneAxial:
		apply := func(x float64) float64 {
			a := math.Abs(x)
			if a <= p.cfg.Deadzone {
				return 0
			}
			if p.cfg.Rescale {
				a = (a - p.cfg.Deadzone) / (1 - p.cfg.Deadzone)
			}
			if x < 0 {
				return -a
			}
			return a
		}
		v.X = apply(v.X)
		if dims >= 2 {
			v.Y = apply(v.Y)
		}
		if dims >= 3 {
			v.Z = apply(v.Z)
		}
	}

	if p.cfg.SwapXY && dims >= 2 {
		v.X, v.Y = v.Y, v.X
	}
	v.X = applyCurve(v.X*p.cfg.Scale[0], p.cfg.Curve, p.cfg.Points)
	if dims >= 2 {
		v.Y = applyCurve(v.Y*p.cfg.Scale[1], p.cfg.Curve, p.cfg.Points)
	}
	if dims >= 3 {
		v.Z = applyCurve(v.Z*p.cfg.Scale[2], p.cfg.Curve, p.cfg.Points)
	}
	if p.cfg.Invert[0] {
		v.X = -v.X
	}
	if dims >= 2 && p.cfg.Invert[1] {
		v.Y = -v.Y
	}
	if dims >= 3 && p.cfg.Invert[2] {
		v.Z = -v.Z
	}

	if p.cfg.Smoothing > 0 {
		if p.hasLast && !now.Before(p.lastTime) {
			dt := now.Sub(p.lastTime)
			alpha := 1 - math.Exp(-float64(dt)/float64(p.cfg.Smoothing))
			v.X = p.last.X + alpha*(v.X-p.last.X)
			if dims >= 2 {
				v.Y = p.last.Y + alpha*(v.Y-p.last.Y)
			}
			if dims >= 3 {
				v.Z = p.last.Z + alpha*(v.Z-p.last.Z)
			}
		}
		p.last = v
		p.lastTime = now
		p.hasLast = true
	}

	if p.cfg.Clamp {
		v.X = clampUnit(v.X)
		if dims >= 2 {
			v.Y = clampUnit(v.Y)
		}
		if dims >= 3 {
			v.Z = clampUnit(v.Z)
		}
	}
	return v
}

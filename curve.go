package golinker

// AnalogCurvePoint is one control point of an analog response curve. X is the
// input and Y the output, both in the firmware's 0..255 grid.
type AnalogCurvePoint struct {
	X byte `json:"x"`
	Y byte `json:"y"`
}

// AnalogCurve is the response curve stored on a controller for one stick or
// trigger side. It holds two control points as [x1, y1, x2, y2]; the response
// runs from (0, 0) through both points to (255, 255).
type AnalogCurve [4]byte

// KeyLinker's built-in responses, copied from its HostActivity presets.
var (
	AnalogCurveDefault = AnalogCurve{85, 85, 170, 170}
	AnalogCurveQuick   = AnalogCurve{35, 35, 136, 204}
	AnalogCurveSlow    = AnalogCurve{35, 35, 219, 145}
	AnalogCurveSmooth  = AnalogCurve{142, 142, 220, 157}
	AnalogCurveFine    = AnalogCurve{67, 67, 72, 106}
)

// AnalogCurvePreset names one of KeyLinker's built-in responses.
type AnalogCurvePreset uint8

const (
	AnalogCurvePresetDefault AnalogCurvePreset = iota
	AnalogCurvePresetQuick
	AnalogCurvePresetSlow
	AnalogCurvePresetSmooth
	AnalogCurvePresetFine
	AnalogCurvePresetCustom
)

// Preset returns the curve for a built-in response. Custom has no fixed curve.
func (p AnalogCurvePreset) Preset() (AnalogCurve, bool) {
	switch p {
	case AnalogCurvePresetDefault:
		return AnalogCurveDefault, true
	case AnalogCurvePresetQuick:
		return AnalogCurveQuick, true
	case AnalogCurvePresetSlow:
		return AnalogCurveSlow, true
	case AnalogCurvePresetSmooth:
		return AnalogCurveSmooth, true
	case AnalogCurvePresetFine:
		return AnalogCurveFine, true
	default:
		return AnalogCurve{}, false
	}
}

// PresetOf returns the built-in response matching the curve, or Custom.
func (c AnalogCurve) PresetOf() AnalogCurvePreset {
	presets := [...]AnalogCurvePreset{
		AnalogCurvePresetDefault,
		AnalogCurvePresetQuick,
		AnalogCurvePresetSlow,
		AnalogCurvePresetSmooth,
		AnalogCurvePresetFine,
	}
	for _, preset := range presets {
		if values, ok := preset.Preset(); ok && values == c {
			return preset
		}
	}
	return AnalogCurvePresetCustom
}

// NewAnalogCurve builds a free-form curve from two control points. Each axis
// is ordered so the result is monotonic; the points may sit anywhere in the
// 0..255 grid, so a custom curve does not need x == y.
func NewAnalogCurve(first, second AnalogCurvePoint) AnalogCurve {
	return AnalogCurve{
		min(first.X, second.X),
		min(first.Y, second.Y),
		max(first.X, second.X),
		max(first.Y, second.Y),
	}
}

// Points returns both control points.
func (c AnalogCurve) Points() (AnalogCurvePoint, AnalogCurvePoint) {
	return AnalogCurvePoint{X: c[0], Y: c[1]}, AnalogCurvePoint{X: c[2], Y: c[3]}
}

// First returns the lower control point.
func (c AnalogCurve) First() AnalogCurvePoint {
	return AnalogCurvePoint{X: c[0], Y: c[1]}
}

// Second returns the upper control point.
func (c AnalogCurve) Second() AnalogCurvePoint {
	return AnalogCurvePoint{X: c[2], Y: c[3]}
}

// WithFirst returns the curve with its first control point moved, clamped so it
// stays left of and below the second point as the firmware expects.
func (c AnalogCurve) WithFirst(point AnalogCurvePoint) AnalogCurve {
	second := c.Second()
	return AnalogCurve{min(point.X, second.X), min(point.Y, second.Y), second.X, second.Y}
}

// WithSecond returns the curve with its second control point moved, clamped so
// it stays right of and above the first point.
func (c AnalogCurve) WithSecond(point AnalogCurvePoint) AnalogCurve {
	first := c.First()
	return AnalogCurve{first.X, first.Y, max(point.X, first.X), max(point.Y, first.Y)}
}

// Valid reports whether the control points are ordered and the response starts
// at zero. A first point on the left edge with a positive output makes the
// stick jump away from center at rest.
func (c AnalogCurve) Valid() bool {
	first, second := c.Points()
	if first.X > second.X || first.Y > second.Y {
		return false
	}
	return first.X != 0 || first.Y == 0
}

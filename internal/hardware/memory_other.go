//go:build !darwin || !arm64 || !cgo

package hardware

// MetalBudget is unavailable on builds without native Apple silicon support.
func MetalBudget() uint64 { return 0 }

// ContextBudget is unavailable without native Apple silicon support.
func ContextBudget(Pressure) (uint64, uint64) { return 0, 0 }

// CurrentPressure reports no observation on unsupported platforms.
func CurrentPressure() Pressure { return PressureUnknown }

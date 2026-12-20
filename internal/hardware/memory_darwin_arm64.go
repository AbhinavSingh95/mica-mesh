package hardware

// #cgo LDFLAGS: -framework Foundation -framework Metal
// unsigned long long micaMetalBudget(void);
import "C"

import "golang.org/x/sys/unix"

// MetalBudget returns the recommended working set in bytes, or zero if unknown.
// It is a device limit for planning, never a reading of free system memory.
func MetalBudget() uint64 { return uint64(C.micaMetalBudget()) }

// ContextBudget is sampled only for an explicit runtime start or probe.
// Under pressure or on an unknown device, do not expand the base context.
func ContextBudget(pressure Pressure) (ramBytes, metalBytes uint64) {
	if pressure != PressureNormal {
		return 0, 0
	}
	ram, err := unix.SysctlUint64("hw.memsize")
	if err != nil {
		return 0, 0
	}
	return ram, MetalBudget()
}

// CurrentPressure samples the kernel's dispatch memory pressure level. The
// sysctl may be unavailable or restricted, so only recognise known values.
func CurrentPressure() Pressure {
	level, err := unix.SysctlUint32("kern.memorystatus_vm_pressure_level")
	if err != nil {
		return PressureUnknown
	}
	switch level {
	case 1:
		return PressureNormal
	case 2:
		return PressureWarning
	case 4:
		return PressureCritical
	default:
		return PressureUnknown
	}
}

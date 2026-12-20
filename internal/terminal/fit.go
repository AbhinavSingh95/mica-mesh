package terminal

import (
	"fmt"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/AbhinavSingh95/mica-mesh/internal/config"
	"github.com/AbhinavSingh95/mica-mesh/internal/hardware"
	"github.com/AbhinavSingh95/mica-mesh/internal/setup"
)

type modelFit uint8

const (
	fitUnknown modelFit = iota
	fitLikely
	fitTight
	fitUnlikely
	fitUnsupported
)

// The saved profile is for preview only. Startup samples live budgets.
func estimateFit(p setup.HardwareProfile, memory config.ModelMemory) modelFit {
	h := p.Hardware
	if h == nil {
		return fitUnknown
	}
	if h.Architecture != "arm64" || p.OS != "darwin" {
		return fitUnsupported
	}
	ram, metal := h.GetRamBytes()>>20, p.MetalBudgetBytes>>20
	switch {
	case ram == 0 || !h.GetUnifiedMemory() || memory.WorkingSetMiB == 0 || memory.MetalMiB == 0:
		return fitUnknown
	case memory.WorkingSetMiB >= ram:
		return fitUnlikely
	case metal == 0 || metal > ram:
		return fitUnknown
	case memory.MetalMiB > metal:
		return fitUnlikely
	case !memory.Fits(h.GetRamBytes(), p.MetalBudgetBytes):
		return fitTight
	default:
		return fitLikely
	}
}

// A single reading is useful during setup. Don't carry it across launches
// or keep presenting it as current while the user leaves the picker open.
func (s sessionSnapshot) recentPressure() hardware.Pressure {
	if age := s.now.Sub(s.pressureAt); s.pressureAt.IsZero() || age < 0 || age >= time.Minute {
		return hardware.PressureUnknown
	}
	return s.pressure
}

// Explain the window at launch even if memory pressure has since changed.
func (s *sessionSnapshot) contextNote() string {
	if s.agent.ContextTokens == 0 || s.cfg.ContextTokens != 0 {
		return ""
	}
	entry, ok := config.LookupModel(s.cfg.Model)
	if !ok || entry.Model != s.cfg.ModelDescriptor || len(entry.LargerContexts) == 0 ||
		s.agent.ContextTokens >= entry.LargerContexts[len(entry.LargerContexts)-1].Tokens {
		return ""
	}
	switch s.agent.StartPressure {
	case hardware.PressureCritical, hardware.PressureWarning:
		return "Auto used a smaller context due to memory pressure at startup."
	case hardware.PressureUnknown:
		return "Auto used the base context. Memory pressure was unavailable."
	default:
		return "Auto used a smaller context based on the available memory budget."
	}
}

func (m *screen) pressureWarning() string {
	switch m.state.recentPressure() {
	case hardware.PressureCritical:
		return m.styles.failure.Render("Memory critical · Close apps first")
	case hardware.PressureWarning:
		return m.styles.waiting.Render("Memory pressure · Close unused apps")
	}
	return ""
}

func (m *screen) pressureLabel() string {
	switch m.state.recentPressure() {
	case hardware.PressureNormal:
		return "Normal"
	case hardware.PressureWarning:
		return "Elevated"
	case hardware.PressureCritical:
		return "Critical"
	}
	return "Unknown"
}

func (m *screen) profileShortcut() string {
	if m.state.profile.Hardware != nil {
		return "P Refresh profile"
	}
	return "P Save profile"
}

func (m *screen) profileSummary() string {
	p := m.state.profile
	if p.Hardware == nil || !m.roomy() {
		return ""
	}
	var parts []string
	if cpu := strings.Join(strings.Fields(cleanText(p.Hardware.GetCpu())), " "); cpu != "" {
		parts = append(parts, cpu)
	}
	if ram := p.Hardware.GetRamBytes(); ram > 0 {
		kind := "RAM"
		if p.Hardware.GetUnifiedMemory() {
			kind = "unified memory"
		}
		parts = append(parts, fmt.Sprintf("%d GiB %s", ram>>30, kind))
	}
	if m.state.profileNotice != "" {
		parts = append(parts, m.state.profileNotice)
	}
	if len(parts) == 0 {
		return ""
	}
	return "\n\n" + m.styles.muted.Render(lipgloss.NewStyle().MaxWidth(m.contentWidth()).Render(strings.Join(parts, " · ")))
}

func (m *screen) fitSummary(model config.ReleaseModel, fit modelFit, allLikely bool) string {
	short := !m.roomy()
	if m.state.phase == profiling {
		return m.activity() + " Saving hardware profile…"
	}
	if fit == fitUnsupported {
		return m.styles.failure.Render("Agent needs an Apple silicon Mac.")
	}
	if warning := m.pressureWarning(); warning != "" {
		return warning
	}
	switch fit {
	case fitUnlikely:
		if short {
			return m.styles.waiting.Render("Unlikely to fit · Try smaller")
		}
		return m.styles.waiting.Render(model.Name + " may exceed this Mac's memory budget.\nTry a smaller model.")
	case fitUnknown:
		if m.state.profileNotice != "" && m.state.profile.Hardware == nil {
			return m.styles.waiting.Render("Profile unreadable · P Save again")
		}
		if short {
			return m.styles.muted.Render("Fit unknown · P Check this Mac")
		}
		if m.state.profile.Hardware == nil {
			return m.styles.muted.Render("Fit unknown · Save a profile to check this Mac.")
		}
		return m.styles.muted.Render("Fit unknown · Refresh the profile to check memory.")
	case fitTight:
		if short {
			return m.styles.waiting.Render("Memory may be tight · Close apps")
		}
		return m.styles.waiting.Render(model.Name + " leaves little memory for other apps.\nClose unused apps or choose a smaller model.")
	default:
		if allLikely {
			return m.styles.ready.Render("All models likely fit, one at a time")
		}
		return m.styles.ready.Render(model.Name + " likely fits.")
	}
}

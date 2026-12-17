package terminal

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/AbhinavSingh95/mica-mesh/internal/config"
	"github.com/AbhinavSingh95/mica-mesh/internal/hardware"
	"github.com/AbhinavSingh95/mica-mesh/internal/setup"
	meshv1 "github.com/AbhinavSingh95/mica-mesh/protocol/mesh/v1"
	"github.com/charmbracelet/x/ansi"
)

func macProfile(ramGiB, metalMiB uint64) setup.HardwareProfile {
	cpu, unified, ram := "Apple M4 Pro", true, ramGiB<<30
	return setup.HardwareProfile{
		OS: "darwin", MetalBudgetBytes: metalMiB << 20,
		Hardware: &meshv1.HardwareInfo{Architecture: "arm64", Cpu: &cpu, RamBytes: &ram, UnifiedMemory: &unified},
	}
}

func TestModelMemoryBudgets(t *testing.T) {
	models := config.ReleaseModels()
	coder := models[2].Memory
	for _, tc := range []struct {
		ramGiB, metalMiB uint64
		want             modelFit
	}{
		{0, 0, fitUnknown}, {8, 0, fitUnknown}, {8, 9000, fitUnknown},
		{4, 4096, fitUnlikely}, {8, coder.MetalMiB - 1, fitUnlikely},
		{8, coder.MetalMiB, fitTight}, {8, coder.MetalMiB + 1023, fitTight},
		{8, coder.MetalMiB + 1024, fitLikely},
		{16, 12000, fitLikely}, {24, 18000, fitLikely}, {32, 24000, fitLikely},
		{48, 38338, fitLikely}, {64, 48000, fitLikely},
	} {
		if got := estimateFit(macProfile(tc.ramGiB, tc.metalMiB), coder); got != tc.want {
			t.Errorf("RAM %d GiB, Metal %d MiB: got %v, want %v", tc.ramGiB, tc.metalMiB, got, tc.want)
		}
	}
	p := macProfile(8, 5120)
	if estimateFit(p, models[0].Memory) != fitLikely || estimateFit(p, coder) != fitTight {
		t.Fatal("device budget must apply to each model separately")
	}
	p.Hardware.UnifiedMemory = nil
	if estimateFit(p, coder) != fitUnknown {
		t.Fatal("missing unified memory should leave fit unknown")
	}
	p.Hardware.Architecture = "amd64"
	if estimateFit(p, coder) != fitUnsupported {
		t.Fatal("unsupported Agent architecture")
	}
}

func TestPickerExplainsFitAndTransientPressure(t *testing.T) {
	m := newScreen(Options{Config: config.Default(), Role: config.RoleWorker, GuidedSetup: true})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.state.profile = macProfile(8, 5120)
	m.state.profileNotice = "Profile saved."
	view := func() string { return ansi.Strip(m.View().Content) }
	text := view()
	for _, want := range []string{"Apple M4 Pro", "8 GiB unified memory", "Profile saved", "P Refresh profile", "Qwen2.5 0.5B likely fits"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q:\n%s", want, text)
		}
	}
	if strings.Count(text, "! Memory") != 1 || strings.Contains(text, "All models") {
		t.Fatal(text)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if text := view(); !strings.Contains(text, "Coder 7B leaves little") || !strings.Contains(text, "choose a smaller model") {
		t.Fatal(text)
	}
	m.state.profile = macProfile(48, 38338)
	m.state.pressureAt = time.Now()
	m.state.now = m.state.pressureAt
	for _, tc := range []struct {
		p    hardware.Pressure
		want string
	}{{hardware.PressureNormal, "All models likely fit"}, {hardware.PressureWarning, "Close unused apps"}, {hardware.PressureCritical, "Close apps first"}} {
		m.state.pressure = tc.p
		if text := view(); !strings.Contains(text, tc.want) {
			t.Fatal(text)
		}
	}
	m.state.now = m.state.now.Add(time.Minute)
	if text := view(); strings.Contains(text, "critical") || !strings.Contains(text, "All models likely fit") {
		t.Fatal(text)
	}
	if len(m.controls.actions) != 0 {
		t.Fatal("preview triggered an operation")
	}
}

func TestStartupShortcutNeedsPreparedFiles(t *testing.T) {
	for _, size := range []tea.WindowSizeMsg{{Width: 40, Height: 12}, {Width: 60, Height: 24}} {
		m := newScreen(Options{Config: config.Default(), Role: config.RoleWorker, GuidedSetup: true})
		m.Update(size)
		m.state.step = reviewStep
		view := func() string { return ansi.Strip(m.View().Content) }
		typeKeys(m, "v")
		if len(m.controls.actions) != 0 || strings.Contains(view(), "Test startup") {
			t.Fatal("offered a startup test before setup")
		}
		m.state.modelPrepared = true
		if text := view(); !strings.Contains(text, "V Test startup") || !strings.Contains(text, "S Start serving") {
			t.Fatal(text)
		}
		typeKeys(m, "V")
		requireAction(t, m, action{kind: testStartup})
		m.state.startupVerified = true
		if text := view(); !strings.Contains(text, "Startup verified") || !strings.Contains(text, "S Start serving") {
			t.Fatal(text)
		}
	}
}

package terminal

import (
	"strings"
	"time"

	"charm.land/bubbles/v2/textarea"
	"charm.land/lipgloss/v2"
)

// screenStyles keeps the presentation consistent across roles and recovery panels.
// Colors adapt to the terminal background; the Console owns NO_COLOR conversion.
type screenStyles struct {
	accent, muted, ready, waiting, failure lipgloss.Style
	border, selected, composer             lipgloss.Style
	band, code, strong, glint              lipgloss.Style // Transcript and motion.
}

func (m *screen) setTheme(dark bool) {
	choose := lipgloss.LightDark(dark)
	accent := choose(lipgloss.Color("#00766C"), lipgloss.Color("#59DDC5"))
	muted := choose(lipgloss.Color("#526B66"), lipgloss.Color("#9BB4AE"))
	border := choose(lipgloss.Color("#708A83"), lipgloss.Color("#58716B"))
	surface := choose(lipgloss.Color("#EDF5F1"), lipgloss.Color("#1B2B27"))
	m.styles = screenStyles{
		accent:   lipgloss.NewStyle().Foreground(accent),
		muted:    lipgloss.NewStyle().Foreground(muted),
		ready:    lipgloss.NewStyle().Foreground(choose(lipgloss.Color("#287331"), lipgloss.Color("#A1D887"))),
		waiting:  lipgloss.NewStyle().Foreground(choose(lipgloss.Color("#905B05"), lipgloss.Color("#EEC275"))),
		failure:  lipgloss.NewStyle().Foreground(choose(lipgloss.Color("#A43B3B"), lipgloss.Color("#F7948B"))),
		border:   lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(border),
		selected: lipgloss.NewStyle().Foreground(accent).Background(choose(lipgloss.Color("#DFEFE9"), lipgloss.Color("#173A34"))),
		composer: lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(accent).Background(surface),
		band:     lipgloss.NewStyle().Foreground(accent).Background(surface).Bold(true),
		code:     lipgloss.NewStyle().Foreground(choose(lipgloss.Color("#6F4A9E"), lipgloss.Color("#C7A6F2"))),
		strong:   lipgloss.NewStyle().Bold(true),
		glint:    lipgloss.NewStyle().Foreground(choose(lipgloss.Color("#003D38"), lipgloss.Color("#C9FFF4"))).Bold(true),
	}
	styles := textarea.DefaultStyles(dark)
	styles.Focused.Base = lipgloss.NewStyle().Background(surface)
	styles.Focused.CursorLine = lipgloss.NewStyle()
	styles.Focused.Prompt = m.styles.accent
	styles.Focused.Placeholder = m.styles.muted
	styles.Focused.EndOfBuffer = m.styles.muted
	styles.Blurred = styles.Focused
	// Cursor color uses OSC rather than SGR and bypasses NO_COLOR conversion.
	// Keep the user's terminal cursor color in both themes.
	styles.Cursor.Color = nil
	m.prompt.SetStyles(styles)
	m.command.SetStyles(styles)
	m.progress.FullColor, m.progress.EmptyColor = accent, border
}

func (m *screen) roomy() bool { return m.width >= 60 && m.height >= 24 }

// All panels use the available width inside the two-cell side margins.
// Wrapping and cursor placement share this coordinate system.
func (m *screen) contentWidth() int { return max(1, m.width-4) }

func (m *screen) section(label string) string {
	return m.styles.muted.Render(strings.ToUpper(label))
}

// motionFrame is the animation step while work is visible. The model ticks
// only while moving() is true; idle screens start no timer.
const motionFrame = 100 * time.Millisecond

func (m *screen) clock() time.Time {
	if m.motionAt.After(m.state.now) {
		return m.motionAt
	}
	return m.state.now
}

func (m *screen) activity() string {
	frames := [...]string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	return frames[uint64(m.clock().UnixMilli()/int64(motionFrame/time.Millisecond))%uint64(len(frames))]
}

// shimmer sweeps a bright band across a short status word, so long work looks
// alive between text updates. The word itself never changes.
func (m *screen) shimmer(word string) string {
	runes := []rune(word)
	step := int(m.clock().UnixMilli() / int64(motionFrame/time.Millisecond))
	at := step%(len(runes)+6) - 3 // Pause briefly off each end.
	var b strings.Builder
	for i, r := range runes {
		style := m.styles.accent
		if i >= at-1 && i <= at+1 {
			style = m.styles.glint
		}
		b.WriteString(style.Render(string(r)))
	}
	return b.String()
}

func (m *screen) statusLabel(label string) string {
	s := m.styles.waiting
	switch label {
	case "Ready", "Connected", "Complete":
		s = m.styles.ready
	case "Failed", "Unavailable", "Unhealthy", "Expired":
		s = m.styles.failure
	}
	return s.Render(label)
}

// Share the mark's rows with the heading. Compact screens use one line.
func (m *screen) heading(title, subtitle string) string {
	name := m.styles.accent.Bold(true).Render(title)
	if !m.roomy() {
		return name + m.styles.muted.Render(" · "+subtitle)
	}
	return m.styles.muted.Render("o───o") + "\n" +
		m.styles.muted.Render("│ ╲ │   ") + name + "\n" +
		m.styles.muted.Render("o───o   "+subtitle)
}

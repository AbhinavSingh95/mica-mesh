package terminal

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
)

// The transcript shows model output exactly. Markdown markers stay visible and
// only gain color, so copied text matches what the model produced. Text reaches
// these functions sanitized; styles are applied after wrapping, so a style never
// spans a row break or a margin.

// promptRows draws a submitted prompt as a full-width band.
func (m *screen) promptRows(prompt string) []string {
	width := m.contentWidth()
	rows := wrapRows(prompt, width-2)
	for i, row := range rows {
		prefix := "  "
		if i == 0 {
			prefix = "› "
		}
		rows[i] = m.styles.band.Width(width).Render(prefix + row)
	}
	return rows
}

// answerRows draws model output under a two-cell gutter. The first row carries
// the answer mark; a live answer ends with a cursor.
func (m *screen) answerRows(answer string, live bool) []string {
	width := max(1, m.contentWidth()-2)
	var rows []string
	fence := false
	for _, line := range strings.Split(answer, "\n") {
		trimmed := strings.TrimLeft(line, " ")
		switch {
		case strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~"):
			fence = !fence
			rows = append(rows, m.styleRows(wrapRows(line, width), m.styles.muted)...)
		case fence:
			// Code rows gain color only, so copied code needs no cleanup.
			rows = append(rows, m.styleRows(wrapRows(line, width), m.styles.code)...)
		case heading(trimmed):
			rows = append(rows, m.styleRows(wrapRows(line, width), m.styles.accent.Bold(true))...)
		default:
			marker := listMarker(line)
			code, strong := false, false
			for i, row := range wrapRows(line[len(marker):], width-len(marker)) {
				lead := strings.Repeat(" ", len(marker))
				if i == 0 {
					lead = m.styles.accent.Render(marker)
				}
				var styled string
				styled, code, strong = m.inline(row, code, strong)
				rows = append(rows, lead+styled)
			}
		}
	}
	if cursor := m.styles.accent.Render("▍"); live && lipgloss.Width(rows[len(rows)-1]) < width {
		rows[len(rows)-1] += cursor
	} else if live {
		rows = append(rows, cursor) // A full row has no cell left for the cursor.
	}
	for i := range rows {
		gutter := "  "
		if i == 0 {
			gutter = m.styles.accent.Render("● ")
		}
		rows[i] = gutter + rows[i]
	}
	return rows
}

// inline colors `code` and **strong** spans in one row. State carries across
// the rows of one wrapped line; an unclosed marker styles to the line end.
func (m *screen) inline(row string, code, strong bool) (string, bool, bool) {
	var b strings.Builder
	start := 0
	flush := func(end int) {
		switch text := row[start:end]; {
		case text == "":
		case code:
			b.WriteString(m.styles.code.Render(text))
		case strong:
			b.WriteString(m.styles.strong.Render(text))
		default:
			b.WriteString(text)
		}
	}
	for i := 0; i < len(row); {
		switch {
		case row[i] == '`':
			flush(i)
			b.WriteString(m.styles.muted.Render("`"))
			code, i = !code, i+1
			start = i
		case !code && strings.HasPrefix(row[i:], "**"):
			flush(i)
			b.WriteString(m.styles.muted.Render("**"))
			strong, i = !strong, i+2
			start = i
		default:
			i++
		}
	}
	flush(len(row))
	return b.String(), code, strong
}

func (m *screen) styleRows(rows []string, style lipgloss.Style) []string {
	for i, row := range rows {
		rows[i] = style.Render(row)
	}
	return rows
}

// wrapRows wraps plain text to width, keeping indentation of the first row.
func wrapRows(text string, width int) []string {
	if text == "" {
		return []string{""}
	}
	rows := strings.Split(lipgloss.NewStyle().Width(max(1, width)).Render(text), "\n")
	for i := range rows {
		rows[i] = strings.TrimRight(rows[i], " ")
	}
	return rows
}

func heading(line string) bool {
	level := len(line) - len(strings.TrimLeft(line, "#"))
	return level >= 1 && level <= 6 && strings.HasPrefix(line[level:], " ")
}

// listMarker returns the indentation and bullet or number of a list item, so
// wrapped rows of the item align after its marker. ASCII only.
func listMarker(line string) string {
	body := strings.TrimLeft(line, " ")
	indent := len(line) - len(body)
	if indent > 12 {
		return ""
	}
	if len(body) > 1 && strings.ContainsRune("-*+", rune(body[0])) && body[1] == ' ' {
		return line[:indent+2]
	}
	digits := len(body) - len(strings.TrimLeft(body, "0123456789"))
	if digits >= 1 && digits <= 3 && len(body) > digits+1 && strings.ContainsRune(".)", rune(body[digits])) && body[digits+1] == ' ' {
		return line[:indent+digits+2]
	}
	return ""
}

// transcriptRows lays out the newest test requests until it has the bottom
// need rows, so drawing cost follows the viewport, not the retained history.
// Each request shows its prompt, the answer, then how it ended. A short
// viewport puts the outcome first so new text stays visible.
func (m *screen) transcriptRows(room, need int) []string {
	var blocks [][]string
	count := 0
	for i := len(m.records) - 1; i >= 0 && count < need; i-- {
		r := m.records[i]
		var block []string
		if i > 0 && room > 2 {
			block = append(block, "") // Separates this request from the one above.
		}
		block = append(block, m.promptRows(r.prompt)...)
		live := !r.done && r.cleanup == cleanupNone && r.failure == ""
		answer := r.response
		if r.omitted {
			answer = omission + answer
		}
		var body []string
		if answer != "" || live {
			body = m.answerRows(answer, live)
		}
		if room <= 2 {
			block = append(append(block, m.outcomeRows(r, live)...), body...)
		} else {
			block = append(append(append(block, ""), body...), m.outcomeRows(r, live)...)
		}
		blocks = append(blocks, block)
		count += len(block)
	}
	rows := make([]string, 0, count)
	for i := len(blocks) - 1; i >= 0; i-- {
		rows = append(rows, blocks[i]...)
	}
	return rows
}

// outcomeRows says how a request ended. A live request has none: the status
// line above the prompt box shows its progress.
func (m *screen) outcomeRows(r record, live bool) []string {
	if live {
		return nil
	}
	mark, markStyle, text, style := "✓", m.styles.ready, completion(r), m.styles.muted
	switch {
	case r.cleanup == cleanupChecking:
		mark, markStyle, text, style = m.activity(), m.styles.waiting, "Stopping · cleanup in progress", m.styles.waiting
	case r.cleanup == cleanupConfirmed:
		mark, markStyle, text = "⊘", m.styles.muted, "Canceled · cleanup confirmed"
	case r.cleanup == cleanupUnconfirmed:
		mark, markStyle, text, style = "!", m.styles.waiting, "Canceled · cleanup unconfirmed", m.styles.waiting
	case !r.done:
		mark, markStyle, text = m.activity(), m.styles.waiting, "Generating · "+duration(r.total)
	case r.failure != "":
		mark, markStyle, text, style = "✗", m.styles.failure, "Failed: "+r.failure+" · Send a new prompt to retry.", m.styles.failure
	}
	if r.worker != "" {
		head, tail, found := strings.Cut(text, " · ")
		text = head + " · Agent " + r.worker
		if found {
			text += " · " + tail
		}
	}
	rows := wrapRows(text, m.contentWidth()-4)
	for i, row := range rows {
		lead := "    "
		if i == 0 {
			lead = "  " + markStyle.Render(mark) + " "
		}
		rows[i] = lead + style.Render(row)
	}
	return rows
}

// welcomeRows fills an empty transcript with the purpose of this screen and
// the keys that the footer does not show.
func (m *screen) welcomeRows() []string {
	width := m.contentWidth()
	if !m.canSubmit() {
		return m.styleRows(wrapRows("Open /agents to check Agent readiness and connection details.", width), m.styles.muted)
	}
	rows := []string{m.section("Inference test"), "Send a prompt to check the mesh.", m.styles.muted.Render("Your application supplies its own context."), ""}
	for _, tip := range [][2]string{{"↑ ↓", "Recall an earlier prompt"}, {"Esc", "Cancel a running answer"}, {"/agents", "Agent details"}, {"/help", "All commands and keys"}} {
		rows = append(rows, m.styles.accent.Render(fmt.Sprintf("%-9s", tip[0]))+m.styles.muted.Render(tip[1]))
	}
	return rows
}

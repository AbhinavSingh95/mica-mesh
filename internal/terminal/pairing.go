package terminal

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/AbhinavSingh95/mica-mesh/internal/remote"
)

type pairingState struct {
	devices []remote.Access
	created string
	notice  string
}

func (s *session) managePairing(a action) {
	s.operation = make(chan operationResult, 1)
	out, authority, address := s.operation, s.process.pairing, s.process.endpoint
	go func() {
		var result pairingState
		var err error
		switch a.kind {
		case inviteAgent:
			result.created, err = authority.InviteLAN(address)
		case revokeAccess:
			err = authority.Revoke(a.value)
			result.notice = "Access revoked."
		}
		if err == nil {
			result.devices, err = authority.Access()
		}
		if err != nil {
			result.notice = "Check access and refresh. " + cleanText(err.Error())
		}
		out <- operationResult{kind: managingPairing, pairing: result}
	}()
	s.publish()
}

func (m *screen) pairingKey(key string) tea.Cmd {
	m.notice = ""
	devices := m.state.pairing.devices
	switch strings.ToLower(key) {
	case "i":
		m.send(action{kind: inviteAgent})
	case "r":
		m.send(action{kind: listAccess})
	case "left", "right":
		if len(devices) > 1 {
			step := 1
			if key == "left" {
				step = -1
			}
			m.pairIndex = (m.pairIndex + len(devices) + step) % len(devices)
			m.scroll = 0
			m.notice = ""
		}
	case "x", "c":
		if m.pairIndex >= len(devices) {
			break
		}
		item := devices[m.pairIndex]
		if strings.EqualFold(key, "x") {
			m.revokeID = item.ID
			m.scroll = 0
		} else if m.state.now.Before(item.Expires) {
			m.notice = "Copy requested · File path"
			return tea.SetClipboard(item.Invitation)
		}
	}
	return nil
}

func (m *screen) pairingView(budget int) string {
	if m.revokeID != "" {
		return m.homeMenu("Revoke access for "+m.revokeID[:8]+"?\nThis also disconnects the Agent.", "Y Revoke · Esc Cancel", budget)
	}
	if m.state.operationBusy {
		return m.homeMenu("Checking access…", "Esc Back", budget)
	}
	state := m.state.pairing
	text := m.section("Pairing")
	footer := "I Invite · R Refresh · Esc Back"
	if len(state.devices) == 0 {
		text += "\n\nInvite a trusted Agent on this network.\nIt can read requests it serves."
	} else {
		index := min(m.pairIndex, len(state.devices)-1)
		item := state.devices[index]
		if len(state.devices) > 1 {
			text += fmt.Sprintf("  %d of %d", index+1, len(state.devices))
			footer = "←/→ Browse · " + footer
		}
		footer = "X Revoke · " + footer
		text += "\n" + m.styles.accent.Render(item.ID[:8]) + "  "
		switch {
		case item.Invitation == "":
			text += m.styles.ready.Render("Paired")
			if item.Model != "" {
				text += " · " + cleanText(modelName(item.Model))
			}
			text += "\nCompare this ID with /status on the Agent."
		case !m.state.now.Before(item.Expires):
			text += "Invitation expired. Refresh to check access."
		default:
			text += "Single use · expires " + item.Expires.Local().Format("15:04")
			text += "\nSend only this file privately to the Agent.\n" + m.styles.accent.Render(cleanText(item.Invitation))
			text += "\n\nAgent → Private LAN → Enter the file path."
			footer = "C Copy path · " + footer
		}
	}
	if state.notice != "" {
		text += "\n" + state.notice
	}
	if m.notice != "" {
		text += "\n" + m.notice
	}
	return m.homeMenu(text, footer, budget)
}

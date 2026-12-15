package worker

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// MacServingRule returns the enabled owner policy for this Agent. A nil rule
// leaves both macOS tools idle. Existing requests retain their slot on a pause.
func MacServingRule(mainsOnly, pauseOnUse bool) func(context.Context) string {
	if !mainsOnly && !pauseOnUse {
		return nil
	}
	return func(ctx context.Context) string {
		check, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if mainsOnly {
			out, err := exec.CommandContext(check, "/usr/bin/pmset", "-g", "batt").Output()
			first, _, _ := strings.Cut(string(out), "\n")
			if err != nil {
				return "Cannot read power source"
			}
			if !strings.Contains(first, "'AC Power'") {
				return "Waiting for mains power"
			}
		}
		if pauseOnUse {
			// Filter at the registry to avoid enumerating user input devices.
			out, err := exec.CommandContext(check, "/usr/sbin/ioreg", "-r", "-c", "IOHIDSystem", "-d", "1", "-l", "-w", "0").Output()
			if err != nil {
				return "Cannot read Mac idle time"
			}
			_, field, ok := strings.Cut(string(out), `"HIDIdleTime" = `)
			value, _, _ := strings.Cut(field, "\n")
			ns, err := strconv.ParseUint(strings.TrimSpace(value), 10, 64)
			if !ok || err != nil {
				return "Cannot read Mac idle time"
			}
			if ns < uint64(5*time.Minute) {
				return "Waiting for five minutes of Mac inactivity"
			}
		}
		return ""
	}
}

func (s *Service) refreshRules(ctx context.Context) string {
	if s.PauseReason == nil {
		return ""
	}
	s.rulesMu.Lock()
	defer s.rulesMu.Unlock()
	reason := s.PauseReason(ctx)
	s.mu.Lock()
	if s.report.PauseReason != reason {
		s.report.PauseReason = reason
		s.revision++
		select {
		case s.idle <- struct{}{}:
		default:
		}
	}
	s.mu.Unlock()
	return reason
}

package config

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
)

const (
	AsmondAuto         = "auto"
	AsmondDirect       = "direct"
	AsmondRecordFollow = "record_follow"
)

// Launch selects a local process transport. The telemetry profile is independent.
type Launch struct {
	Kind            string   `json:"kind"`
	Executable      string   `json:"executable"`
	Args            []string `json:"args,omitempty"`
	Mode            string   `json:"mode,omitempty"`
	Script          string   `json:"script,omitempty"`
	Groups          []string `json:"groups,omitempty"`
	IntervalSeconds int      `json:"interval_seconds,omitempty"`
	DurationSeconds int      `json:"duration_seconds,omitempty"`
	IdleSeconds     int      `json:"idle_seconds,omitempty"`
}

func (l Launch) AsmondGroups() []string {
	if len(l.Groups) == 0 {
		return []string{"cpu", "memory"}
	}
	return l.Groups
}

func cleanArg(text string) bool {
	return len(text) <= 4096 && !strings.ContainsFunc(text, unicode.IsControl)
}

func (l Launch) Validate(profile string) error {
	if !filepath.IsAbs(l.Executable) || !cleanArg(l.Executable) {
		return errors.New("launch.executable: expected an absolute local path")
	}
	if l.IdleSeconds < 0 || l.IdleSeconds > 86400 {
		return errors.New("launch.idle_seconds: expected 0–86400")
	}
	switch l.Kind {
	case "command":
		if l.Mode != "" || l.Script != "" || len(l.Groups) != 0 || l.IntervalSeconds != 0 || l.DurationSeconds != 0 || len(l.Args) > 32 {
			return errors.New("launch: command accepts only executable, args and idle_seconds")
		}
		for _, arg := range l.Args {
			if !cleanArg(arg) {
				return errors.New("launch.args: argument too large or contains control characters")
			}
		}
	case "asmond":
		if profile != "asmond" || len(l.Args) != 0 {
			return errors.New("launch: Asmond requires the asmond profile and typed options")
		}
		if !slices.Contains([]string{"", AsmondAuto, AsmondDirect, AsmondRecordFollow}, l.Mode) {
			return errors.New("launch.mode: choose auto, direct, or record_follow")
		}
		if l.Script != "" && (!filepath.IsAbs(l.Script) || !cleanArg(l.Script)) {
			return errors.New("launch.script: expected an absolute Asmond script path")
		}
		if l.IntervalSeconds < 0 || l.IntervalSeconds > 3600 || l.DurationSeconds < 0 || l.DurationSeconds > 86400 {
			return errors.New("launch: interval or duration outside the supported range")
		}
		seen := make(map[string]bool)
		for _, group := range l.Groups {
			if seen[group] || !slices.Contains([]string{"cpu", "memory", "temperatures", "battery"}, group) {
				return errors.New("launch.groups: select distinct unprivileged Asmond groups")
			}
			seen[group] = true
		}
	default:
		return errors.New("launch.kind: choose command or asmond")
	}
	return nil
}

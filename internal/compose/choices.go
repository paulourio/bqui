package compose

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"
)

// Choice is one entry of a settings picker: the value written to
// [ui.compose] and the title shown.
type Choice struct {
	Value, Title string
}

// AgentChoices lists the values of the agent setting for a picker:
// Automatic, the built-in profiles, the agents configured under
// [ui.compose.agents], and Off.
func AgentChoices(s Settings) []Choice {
	out := []Choice{{AgentAuto, "Automatic"}}

	for _, b := range builtins {
		out = append(out, Choice{b.Key, b.Name})
	}

	for _, k := range slices.Sorted(maps.Keys(s.Agents)) {
		if builtin(k) == nil {
			out = append(out, Choice{k, k})
		}
	}

	return append(out, Choice{AgentOff, "Off"})
}

// keepWarmPresets are the keep_warm values the pickers offer.
var keepWarmPresets = []time.Duration{0, 2 * time.Minute, 10 * time.Minute, DefaultKeepWarm, time.Hour, 4 * time.Hour}

// KeepWarmChoices lists keep_warm values for a picker, with current added
// when it is not a preset, so the picker can show what the file says.
func KeepWarmChoices(current time.Duration) []Choice {
	ds := slices.Clone(keepWarmPresets)
	if !slices.Contains(ds, current) {
		ds = append(ds, current)
		slices.Sort(ds)
	}

	out := make([]Choice, 0, len(ds))
	for _, d := range ds {
		out = append(out, Choice{FormatDuration(d), keepWarmTitle(d)})
	}

	return out
}

func keepWarmTitle(d time.Duration) string {
	switch {
	case d == 0:
		return "Stop when the box closes"
	case d%time.Hour == 0:
		return plural(int(d/time.Hour), "hour")
	case d%time.Minute == 0:
		return plural(int(d/time.Minute), "minute")
	default:
		return d.String()
	}
}

func plural(n int, unit string) string {
	if n == 1 {
		return "1 " + unit
	}

	return strconv.Itoa(n) + " " + unit + "s"
}

// FormatDuration writes a duration the way a person would in the
// settings file: "30m", "1h", "0s", else Go's form.
func FormatDuration(d time.Duration) string {
	switch {
	case d == 0:
		return "0s"
	case d%time.Hour == 0:
		return fmt.Sprintf("%dh", d/time.Hour)
	case d%time.Minute == 0:
		return fmt.Sprintf("%dm", d/time.Minute)
	default:
		return d.String()
	}
}

// FormatMiB writes a byte count in MiB, for the agents' memory.
func FormatMiB(b int64) string {
	return strconv.FormatInt((b+(1<<19))>>20, 10) + " MiB"
}

// Running reports, without running ps, whether any agent CLI runs; menus
// read it on every validation pass.
func (s *Service) Running() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, r := range s.running {
		if r.sup.Pid() != 0 {
			return true
		}
	}

	return false
}

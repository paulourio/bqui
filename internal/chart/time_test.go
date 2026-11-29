package chart

import (
	"math"
	"slices"
	"strings"
	"testing"
	"time"
	_ "time/tzdata" // zones independent of the host's zoneinfo
)

func zone(t *testing.T, name string) *time.Location {
	t.Helper()

	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}

	return loc
}

func us(t time.Time) float64 { return float64(t.UnixMicro()) }

// ticksWith walks step s over [from, to) in loc.
func ticksWith(s timeStep, from, to time.Time, o TimeOptions) []time.Time {
	ts, _ := walk(s.floor(from, o), from.UnixMicro(), to.UnixMicro()-1, s.keep, s.next, maxTimeIterations)

	return ts
}

func timeLabels(ts []time.Time, s timeStep, o TimeOptions) []string {
	out := make([]string, len(ts))
	for i, t := range ts {
		out[i] = timeLabel(t, s, o)
	}

	return out
}

func checkIncreasing(t *testing.T, ts []time.Time) {
	t.Helper()

	for i := 1; i < len(ts); i++ {
		if !ts[i].After(ts[i-1]) {
			t.Fatalf("tick %v not after %v", ts[i], ts[i-1])
		}
	}
}

var (
	hour1   = timeStep{hourStep, 1, usPerHour}
	day1    = timeStep{dayStep, 1, usPerDay}
	week1   = timeStep{weekStep, 1, 7 * usPerDay}
	month1  = timeStep{monthStep, 1, 30 * usPerDay}
	quarter = timeStep{monthStep, 3, 90 * usPerDay}
)

func TestTimeHoursAcrossDST(t *testing.T) {
	t.Parallel()

	ny := zone(t, "America/New_York")

	fall := ticksWith(hour1, time.Date(2026, 11, 1, 0, 0, 0, 0, ny), time.Date(2026, 11, 2, 0, 0, 0, 0, ny), TimeOptions{})
	checkIncreasing(t, fall)

	labels := timeLabels(fall, hour1, TimeOptions{})
	if len(fall) != 25 || labels[1] != "01:00" || labels[2] != "01:00" || labels[0] != "Nov" {
		t.Errorf("fall back: %d ticks %v", len(fall), labels)
	}

	spring := ticksWith(hour1, time.Date(2026, 3, 8, 0, 0, 0, 0, ny), time.Date(2026, 3, 9, 0, 0, 0, 0, ny), TimeOptions{})
	checkIncreasing(t, spring)

	labels = timeLabels(spring, hour1, TimeOptions{})
	if len(spring) != 23 || slices.Contains(labels, "02:00") || labels[2] != "03:00" {
		t.Errorf("spring forward: %d ticks %v", len(spring), labels)
	}

	twelve := timeLabels(spring, hour1, TimeOptions{Clock12: true})
	if twelve[1] != "1 AM" || twelve[15] != "4 PM" {
		t.Errorf("12-hour labels: %v", twelve)
	}

	six := timeStep{hourStep, 6, 6 * usPerHour}
	if got := timeLabels(ticksWith(six, time.Date(2026, 11, 1, 0, 0, 0, 0, ny), time.Date(2026, 11, 3, 0, 0, 0, 0, ny), TimeOptions{}), six, TimeOptions{}); strings.Join(got, " ") != "Nov 06:00 12:00 18:00 Nov 2 06:00 12:00 18:00" {
		t.Errorf("6-hour labels: %v", got)
	}
}

func TestTimeKolkataAndLordHowe(t *testing.T) {
	t.Parallel()

	kol := zone(t, "Asia/Kolkata")
	for _, tk := range ticksWith(hour1, time.Date(2026, 5, 1, 0, 10, 0, 0, kol), time.Date(2026, 5, 1, 6, 0, 0, 0, kol), TimeOptions{}) {
		if tk.Minute() != 0 || tk.UTC().Minute() != 30 {
			t.Errorf("Kolkata hour tick %v", tk)
		}
	}

	lh := zone(t, "Australia/Lord_Howe") // +10:30, +11 from the first Sunday of October
	ts := ticksWith(hour1, time.Date(2026, 10, 3, 22, 0, 0, 0, lh), time.Date(2026, 10, 4, 6, 0, 0, 0, lh), TimeOptions{})
	checkIncreasing(t, ts)

	for _, tk := range ts {
		if tk.Minute() != 0 {
			t.Errorf("Lord Howe hour tick %v", tk)
		}
	}

	// Fixed steps align in local time: Kathmandu is +05:45, so 30-minute
	// ticks fall on local :00 and :30, which is UTC :15 and :45.
	ktm := zone(t, "Asia/Kathmandu")
	thirty := timeStep{fixedStep, 30 * usPerMinute, 30 * usPerMinute}

	for _, tk := range ticksWith(thirty, time.Date(2026, 5, 1, 0, 10, 0, 0, ktm), time.Date(2026, 5, 1, 4, 0, 0, 0, ktm), TimeOptions{}) {
		if tk.Minute()%30 != 0 || tk.UTC().Minute()%30 != 15 {
			t.Errorf("Kathmandu 30-minute tick %v", tk)
		}
	}

	half := timeStep{fixedStep, 30 * usPerMinute, 30 * usPerMinute}
	ts = ticksWith(half, time.Date(2026, 10, 4, 0, 0, 0, 0, lh), time.Date(2026, 10, 4, 5, 0, 0, 0, lh), TimeOptions{})
	checkIncreasing(t, ts)

	for _, tk := range ts {
		if tk.Minute()%30 != 0 {
			t.Errorf("Lord Howe 30-minute tick %v", tk)
		}
	}
}

func TestTimeDayInGap(t *testing.T) {
	t.Parallel()

	sp := zone(t, "America/Sao_Paulo") // 2018-11-04 00:00 did not exist
	ts := ticksWith(day1, time.Date(2018, 11, 2, 0, 0, 0, 0, sp), time.Date(2018, 11, 7, 0, 0, 0, 0, sp), TimeOptions{})
	checkIncreasing(t, ts)

	labels := timeLabels(ts, day1, TimeOptions{})
	if want := []string{"Nov 2", "Nov 3", "Nov 4", "Nov 5", "Nov 6"}; !slices.Equal(labels, want) {
		t.Fatalf("labels %v, want %v", labels, want)
	}

	if got := ts[2].Format(time.RFC3339); got != "2018-11-04T01:00:00-02:00" {
		t.Errorf("gap day tick %s, want 2018-11-04T01:00:00-02:00", got)
	}
}

// TestTimeHourAfterSkippedMidnight: an hour axis across São Paulo's
// 2018-11-04, which started at 01:00, names the new day there.
func TestTimeHourAfterSkippedMidnight(t *testing.T) {
	t.Parallel()

	sp := zone(t, "America/Sao_Paulo")
	ts := ticksWith(hour1, time.Date(2018, 11, 3, 22, 0, 0, 0, sp), time.Date(2018, 11, 4, 3, 0, 0, 0, sp), TimeOptions{})

	if got := strings.Join(timeLabels(ts, hour1, TimeOptions{}), " "); got != "22:00 23:00 Nov 4 02:00" {
		t.Errorf("labels %q, want \"22:00 23:00 Nov 4 02:00\"", got)
	}
}

func TestTimeCalendarSteps(t *testing.T) {
	t.Parallel()

	utc := time.UTC
	o := TimeOptions{}

	months := timeLabels(ticksWith(month1, time.Date(2026, 11, 1, 0, 0, 0, 0, utc), time.Date(2027, 3, 1, 0, 0, 0, 0, utc), o), month1, o)
	if strings.Join(months, " ") != "Nov Dec 2027 Feb" {
		t.Errorf("months: %v", months)
	}

	quarters := timeLabels(ticksWith(quarter, time.Date(2026, 2, 1, 0, 0, 0, 0, utc), time.Date(2027, 6, 1, 0, 0, 0, 0, utc), o), quarter, o)
	if strings.Join(quarters, " ") != "Apr Jul Oct 2027 Apr" {
		t.Errorf("quarters: %v", quarters)
	}

	sun := ticksWith(week1, time.Date(2026, 11, 1, 0, 0, 0, 0, utc), time.Date(2026, 11, 30, 0, 0, 0, 0, utc), o)
	mon := ticksWith(week1, time.Date(2026, 11, 1, 0, 0, 0, 0, utc), time.Date(2026, 11, 30, 0, 0, 0, 0, utc), TimeOptions{WeekStart: time.Monday})

	if sun[0].Weekday() != time.Sunday || mon[0].Weekday() != time.Monday || len(sun) != 5 || len(mon) != 4 {
		t.Errorf("weeks: Sunday %v, Monday %v", sun, mon)
	}

	two := timeStep{dayStep, 2, 2 * usPerDay}
	days := ticksWith(two, time.Date(2026, 1, 28, 0, 0, 0, 0, utc), time.Date(2026, 2, 6, 0, 0, 0, 0, utc), o)

	var dom []int
	for _, d := range days {
		dom = append(dom, d.Day())
	}

	if !slices.Equal(dom, []int{29, 31, 1, 3, 5}) {
		t.Errorf("2-day ticks: %v", dom)
	}
}

func TestTimeAxis(t *testing.T) {
	t.Parallel()

	utc := time.UTC
	cases := []struct {
		from, to time.Time
		ext      float64
		check    func([]Tick) bool
	}{
		{ // ten years: yearly or 2-year ticks
			time.Date(2016, 6, 1, 0, 0, 0, 0, utc), time.Date(2026, 6, 1, 0, 0, 0, 0, utc), 600,
			func(ts []Tick) bool { return ts[0].Label == "2017" || ts[0].Label == "2018" },
		},
		{ // 300 ms: millisecond labels, the second itself as ":01"
			time.Date(2026, 1, 1, 0, 0, 0, 900e6, utc), time.Date(2026, 1, 1, 0, 0, 1, 200e6, utc), 600,
			func(ts []Tick) bool {
				return slices.ContainsFunc(ts, func(tk Tick) bool { return tk.Label == ":01" }) && ts[0].Label == ".900"
			},
		},
		{ // 50 µs
			time.Date(2026, 1, 1, 0, 0, 0, 0, utc), time.Date(2026, 1, 1, 0, 0, 0, 50e3, utc), 600,
			func(ts []Tick) bool { return len(ts) > 2 && (ts[1].Label == ".000005" || ts[1].Label == ".000010") },
		},
		{ // a day of hours, 24-hour labels
			time.Date(2026, 11, 29, 0, 0, 0, 0, utc), time.Date(2026, 11, 30, 0, 0, 0, 0, utc), 600,
			func(ts []Tick) bool { return ts[0].Label == "Nov 29" && strings.HasSuffix(ts[1].Label, ":00") },
		},
	}

	for _, c := range cases {
		a := TimeAxis(Domain{us(c.from), us(c.to)}, utc, Space{ExtentPx: c.ext}, TimeOptions{})
		checkTicks(t, a)

		if len(a.Ticks) == 0 || !c.check(a.Ticks) {
			t.Errorf("%v – %v: %s", c.from, c.to, labelsOf(a))
		}
	}

	nice := TimeAxis(Domain{us(time.Date(2026, 3, 10, 5, 0, 0, 0, utc)), us(time.Date(2026, 9, 20, 0, 0, 0, 0, utc))}, nil, Space{ExtentPx: 300}, TimeOptions{Nice: true})
	if d := nice.Scale.Domain; timeOf(d.Min, utc).Day() != 1 || timeOf(d.Max, utc).Day() != 1 {
		t.Errorf("nice domain %v – %v", timeOf(d.Min, utc), timeOf(d.Max, utc))
	}

	one := TimeAxis(Domain{us(time.Date(2026, 1, 1, 0, 0, 0, 0, utc)), us(time.Date(2026, 1, 1, 0, 0, 0, 0, utc))}, utc, Space{ExtentPx: 300}, TimeOptions{})
	checkTicks(t, one)

	if len(one.Ticks) == 0 {
		t.Error("single instant: no ticks")
	}

	wide := TimeAxis(Domain{-math.MaxFloat64, math.MaxFloat64}, utc, Space{ExtentPx: 300}, TimeOptions{})
	checkTicks(t, wide)

	if wide.Scale.Domain.Min != minTimeMicro || wide.Scale.Domain.Max != maxTimeMicro {
		t.Errorf("domain not clamped to TIMESTAMP: %+v", wide.Scale.Domain)
	}
}

func TestTimeOfDay(t *testing.T) {
	t.Parallel()

	o := TimeOptions{TimeOfDay: true}
	day := Domain{0, 24*usPerHour - 1}

	for _, ext := range []float64{150, 300, 900, 4000} {
		a := TimeAxis(day, nil, Space{ExtentPx: ext}, o)
		checkTicks(t, a)

		got := labelsOf(a)
		if a.Ticks[0].Label != "00:00" || strings.Contains(got, "1970") || strings.Contains(got, "Jan") {
			t.Errorf("%v pt: %s", ext, got)
		}

		if a.Step > 12*usPerHour {
			t.Errorf("%v pt: step %v over 12 h", ext, a.Step)
		}
	}

	nice := TimeAxis(Domain{3600e6, 23.5 * usPerHour}, nil, Space{ExtentPx: 600}, TimeOptions{TimeOfDay: true, Nice: true})
	if last := nice.Ticks[len(nice.Ticks)-1]; last.Label != "24:00" || nice.Scale.Domain.Max != usPerDay {
		t.Errorf("nice end %+v, domain %+v", last, nice.Scale.Domain)
	}

	twelve := TimeAxis(Domain{0, usPerDay}, nil, Space{ExtentPx: 600}, TimeOptions{TimeOfDay: true, Clock12: true})
	if l := labelsOf(twelve); !strings.HasPrefix(l, "12 AM") || !strings.HasSuffix(l, "12 AM") {
		t.Errorf("12-hour time of day: %s", l)
	}

	wide := TimeAxis(Domain{-1e18, 1e18}, time.Local, Space{ExtentPx: 300}, o)
	if wide.Scale.Domain != (Domain{0, usPerDay}) {
		t.Errorf("domain not clamped to a day: %+v", wide.Scale.Domain)
	}
}

func TestTimeWalkGuard(t *testing.T) {
	t.Parallel()

	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	calls := 0
	stuck := func(t time.Time) time.Time { calls++; return t }

	ts, ok := walk(start, start.UnixMicro(), start.UnixMicro()+1e6, func(time.Time) bool { return true }, stuck, maxTimeIterations)
	if !ok || len(ts) != 1 || calls != maxTimeIterations {
		t.Errorf("stuck walk: %d ticks, ok %v, %d calls", len(ts), ok, calls)
	}
}

func FuzzTimeAxis(f *testing.F) {
	f.Add(1.7e15, 3.6e9, uint8(0))
	f.Add(1.7e15, 8.64e10, uint8(1))
	f.Add(1.5413e15, 4e11, uint8(2))
	f.Add(-6e16, 3e17, uint8(3))
	f.Add(0.0, 0.5, uint8(4))

	zones := []string{"UTC", "America/New_York", "America/Sao_Paulo", "Asia/Kolkata", "Australia/Lord_Howe"}

	f.Fuzz(func(t *testing.T, lo, span float64, z uint8) {
		loc := zone(t, zones[int(z)%len(zones)])
		o := TimeOptions{Nice: z&8 != 0, WeekStart: time.Weekday(z>>4) % 7, TimeOfDay: z&64 != 0}

		a := TimeAxis(Domain{lo, lo + math.Abs(span)}, loc, Space{ExtentPx: 50 + float64(z)*4}, o)
		checkTicks(t, a)

		for _, tk := range a.Ticks {
			if tk.Label == "" {
				t.Fatalf("empty label at %v", tk.Value)
			}

			if o.TimeOfDay && (tk.Value < 0 || tk.Value > usPerDay || !strings.Contains(tk.Label, ":") && !strings.HasPrefix(tk.Label, ".")) {
				t.Fatalf("time-of-day tick %v labelled %q", tk.Value, tk.Label)
			}
		}
	})
}

package logs

import (
	"log/slog"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
	"time"
)

func buildString(attrs []slog.Attr) string {
	var parts []string
	for _, a := range attrs {
		parts = append(parts, a.Key+"="+a.Value.String())
	}

	return strings.Join(parts, " ")
}

func TestDescribeBuild(t *testing.T) {
	vcs := []debug.BuildSetting{
		{Key: "vcs.revision", Value: "7e47df2a1b2c3d4e5f60718293a4b5c6d7e8f901"},
		{Key: "vcs.time", Value: "2026-12-03T15:00:00Z"},
		{Key: "vcs.modified", Value: "true"},
	}
	arch := " go=go1.27.3 arch=" + runtime.GOOS + "/" + runtime.GOARCH

	for _, tc := range []struct {
		name, ld string
		bi       *debug.BuildInfo
		want     string
	}{
		{
			name: "make build: linker version and the checkout's commit",
			ld:   "7e47df2-dirty",
			bi:   &debug.BuildInfo{GoVersion: "go1.27.3", Main: debug.Module{Version: "(devel)"}, Settings: vcs},
			want: "version=7e47df2-dirty commit=7e47df2a1b2c+dirty built=2026-12-03T15:00:00Z" + arch,
		},
		{
			name: "go install of a tag: the module version",
			ld:   devVersion,
			bi:   &debug.BuildInfo{GoVersion: "go1.27.3", Main: debug.Module{Version: "v1.4.0"}},
			want: "version=v1.4.0" + arch,
		},
		{
			name: "go install of a commit: the pseudo-version holds it",
			ld:   devVersion,
			bi:   &debug.BuildInfo{GoVersion: "go1.27.3", Main: debug.Module{Version: "v0.0.0-20261203150000-7e47df2a1b2c"}},
			want: "version=v0.0.0-20261203150000-7e47df2a1b2c" + arch,
		},
		{
			name: "control: a clean go build in a checkout",
			ld:   devVersion,
			bi: &debug.BuildInfo{GoVersion: "go1.27.3", Main: debug.Module{Version: "(devel)"}, Settings: []debug.BuildSetting{
				{Key: "vcs.revision", Value: "7e47df2"}, {Key: "vcs.modified", Value: "false"},
			}},
			want: "version=dev commit=7e47df2" + arch,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := buildString(describeBuild(tc.ld, tc.bi)); got != tc.want {
				t.Errorf("got  %s\nwant %s", got, tc.want)
			}
		})
	}

	// Without build info the linker version and this runtime remain.
	if got := buildString(describeBuild("", nil)); got != "version=dev go="+runtime.Version()+" arch="+runtime.GOOS+"/"+runtime.GOARCH {
		t.Errorf("no build info: %s", got)
	}
}

// TestCrashHeaderOnly is the control for the header: a crash.log that
// holds only a launch's header line is no crash.
func TestCrashHeaderOnly(t *testing.T) {
	dir := t.TempDir()

	if err := catchCrashes(dir, crashHeader(childBuild, 42, time.Unix(0, 0))); err != nil {
		t.Fatal(err)
	}

	if c, err := archiveCrash(dir); c.File != "" || err != nil {
		t.Errorf("header only: %+v, %v", c, err)
	}
}

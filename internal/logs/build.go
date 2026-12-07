package logs

import (
	"log/slog"
	"runtime"
	"runtime/debug"
)

// devVersion is main.version when the linker did not set it.
const devVersion = "dev"

// Build describes this binary for the log: version, commit (with
// "+dirty" for uncommitted changes), the commit's time, Go version and
// platform. ldVersion is main.version, which the Makefile sets with -X
// from git describe; a go install build leaves it "dev" and is
// described by the module version Go embeds instead (a tag, or a
// pseudo-version that holds the commit).
func Build(ldVersion string) []slog.Attr {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		bi = nil
	}

	return describeBuild(ldVersion, bi)
}

// Version resolves the human-readable build version: ldVersion when the
// linker set a non-dev value, otherwise the Go module version embedded by
// `go install` (a tag or pseudo-version), falling back to "dev".
func Version(ldVersion string) string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		bi = nil
	}

	return resolveVersion(ldVersion, bi)
}

func resolveVersion(ldVersion string, bi *debug.BuildInfo) string {
	version := ldVersion
	if bi != nil {
		if v := bi.Main.Version; (version == "" || version == devVersion) && v != "" && v != "(devel)" {
			version = v
		}
	}

	if version == "" {
		return devVersion
	}

	return version
}

func describeBuild(ldVersion string, bi *debug.BuildInfo) []slog.Attr {
	version, goVersion := resolveVersion(ldVersion, bi), runtime.Version()

	var commit, built string

	if bi != nil {
		if bi.GoVersion != "" {
			goVersion = bi.GoVersion
		}

		commit, built = vcsStamp(bi.Settings)
	}

	attrs := []slog.Attr{slog.String("version", version)}

	if commit != "" {
		attrs = append(attrs, slog.String("commit", commit))
	}

	if built != "" {
		attrs = append(attrs, slog.String("built", built))
	}

	return append(attrs, slog.String("go", goVersion), slog.String("arch", runtime.GOOS+"/"+runtime.GOARCH))
}

// vcsStamp reads the commit Go stamped into a build made in a checkout:
// its first 12 hex digits, "+dirty" with uncommitted changes, and the
// commit's time.
func vcsStamp(settings []debug.BuildSetting) (commit, built string) {
	dirty := false

	for _, s := range settings {
		switch s.Key {
		case "vcs.revision":
			commit = s.Value[:min(len(s.Value), 12)]
		case "vcs.time":
			built = s.Value
		case "vcs.modified":
			dirty = s.Value == "true"
		}
	}

	if commit != "" && dirty {
		commit += "+dirty"
	}

	return commit, built
}

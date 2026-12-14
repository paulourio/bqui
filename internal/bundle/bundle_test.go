package bundle

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/appicon"
)

var fakeMachO = []byte{0xcf, 0xfa, 0xed, 0xfe, 'b', 'q', 'u', 'i'}

func TestShortVersion(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"1.2.3":                         "1.2.3",
		"v1.2.3":                        "1.2.3",
		"0.4.0-rc1":                     "0.4.0",
		"v0.4.0-rc1":                    "0.4.0",
		"190d644-dirty":                 "0.0.0",
		"1234567":                       "0.0.0",
		"dev":                           "0.0.0",
		"2":                             "2",
		"1.2.3-4-gabcdef0":              "1.2.3",
		"v0.0.0-20261207090000-abcdef1": "0.0.0",
	}

	for in, want := range cases {
		if got := (Info{Version: in}).Short(); got != want {
			t.Errorf("Short(%q) = %q, want %q", in, got, want)
		}
	}
}

// Build refuses a binary that is not Mach-O before it touches the output
// folder, which keeps an earlier bundle; a Mach-O binary is copied whole
// with the executable mode.
func TestBuildRefusesNonMachO(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "bqui.app")
	marker := filepath.Join(out, "Contents", "earlier")

	if err := os.MkdirAll(filepath.Dir(marker), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(marker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	info := Info{Name: "bqui", Exe: "bqui", ID: "x.y", Version: "1.0.0", MinOS: "26.0"}

	for _, body := range [][]byte{[]byte("#!/bin/sh\n"), fakeMachO[:3], nil} {
		bin := filepath.Join(dir, "bin")
		if err := os.WriteFile(bin, body, 0o755); err != nil {
			t.Fatal(err)
		}

		if err := Build(bin, out, "", info); err == nil || !strings.Contains(err.Error(), "not a Mach-O") {
			t.Errorf("Build(%q) = %v, want a refusal", body, err)
		}

		if _, err := os.Stat(marker); err != nil {
			t.Fatalf("Build(%q) touched the output folder: %v", body, err)
		}
	}

	// Control: a Mach-O binary.
	bin := filepath.Join(dir, "bin")
	payload := append(slices.Clone(fakeMachO), bytes.Repeat([]byte("bqui"), 1024)...)

	if err := os.WriteFile(bin, payload, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := Build(bin, out, "", info); err != nil {
		t.Fatal(err)
	}

	exe := filepath.Join(out, "Contents", "MacOS", "bqui")

	got, err := os.ReadFile(exe)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("bundled exe = %d bytes, %v; want the %d bytes of bin", len(got), err, len(payload))
	}

	st, err := os.Stat(exe)
	if err != nil {
		t.Fatal(err)
	}

	if st.Mode().Perm() != exePerm {
		t.Errorf("bundled exe mode = %v, want %v", st.Mode().Perm(), os.FileMode(exePerm))
	}

	if _, err := os.Stat(marker); err == nil {
		t.Error("the earlier bundle's files survived a successful Build")
	}
}

func TestRenderPlistEscapesXML(t *testing.T) {
	t.Parallel()

	out, err := RenderPlist(Info{
		Name:    "bqui & co",
		Exe:     "bqui",
		ID:      "io.github.paulourio.bqui",
		Version: "v1.2.3",
		MinOS:   "26.0",
	})
	if err != nil {
		t.Fatal(err)
	}

	s := string(out)
	if !strings.Contains(s, "<key>CFBundleName</key><string>bqui &amp; co</string>") {
		t.Fatalf("plist did not XML-escape name:\n%s", s)
	}

	if !strings.Contains(s, "<key>CFBundleShortVersionString</key><string>1.2.3</string>") {
		t.Fatalf("plist missing Short version:\n%s", s)
	}

	if !strings.Contains(s, "<key>BQUIBuild</key><string>v1.2.3</string>") {
		t.Fatalf("plist missing BQUIBuild:\n%s", s)
	}

	for _, want := range []string{
		"<key>CFBundleDocumentTypes</key>",
		"<string>public.folder</string>",
		"<string>public.sql</string>",
		"<key>LSHandlerRank</key><string>Alternate</string>",
		"<key>NSDocumentsFolderUsageDescription</key>",
		"<key>NSDesktopFolderUsageDescription</key>",
		"<key>NSDownloadsFolderUsageDescription</key>",
		"<key>NSNetworkVolumesUsageDescription</key>",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("plist missing %s:\n%s", want, s)
		}
	}
}

func TestRoot(t *testing.T) {
	t.Parallel()

	cases := []struct {
		in   string
		root string
		ok   bool
	}{
		{"/Users/u/Applications/bqui.app/Contents/MacOS/bqui", "/Users/u/Applications/bqui.app", true},
		{"/Applications/bqui.app/Contents/MacOS/bqui", "/Applications/bqui.app", true},
		{"/Users/u/go/bin/bqui", "", false},
		{"/tmp/.app/Contents/MacOS/bqui", "", false},
		{"/tmp/foo.app/Contents/Resources/bqui", "", false},
	}

	for _, tc := range cases {
		got, ok := Root(tc.in)
		if ok != tc.ok || got != tc.root {
			t.Errorf("Root(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.root, tc.ok)
		}
	}
}

func TestInstallCreateUpdateAndRejectSelf(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	src := filepath.Join(dir, "go-bin-bqui")
	v1 := append(slices.Clone(fakeMachO), []byte("-v1")...)

	if err := os.WriteFile(src, v1, 0o755); err != nil {
		t.Fatal(err)
	}

	appDir := filepath.Join(dir, "Applications", "bqui.app")
	if err := Install(src, appDir, DefaultInfo("v1.0.0")); err != nil {
		t.Fatalf("first Install: %v", err)
	}

	icns, err := os.ReadFile(filepath.Join(appDir, "Contents", "Resources", "AppIcon.icns"))
	if err != nil {
		t.Fatal(err)
	}

	if want, _ := appicon.ICNS(); !bytes.Equal(icns, want) {
		t.Error("AppIcon.icns differs from embedded icon")
	}

	gotExe, err := os.ReadFile(filepath.Join(appDir, "Contents", "MacOS", "bqui"))
	if err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(gotExe, v1) {
		t.Fatalf("installed exe = %q, want %q", gotExe, v1)
	}

	// Installing from inside the bundle over itself must fail.
	insideExe := filepath.Join(appDir, "Contents", "MacOS", "bqui")
	if err = Install(insideExe, appDir, DefaultInfo("v1.0.0")); err == nil {
		t.Fatal("Install from inside bundle succeeded unexpectedly")
	}

	// Updating in place preserves the bundle directory itself.
	beforeInfo, err := os.Stat(appDir)
	if err != nil {
		t.Fatal(err)
	}

	v2 := append(slices.Clone(fakeMachO), []byte("-v2-longer")...)
	if err = os.WriteFile(src, v2, 0o755); err != nil {
		t.Fatal(err)
	}

	if err = Install(src, appDir, DefaultInfo("v2.0.0")); err != nil {
		t.Fatalf("second Install: %v", err)
	}

	afterInfo, err := os.Stat(appDir)
	if err != nil {
		t.Fatal(err)
	}

	if !os.SameFile(beforeInfo, afterInfo) {
		t.Error("update replaced bundle directory instead of updating in place")
	}

	gotExe, err = os.ReadFile(insideExe)
	if err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(gotExe, v2) {
		t.Fatalf("updated exe = %q, want %q", gotExe, v2)
	}

	plist, err := os.ReadFile(filepath.Join(appDir, "Contents", "Info.plist"))
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(string(plist), "<key>BQUIBuild</key><string>v2.0.0</string>") {
		t.Fatalf("updated Info.plist missing v2.0.0:\n%s", plist)
	}
}

func TestSyncOnLaunchLifecycle(t *testing.T) {
	// Mutates env vars via t.Setenv; not parallel.
	t.Setenv(envSyncBundle, "")
	t.Setenv(envSynced, "")

	dir := t.TempDir()
	src := filepath.Join(dir, "bqui-src")
	v1 := append(slices.Clone(fakeMachO), []byte("-v1")...)

	if err := os.WriteFile(src, v1, 0o755); err != nil {
		t.Fatal(err)
	}

	appDir := filepath.Join(dir, "bqui.app")
	if err := Install(src, appDir, DefaultInfo("v1.0.0")); err != nil {
		t.Fatal(err)
	}

	bundleExe := filepath.Join(appDir, "Contents", "MacOS", "bqui")
	discard := slog.New(slog.DiscardHandler)

	// Unchanged source: no re-exec.
	execCalls := 0
	SyncOnLaunch(bundleExe, DefaultInfo("v1.0.0"), func(string, []string, []string) error {
		execCalls++

		return nil
	}, discard)

	if execCalls != 0 {
		t.Fatalf("unchanged source triggered %d execs, want 0", execCalls)
	}

	// Update source binary with a different size/content and newer mtime.
	v2 := append(slices.Clone(fakeMachO), []byte("-v2-upgraded")...)
	if err := os.WriteFile(src, v2, 0o755); err != nil {
		t.Fatal(err)
	}

	newer := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(src, newer, newer); err != nil {
		t.Fatal(err)
	}

	var gotArgv0 string
	var gotEnv []string

	SyncOnLaunch(bundleExe, DefaultInfo("v1.0.0"), func(argv0 string, _, envv []string) error {
		execCalls++
		gotArgv0 = argv0
		gotEnv = envv

		return nil
	}, discard)

	if execCalls != 1 || gotArgv0 != bundleExe {
		t.Fatalf("changed source: execCalls=%d argv0=%q, want 1, %q", execCalls, gotArgv0, bundleExe)
	}

	if !slices.Contains(gotEnv, envSyncBundle+"=1") {
		t.Fatalf("child env missing %s=1", envSyncBundle)
	}

	gotExe, err := os.ReadFile(bundleExe)
	if err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(gotExe, v2) {
		t.Fatalf("synced bundle exe = %q, want %q", gotExe, v2)
	}

	// Phase 2: newly re-execed binary sees BQUI_SYNC_BUNDLE=1, updates Info.plist
	// and install-source.json, sets BQUI_SYNCED=1, and does not re-exec.
	t.Setenv(envSyncBundle, "1")
	SyncOnLaunch(bundleExe, DefaultInfo("v2.0.0"), func(string, []string, []string) error {
		return errors.New("unexpected re-exec during phase 2")
	}, discard)

	if os.Getenv(envSyncBundle) != "" {
		t.Errorf("%s still set after phase 2", envSyncBundle)
	}

	if os.Getenv(envSynced) != "1" {
		t.Errorf("%s = %q, want 1", envSynced, os.Getenv(envSynced))
	}

	plist, err := os.ReadFile(filepath.Join(appDir, "Contents", "Info.plist"))
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(string(plist), "<key>BQUIBuild</key><string>v2.0.0</string>") {
		t.Fatalf("phase 2 Info.plist not updated:\n%s", plist)
	}

	// Next launch (with clean env) sees updated source metadata and does not sync.
	t.Setenv(envSynced, "")
	execCalls = 0
	SyncOnLaunch(bundleExe, DefaultInfo("v2.0.0"), func(string, []string, []string) error {
		execCalls++

		return nil
	}, discard)

	if execCalls != 0 {
		t.Fatalf("post-sync launch triggered %d execs, want 0", execCalls)
	}
}

func TestCheckSyncGuards(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	src := filepath.Join(dir, "bqui-src")

	if err := os.WriteFile(src, fakeMachO, 0o755); err != nil {
		t.Fatal(err)
	}

	appDir := filepath.Join(dir, "bqui.app")
	if err := Install(src, appDir, DefaultInfo("v1.0.0")); err != nil {
		t.Fatal(err)
	}

	bundleExe := filepath.Join(appDir, "Contents", "MacOS", "bqui")

	// Non-Mach-O replacement is rejected.
	if err := os.WriteFile(src, []byte("#!/bin/sh\necho hi\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	if _, need, err := checkSync(bundleExe, appDir); err == nil || need {
		t.Fatalf("non-Mach-O source: need=%v err=%v, want error", need, err)
	}

	// Missing source is a silent no-op.
	if err := os.Remove(src); err != nil {
		t.Fatal(err)
	}

	if _, need, err := checkSync(bundleExe, appDir); err != nil || need {
		t.Fatalf("missing source: need=%v err=%v, want (false, nil)", need, err)
	}

	// Oversized install-source.json hits the fsbound limit.
	metaPath := filepath.Join(appDir, "Contents", "Resources", sourceMetaFile)
	if err := os.Truncate(metaPath, maxSourceBytes+1); err != nil {
		t.Fatal(err)
	}

	if _, need, err := checkSync(bundleExe, appDir); err == nil || need {
		t.Fatalf("oversized metadata: need=%v err=%v, want error", need, err)
	}

	// Missing install-source.json (normal release bundle) is a silent no-op.
	if err := os.Remove(metaPath); err != nil {
		t.Fatal(err)
	}

	if _, need, err := checkSync(bundleExe, appDir); err != nil || need {
		t.Fatalf("release bundle without metadata: need=%v err=%v, want (false, nil)", need, err)
	}

	// Verify InstallSource JSON round-trip stays clean under limit.
	raw, err := json.Marshal(InstallSource{Path: "/tmp/x", Size: 42, ModTimeUnixNano: 123})
	if err != nil {
		t.Fatal(err)
	}

	if err = os.WriteFile(metaPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := readInstallSource(appDir)
	if err != nil || got.Path != "/tmp/x" || got.Size != 42 {
		t.Fatalf("readInstallSource = (%+v, %v)", got, err)
	}
}

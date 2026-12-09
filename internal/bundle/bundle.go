// Package bundle builds, installs, and syncs bqui.app bundles.
//
// tools/bundle uses Build to package release archives on any OS; cmd/bqui
// uses Install and SyncOnLaunch so a binary installed with `go install`
// can live in ~/Applications/bqui.app with its persistent Dock icon and
// stay up to date when `go install` replaces the source binary.
package bundle

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/appicon"
	"github.com/paulourio/bqui/internal/fsbound"
)

const (
	dirPerm  = 0o755
	exePerm  = 0o755
	filePerm = 0o644

	// DefaultName is the macOS bundle display name and executable name.
	DefaultName = "bqui"
	// DefaultID is bqui's CFBundleIdentifier.
	DefaultID = "io.github.paulourio.bqui"
	// DefaultMinOS is bqui's LSMinimumSystemVersion.
	DefaultMinOS = "26.0"

	sourceMetaFile = "install-source.json"
	// maxSourceBytes caps install-source.json reads.
	maxSourceBytes = 64 << 10

	// envSyncBundle tells a freshly re-execed bundle binary to finish
	// updating Info.plist, AppIcon.icns, and install-source.json.
	envSyncBundle = "BQUI_SYNC_BUNDLE"
	// envSynced guards against repeating self-sync within the same process.
	envSynced = "BQUI_SYNCED"
)

// Info describes the fields written into Contents/Info.plist and the
// app icon variant written into Contents/Resources/AppIcon.icns.
type Info struct {
	Name, Exe, ID, Version, MinOS string
	Icon                          appicon.Variant
}

// DefaultInfo returns Info populated with bqui's bundle defaults and version.
func DefaultInfo(version string) Info {
	if version == "" {
		version = "0.0.0"
	}

	return Info{
		Name:    DefaultName,
		Exe:     DefaultName,
		ID:      DefaultID,
		Version: version,
		MinOS:   DefaultMinOS,
	}
}

var numericVersion = regexp.MustCompile(`^(\d+(?:\.\d+){0,2})(?:[-+].*)?$`)

// Short is the numeric version macOS expects (1.2.3); development builds
// ("190d644-dirty") become 0.0.0 and keep the full string in BQUIBuild.
func (b Info) Short() string {
	v := strings.TrimPrefix(b.Version, "v")

	// A tagged release (1.2.3, 1.2.3-rc1, v1.2.3). Git hashes such as
	// 190d644-dirty fail because the hex digits run into letters.
	if m := numericVersion.FindStringSubmatch(v); m != nil && !looksLikeHash(v) {
		return m[1]
	}

	return "0.0.0"
}

// RenderPlist renders Contents/Info.plist for info with XML-escaped values.
func RenderPlist(info Info) ([]byte, error) {
	var buf bytes.Buffer

	writePair := func(key, val string) error {
		buf.WriteString("\t<key>")
		buf.WriteString(key)
		buf.WriteString("</key><string>")

		if err := xml.EscapeText(&buf, []byte(val)); err != nil {
			return err
		}

		buf.WriteString("</string>\n")

		return nil
	}

	buf.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleDevelopmentRegion</key><string>en</string>
`)

	short := info.Short()
	pairs := [][2]string{
		{"CFBundleDisplayName", info.Name},
		{"CFBundleExecutable", info.Exe},
		{"CFBundleIconFile", "AppIcon"},
		{"CFBundleIdentifier", info.ID},
		{"CFBundleInfoDictionaryVersion", "6.0"},
		{"CFBundleName", info.Name},
		{"CFBundlePackageType", "APPL"},
		{"CFBundleShortVersionString", short},
		{"CFBundleVersion", short},
		{"BQUIBuild", info.Version},
		{"LSApplicationCategoryType", "public.app-category.developer-tools"},
		{"LSMinimumSystemVersion", info.MinOS},
		{"NSDocumentsFolderUsageDescription", "bqui reads and saves SQL query folders you open in Documents."},
		{"NSDesktopFolderUsageDescription", "bqui reads and saves SQL query folders you open on the Desktop."},
		{"NSDownloadsFolderUsageDescription", "bqui reads and saves SQL query folders you open in Downloads."},
		{"NSNetworkVolumesUsageDescription", "bqui reads and saves SQL query folders you open on network volumes."},
	}

	for _, kv := range pairs {
		if err := writePair(kv[0], kv[1]); err != nil {
			return nil, err
		}
	}

	buf.WriteString(`	<key>CFBundleDocumentTypes</key>
	<array>
		<dict>
			<key>CFBundleTypeName</key><string>Folder</string>
			<key>CFBundleTypeRole</key><string>Viewer</string>
			<key>LSHandlerRank</key><string>Alternate</string>
			<key>LSItemContentTypes</key>
			<array>
				<string>public.folder</string>
			</array>
		</dict>
		<dict>
			<key>CFBundleTypeName</key><string>SQL Query</string>
			<key>CFBundleTypeRole</key><string>Editor</string>
			<key>LSHandlerRank</key><string>Alternate</string>
			<key>LSItemContentTypes</key>
			<array>
				<string>public.sql</string>
			</array>
			<key>CFBundleTypeExtensions</key>
			<array>
				<string>sql</string>
			</array>
		</dict>
	</array>
	<key>NSHighResolutionCapable</key><true/>
	<key>NSPrincipalClass</key><string>NSApplication</string>
	<key>NSSupportsAutomaticTermination</key><false/>
	<key>NSSupportsSuddenTermination</key><false/>
</dict>
</plist>
`)

	return buf.Bytes(), nil
}

// Build assembles a fresh .app bundle at out from bin, replacing any
// previous directory at out. notices, when non-empty, is copied into
// Contents/Resources.
func Build(bin, out, notices string, info Info) error {
	exe, err := os.ReadFile(bin)
	if err != nil {
		return err
	}

	if err := os.RemoveAll(out); err != nil {
		return err
	}

	contents := filepath.Join(out, "Contents")
	for _, d := range []string{"MacOS", "Resources"} {
		if err := os.MkdirAll(filepath.Join(contents, d), dirPerm); err != nil {
			return err
		}
	}

	if err := writeMetadata(contents, info, nil, false); err != nil {
		return err
	}

	if notices != "" {
		text, err := os.ReadFile(notices)
		if err != nil {
			return err
		}

		//nolint:gosec // G703: bundle files are written to caller-chosen output directory.
		if err := os.WriteFile(filepath.Join(contents, "Resources", filepath.Base(notices)), text, filePerm); err != nil {
			return err
		}
	}

	//nolint:gosec // G703: bundle executable is written to caller-chosen output directory.
	return os.WriteFile(filepath.Join(contents, "MacOS", info.Exe), exe, exePerm)
}

// InstallSource records the go-installed binary that populated a self-installed
// bqui.app bundle so future launches can detect upgrades in O(1) via stat.
type InstallSource struct {
	Path            string `json:"path"`
	Size            int64  `json:"size"`
	ModTimeUnixNano int64  `json:"mod_time_unix_nano"`
}

// DefaultInstallPath returns ~/Applications/bqui.app.
func DefaultInstallPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}

	return filepath.Join(home, "Applications", DefaultName+".app"), nil
}

// Install creates or updates a .app bundle at appDir from srcExe, recording
// srcExe in Contents/Resources/install-source.json for launch-time auto-sync.
// When appDir already exists, its files are replaced atomically in place so
// an existing Dock pin keeps pointing at the same bundle.
func Install(srcExe, appDir string, info Info) error {
	resolvedSrc, srcStat, err := resolveSourceBinary(srcExe)
	if err != nil {
		return err
	}

	absApp, err := filepath.Abs(appDir)
	if err != nil {
		return err
	}

	if insideDir(resolvedSrc, absApp) {
		return fmt.Errorf("already running inside %s; run --install-app from the installed binary instead", absApp)
	}

	src := &InstallSource{
		Path:            resolvedSrc,
		Size:            srcStat.Size(),
		ModTimeUnixNano: srcStat.ModTime().UnixNano(),
	}

	if err := os.MkdirAll(filepath.Dir(absApp), dirPerm); err != nil {
		return err
	}

	if _, statErr := os.Stat(absApp); statErr == nil {
		if err := updateExistingBundle(absApp, resolvedSrc, info, src); err != nil {
			return err
		}
	} else if errors.Is(statErr, os.ErrNotExist) {
		if err := createNewBundle(absApp, resolvedSrc, info, src); err != nil {
			return err
		}
	} else {
		return statErr
	}

	touchBundle(absApp)
	registerBundle(absApp)

	return nil
}

// Root returns the enclosing *.app directory when exePath has the form
// "<appDir>/Contents/MacOS/<exe>".
func Root(exePath string) (string, bool) {
	clean := filepath.Clean(exePath)
	macosDir := filepath.Dir(clean)

	if filepath.Base(macosDir) != "MacOS" {
		return "", false
	}

	contentsDir := filepath.Dir(macosDir)
	if filepath.Base(contentsDir) != "Contents" {
		return "", false
	}

	appDir := filepath.Dir(contentsDir)
	base := filepath.Base(appDir)
	if !strings.HasSuffix(base, ".app") || base == ".app" {
		return "", false
	}

	return appDir, true
}

// SyncOnLaunch keeps a self-installed bqui.app in sync with the source binary
// recorded in Contents/Resources/install-source.json. When the source binary
// changed since the last install or sync, it atomically clones the new binary
// into Contents/MacOS and invokes execFn to replace the current process in
// place; the re-execed binary then refreshes Info.plist, AppIcon.icns, and
// install-source.json before continuing launch.
//
// Any failure is logged and ignored so a launch is never blocked by sync.
func SyncOnLaunch(selfExe string, info Info, execFn func(argv0 string, argv, envv []string) error, log *slog.Logger) {
	if log == nil {
		log = slog.Default()
	}

	appDir, ok := Root(selfExe)
	if !ok {
		return
	}

	if os.Getenv(envSyncBundle) == "1" {
		finishSyncMetadata(appDir, info, log)

		return
	}

	if os.Getenv(envSynced) == "1" {
		return
	}

	src, needSync, err := checkSync(selfExe, appDir)
	if err != nil {
		log.Warn("checking installed bundle source", "err", err)

		return
	}

	if !needSync {
		return
	}

	if err := cloneOrCopyAtomic(src.Path, selfExe); err != nil {
		log.Warn("updating bundle binary from source", "src", src.Path, "err", err)

		return
	}

	env := withEnv(os.Environ(), envSyncBundle, "1")
	if err := execFn(selfExe, os.Args, env); err != nil {
		log.Warn("re-executing updated bundle binary", "err", err)
	}
}

func finishSyncMetadata(appDir string, info Info, log *slog.Logger) {
	_ = os.Unsetenv(envSyncBundle)
	_ = os.Setenv(envSynced, "1")

	src, err := readInstallSource(appDir)
	if err != nil {
		log.Warn("reading bundle source metadata after sync", "err", err)

		return
	}

	if st, err := os.Stat(src.Path); err == nil && st.Mode().IsRegular() {
		src.Size = st.Size()
		src.ModTimeUnixNano = st.ModTime().UnixNano()
	}

	if err := writeMetadata(filepath.Join(appDir, "Contents"), info, &src, true); err != nil {
		log.Warn("refreshing bundle metadata after sync", "err", err)

		return
	}

	touchBundle(appDir)
	registerBundle(appDir)
}

func checkSync(selfExe, appDir string) (InstallSource, bool, error) {
	src, err := readInstallSource(appDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return InstallSource{}, false, nil
		}

		return InstallSource{}, false, err
	}

	if src.Path == "" {
		return InstallSource{}, false, nil
	}

	srcStat, err := os.Stat(src.Path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return InstallSource{}, false, nil
		}

		return InstallSource{}, false, err
	}

	if !srcStat.Mode().IsRegular() || srcStat.Mode()&0o111 == 0 {
		return InstallSource{}, false, nil
	}

	if selfStat, err := os.Stat(selfExe); err == nil && os.SameFile(srcStat, selfStat) {
		return InstallSource{}, false, nil
	}

	if srcStat.Size() == src.Size && srcStat.ModTime().UnixNano() == src.ModTimeUnixNano {
		return InstallSource{}, false, nil
	}

	if !isMachO(src.Path) {
		return InstallSource{}, false, fmt.Errorf("source %s is not a Mach-O executable", src.Path)
	}

	return src, true, nil
}

func readInstallSource(appDir string) (InstallSource, error) {
	path := filepath.Join(appDir, "Contents", "Resources", sourceMetaFile)

	raw, err := fsbound.ReadFile(path, maxSourceBytes)
	if err != nil {
		return InstallSource{}, err
	}

	var src InstallSource
	if err := json.Unmarshal(raw, &src); err != nil {
		return InstallSource{}, fmt.Errorf("parsing %s: %w", sourceMetaFile, err)
	}

	return src, nil
}

func resolveSourceBinary(srcExe string) (string, os.FileInfo, error) {
	if srcExe == "" {
		return "", nil, errors.New("source executable path is empty")
	}

	resolved, err := filepath.EvalSymlinks(srcExe)
	if err != nil {
		return "", nil, err
	}

	resolved, err = filepath.Abs(resolved)
	if err != nil {
		return "", nil, err
	}

	st, err := os.Stat(resolved)
	if err != nil {
		return "", nil, err
	}

	if !st.Mode().IsRegular() {
		return "", nil, fmt.Errorf("%s is not a regular file", resolved)
	}

	if st.Mode()&0o111 == 0 {
		return "", nil, fmt.Errorf("%s is not executable", resolved)
	}

	return resolved, st, nil
}

func insideDir(path, dir string) bool {
	if resolvedDir, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolvedDir
	}

	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}

	return rel == "." || (!strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != "..")
}

func createNewBundle(appDir, srcExe string, info Info, src *InstallSource) error {
	stage, err := os.MkdirTemp(filepath.Dir(appDir), ".bqui.app.tmp-*")
	if err != nil {
		return err
	}

	ok := false
	defer func() {
		if !ok {
			_ = os.RemoveAll(stage)
		}
	}()

	if err := os.Chmod(stage, dirPerm); err != nil {
		return err
	}

	contents := filepath.Join(stage, "Contents")
	for _, d := range []string{"MacOS", "Resources"} {
		if err := os.MkdirAll(filepath.Join(contents, d), dirPerm); err != nil {
			return err
		}
	}

	if err := writeMetadata(contents, info, src, false); err != nil {
		return err
	}

	if err := cloneOrCopyAtomic(srcExe, filepath.Join(contents, "MacOS", info.Exe)); err != nil {
		return err
	}

	if err := os.Rename(stage, appDir); err != nil {
		return err
	}

	ok = true

	return nil
}

func updateExistingBundle(appDir, srcExe string, info Info, src *InstallSource) error {
	contents := filepath.Join(appDir, "Contents")
	for _, d := range []string{"MacOS", "Resources"} {
		if err := os.MkdirAll(filepath.Join(contents, d), dirPerm); err != nil {
			return err
		}
	}

	if err := cloneOrCopyAtomic(srcExe, filepath.Join(contents, "MacOS", info.Exe)); err != nil {
		return err
	}

	return writeMetadata(contents, info, src, true)
}

func writeMetadata(contents string, info Info, src *InstallSource, atomic bool) error {
	write := func(path string, data []byte) error {
		if atomic {
			return writeFileAtomic(path, data, filePerm)
		}

		return os.WriteFile(path, data, filePerm)
	}

	plist, err := RenderPlist(info)
	if err != nil {
		return err
	}

	if err = write(filepath.Join(contents, "Info.plist"), plist); err != nil {
		return err
	}

	if err = write(filepath.Join(contents, "PkgInfo"), []byte("APPL????")); err != nil {
		return err
	}

	icns, err := appicon.ICNSFor(info.Icon)
	if err != nil {
		return err
	}

	if err = write(filepath.Join(contents, "Resources", "AppIcon.icns"), icns); err != nil {
		return err
	}

	if src != nil {
		var raw []byte
		if raw, err = json.MarshalIndent(src, "", "  "); err != nil {
			return err
		}

		raw = append(raw, '\n')
		if err = write(filepath.Join(contents, "Resources", sourceMetaFile), raw); err != nil {
			return err
		}
	}

	return nil
}

func writeFileAtomic(dst string, data []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(dst), "."+filepath.Base(dst)+".tmp-*")
	if err != nil {
		return err
	}

	tmpPath := tmp.Name()
	ok := false

	defer func() {
		if !ok {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		return err
	}

	if err := tmp.Chmod(perm); err != nil {
		return err
	}

	if err := tmp.Close(); err != nil {
		return err
	}

	if err := os.Rename(tmpPath, dst); err != nil {
		return err
	}

	ok = true

	return nil
}

func cloneOrCopyAtomic(src, dst string) error {
	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return err
	}

	tmpPath := filepath.Join(filepath.Dir(dst), "."+filepath.Base(dst)+".tmp-"+hex.EncodeToString(rnd[:]))
	ok := false

	defer func() {
		if !ok {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := cloneFile(src, tmpPath); err != nil {
		if err := copyFile(src, tmpPath); err != nil {
			return err
		}
	}

	if err := os.Chmod(tmpPath, exePerm); err != nil {
		return err
	}

	if err := os.Rename(tmpPath, dst); err != nil {
		return err
	}

	ok = true

	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_EXCL, exePerm)
	if err != nil {
		return err
	}

	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()

		return err
	}

	return out.Close()
}

func touchBundle(appDir string) {
	now := time.Now()
	_ = os.Chtimes(appDir, now, now)
}

func withEnv(base []string, key, val string) []string {
	prefix := key + "="
	out := make([]string, 0, len(base)+1)
	replaced := false

	for _, kv := range base {
		if strings.HasPrefix(kv, prefix) {
			out = append(out, prefix+val)
			replaced = true
		} else {
			out = append(out, kv)
		}
	}

	if !replaced {
		out = append(out, prefix+val)
	}

	return out
}

// looksLikeHash reports a git describe --always hash (7+ hex digits).
func looksLikeHash(v string) bool {
	head, _, _ := strings.Cut(v, "-")
	if len(head) < 7 {
		return false
	}

	for _, r := range head {
		if !strings.ContainsRune("0123456789abcdef", r) {
			return false
		}
	}

	return true
}

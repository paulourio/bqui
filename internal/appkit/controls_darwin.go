//go:build darwin

package appkit

import (
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/paulourio/bqui/internal/objc"
)

const segmentSwitchTrackingSelectOne uint64 = 0

// Segmented is an NSSegmentedControl with Go callbacks.
type Segmented struct {
	View objc.ID
}

// NewSegmented creates a select-one segmented control.
func NewSegmented(labels []string, onChange func(index int)) *Segmented {
	s := &Segmented{}
	s.View = objc.Msg(objc.New("NSSegmentedControl"), "autorelease") // see the package doc on ownership
	objc.Msg(s.View, "setSegmentCount:", int64(len(labels)))
	objc.Msg(s.View, "setTrackingMode:", segmentSwitchTrackingSelectOne)
	FitUIFont(s.View)

	for i, l := range labels {
		objc.Msg(s.View, "setLabel:forSegment:", nsString(l), int64(i))
		objc.Msg(s.View, "setWidth:forSegment:", segmentWidth(l), int64(i))
		objc.Msg(s.View, "setEnabled:forSegment:", true, int64(i))
	}

	objc.Msg(s.View, "setTarget:", objc.TargetFor(s.View, func(objc.ID) { onChange(s.Selected()) }))
	objc.Msg(s.View, "setAction:", objc.Sel(objc.ActionSelector))
	objc.Msg(s.View, "sizeToFit")
	s.Select(0)

	return s
}

// ResetWidths sizes every segment for its label at the current interface
// font size, as NewSegmented does, and resizes the control to fit. Unlike
// RescaleView's scaling, which rounds up at each step, the widths come
// back the same after a round trip through other sizes.
func (s *Segmented) ResetWidths() {
	for i := range s.SegmentCount() {
		objc.Msg(s.View, "setWidth:forSegment:", segmentWidth(s.SegmentLabel(i)), int64(i))
	}

	s.SizeToFit()
}

// segmentWidth sizes a segment for its label (explicit widths render every
// segment reliably; auto widths left later segments blank on macOS 26).
func segmentWidth(label string) float64 {
	const perChar, padding, minWidth = 7.5, 24.0, 64.0

	return max(minWidth, float64(len([]rune(label)))*UISize(perChar)+padding)
}

// SetLabels replaces the segments with labels, all enabled, sized as
// NewSegmented sizes them; the caller selects one and fits the widths.
func (s *Segmented) SetLabels(labels []string) {
	objc.Msg(s.View, "setSegmentCount:", int64(len(labels)))

	for i, l := range labels {
		objc.Msg(s.View, "setLabel:forSegment:", nsString(l), int64(i))
		objc.Msg(s.View, "setWidth:forSegment:", segmentWidth(l), int64(i))
		objc.Msg(s.View, "setEnabled:forSegment:", true, int64(i))
	}

	s.SizeToFit()
}

// SetRounded uses the classic rounded style. The automatic style draws no
// unselected labels in inspector panes on macOS 26.
func (s *Segmented) SetRounded() {
	const segmentStyleRounded = int64(1)

	objc.Msg(s.View, "setSegmentStyle:", segmentStyleRounded)
}

// Selected returns the selected segment index (-1 when none).
func (s *Segmented) Selected() int {
	return int(objc.Send[int64](s.View, "selectedSegment"))
}

// Select selects a segment without firing the callback.
func (s *Segmented) Select(i int) {
	objc.Msg(s.View, "setSelectedSegment:", int64(i))
}

// SetEnabled enables or disables one segment.
func (s *Segmented) SetEnabled(i int, enabled bool) {
	objc.Msg(s.View, "setEnabled:forSegment:", enabled, int64(i))
}

// Enabled reports whether segment i is enabled.
func (s *Segmented) Enabled(i int) bool {
	return objc.Send[bool](s.View, "isEnabledForSegment:", int64(i))
}

// SegmentCount returns the number of segments.
func (s *Segmented) SegmentCount() int {
	if s == nil || s.View == objc.Nil {
		return 0
	}

	n := int(objc.Send[int64](s.View, "segmentCount"))
	if n < 0 {
		return 0
	}

	return n
}

// SegmentLabel returns the label of segment i ("" if out of range).
func (s *Segmented) SegmentLabel(i int) string {
	if i < 0 || i >= s.SegmentCount() {
		return ""
	}

	return objc.GoString(objc.Msg(s.View, "labelForSegment:", int64(i)))
}

// SegmentWidth returns the configured width of segment i (0 if auto-sized or out of range).
func (s *Segmented) SegmentWidth(i int) float64 {
	if i < 0 || i >= s.SegmentCount() {
		return 0
	}

	return objc.Send[float64](s.View, "widthForSegment:", int64(i))
}

// SetSegmentLabel sets the label of segment i.
func (s *Segmented) SetSegmentLabel(i int, label string) {
	if i < 0 || i >= s.SegmentCount() {
		return
	}

	objc.Msg(s.View, "setLabel:forSegment:", nsString(label), int64(i))
}

// SetFont sets the segmented control font to the system font at pointSize.
func (s *Segmented) SetFont(pointSize float64) {
	if s == nil || s.View == objc.Nil || pointSize <= 0 {
		return
	}

	objc.Msg(s.View, "setFont:", objc.Msg(objc.Cls("NSFont"), "systemFontOfSize:", UISize(pointSize)))
}

// SizeToFit resizes the segmented control to fit its segments and invalidates
// its intrinsic content size.
func (s *Segmented) SizeToFit() {
	if s == nil || s.View == objc.Nil {
		return
	}

	objc.Msg(s.View, "sizeToFit")
	objc.Msg(s.View, "invalidateIntrinsicContentSize")
}

// ChromeWidth is what the control adds around its segments once sized to
// fit (border and dividers): its frame width minus the segment widths. A
// row of segments fits a width w when their sum plus ChromeWidth is at
// most w.
func (s *Segmented) ChromeWidth() float64 {
	if s == nil || s.View == objc.Nil {
		return 0
	}

	w := ViewBounds(s.View).Size.Width
	for i := range s.SegmentCount() {
		w -= s.SegmentWidth(i)
	}

	return max(w, 0)
}

// MeasureWidths measures each label with the control's font and returns
// per-segment widths max(minWidth, ceil(textWidth)+padding).
func (s *Segmented) MeasureWidths(labels []string, padding, minWidth float64) []float64 {
	if s == nil || s.View == objc.Nil {
		return nil
	}

	font := objc.Msg(s.View, "font")
	widths := make([]float64, len(labels))

	for i, lbl := range labels {
		textW := measureStringWithFont(lbl, font).Width
		widths[i] = max(minWidth, math.Ceil(textW)+padding)
	}

	return widths
}

// FitWidths measures each segment label with the control's font, sets each
// segment width to max(minWidth, ceil(textWidth)+padding), and calls SizeToFit.
func (s *Segmented) FitWidths(padding, minWidth float64) {
	n := s.SegmentCount()
	if n <= 0 {
		return
	}

	font := objc.Msg(s.View, "font")
	for i := range n {
		textW := measureStringWithFont(s.SegmentLabel(i), font).Width
		w := max(minWidth, math.Ceil(textW)+padding)
		objc.Msg(s.View, "setWidth:forSegment:", w, int64(i))
	}

	s.SizeToFit()
}

// VisibleSegmentRects returns one flipped window.contentView rectangle per
// segment (a zero Rect for any segment that is hidden or off-screen).
// Auto-sized segments (width == 0) evenly divide the remaining control width.
func (s *Segmented) VisibleSegmentRects(window objc.ID) []Rect {
	if s == nil || s.View == objc.Nil || window == objc.Nil {
		return nil
	}

	n := s.SegmentCount()
	if n <= 0 {
		return nil
	}

	out := make([]Rect, n)
	if !IsVisible(s.View) || objc.Msg(s.View, "window") != window {
		return out
	}

	bounds := ViewBounds(s.View)
	if bounds.Size.Width <= 0 || bounds.Size.Height <= 0 {
		return out
	}

	widths, totalW := s.resolvedSegmentWidths(n, bounds.Size.Width)
	x := bounds.Origin.X + max((bounds.Size.Width-totalW)/2, 0)

	for i, w := range widths {
		local := MakeRect(x, bounds.Origin.Y, w, bounds.Size.Height)
		x += w

		if r, ok := ViewSubrectInContent(window, s.View, local); ok {
			out[i] = r
		}
	}

	return out
}

func (s *Segmented) resolvedSegmentWidths(n int, boundsWidth float64) (widths []float64, total float64) {
	widths = make([]float64, n)

	var (
		explicitSum float64
		autoCount   int
	)

	for i := range n {
		w := s.SegmentWidth(i)
		widths[i] = w

		if w > 0 {
			explicitSum += w
		} else {
			autoCount++
		}
	}

	if autoCount > 0 {
		autoWidth := max(0.0, boundsWidth-explicitSum) / float64(autoCount)
		for i, w := range widths {
			if w <= 0 {
				widths[i] = autoWidth
			}
		}

		return widths, explicitSum + float64(autoCount)*autoWidth
	}

	return widths, explicitSum
}

// NewSearchField creates an NSSearchField that calls onChange as the user types.
func NewSearchField(placeholder string, onChange func(text string)) objc.ID {
	f := objc.Msg(objc.New("NSSearchField"), "autorelease") // see the package doc on ownership
	objc.Msg(f, "setPlaceholderString:", objc.String(placeholder))
	objc.Msg(f, "setSendsSearchStringImmediately:", true)
	FitUIFont(f)
	objc.Msg(f, "setTarget:", objc.TargetFor(f, func(sender objc.ID) {
		onChange(objc.GoString(objc.Msg(sender, "stringValue")))
	}))
	objc.Msg(f, "setAction:", objc.Sel(objc.ActionSelector))

	return f
}

// BoldLabel creates a label with the bold system font.
func BoldLabel(text string, pointSize float64) objc.ID {
	l := Label(text, 0)
	objc.Msg(l, "setFont:", objc.Msg(objc.Cls("NSFont"), "boldSystemFontOfSize:", UISize(pointSize)))

	return l
}

// SecondaryLabel creates a dimmed label.
func SecondaryLabel(text string) objc.ID {
	l := Label(text, 0)
	objc.Msg(l, "setTextColor:", objc.Msg(objc.Cls("NSColor"), "secondaryLabelColor"))

	return l
}

// CopyToPasteboard places s on the general pasteboard as plain text,
// preserving interior NUL bytes and replacing invalid UTF-8 with U+FFFD.
func CopyToPasteboard(s string) {
	NewPasteText(s).Copy()
}

// PasteboardString returns the general pasteboard's plain text, interior
// NULs included ("" if none). Text over MaxPasteboardBytes in UTF-8, which
// any app can put there, gives "" and a warning instead of a copy on the
// main thread. Main thread.
func PasteboardString() string {
	var out string

	objc.WithPool(func() {
		pb := objc.Msg(objc.Cls("NSPasteboard"), "generalPasteboard")

		s := objc.Msg(pb, "stringForType:", objc.String("public.utf8-plain-text"))
		if s == objc.Nil {
			return
		}

		// Each UTF-16 unit takes at least one UTF-8 byte: a cheap bound
		// before the conversion copies the text.
		if n := objc.Send[uint64](s, "length"); n > pasteboardLimit {
			warnPasteboardText(n)

			return
		}

		d := objc.Msg(s, "dataUsingEncoding:allowLossyConversion:", nsUTF8StringEncoding, true)
		if d == objc.Nil {
			return
		}

		n := objc.Send[uint64](d, "length")
		if n > pasteboardLimit {
			warnPasteboardText(n)

			return
		}

		out = string(dataBytes(d, n))
	})

	return out
}

// nsUTF8StringEncoding is NSUTF8StringEncoding.
const nsUTF8StringEncoding uint64 = 4

// pasteboardLimit is MaxPasteboardBytes (tests lower it); pasteWarnOut
// takes the warnings of PasteboardString and PasteboardData.
var (
	pasteboardLimit uint64    = MaxPasteboardBytes
	pasteWarnOut    io.Writer = os.Stderr
)

func warnPasteboardText(n uint64) {
	_, _ = fmt.Fprintf(pasteWarnOut, "bqui: appkit: pasteboard text exceeds cap (%d > %d bytes, MaxPasteboardBytes)\n", n, pasteboardLimit)
}

// OpenURL opens url with the default handler (browser for https).
func OpenURL(url string) bool {
	u := objc.Msg(objc.Cls("NSURL"), "URLWithString:", nsString(url))
	if u == objc.Nil {
		return false
	}

	return objc.Send[bool](objc.Msg(objc.Cls("NSWorkspace"), "sharedWorkspace"), "openURL:", u)
}

// OpenFileWith opens the file at path in the app with bundle ID bundleID
// or, when no such app is installed, in the file's default app. It
// returns the app's name, whether it is the bundleID app, and false when
// no app opens the file. The app launches in the background: a failure
// to launch is the system's to report.
func OpenFileWith(path, bundleID string) (name string, preferred, ok bool) {
	ws := objc.Msg(objc.Cls("NSWorkspace"), "sharedWorkspace")
	url := fileURL(path)
	if url == objc.Nil {
		return "", false, false
	}

	app := objc.Msg(ws, "URLForApplicationWithBundleIdentifier:", nsString(bundleID))
	preferred = app != objc.Nil

	if !preferred {
		if app = objc.Msg(ws, "URLForApplicationToOpenURL:", url); app == objc.Nil {
			return "", false, false
		}
	}

	config := objc.Msg(objc.Cls("NSWorkspaceOpenConfiguration"), "configuration")
	objc.Msg(ws, "openURLs:withApplicationAtURL:configuration:completionHandler:", objc.Array(url), app, config, objc.Nil)

	fm := objc.Msg(objc.Cls("NSFileManager"), "defaultManager")
	name = objc.GoString(objc.Msg(fm, "displayNameAtPath:", objc.Msg(app, "path")))

	return strings.TrimSuffix(name, ".app"), preferred, true
}

// SetHidden hides or shows a view.
func SetHidden(v objc.ID, hidden bool) {
	objc.Msg(v, "setHidden:", hidden)
}

// SetAlpha sets a view's opacity, 0 to 1; its subviews fade with it.
func SetAlpha(v objc.ID, alpha float64) { objc.Msg(v, "setAlphaValue:", alpha) }

// Alpha is a view's opacity (smoke checks).
func Alpha(v objc.ID) float64 { return objc.Send[float64](v, "alphaValue") }

const modalResponseOK int64 = 1

// SaveFile runs a save panel and returns the chosen path.
func SaveFile(title, defaultName string) (string, bool) { return SaveFileIn(title, "", defaultName) }

func fileURL(path string) objc.ID {
	if path == "" || strings.IndexByte(path, 0) >= 0 {
		return objc.Nil
	}

	return objc.Msg(objc.Cls("NSURL"), "fileURLWithPath:", nsString(path))
}

// SaveFileIn runs a save panel starting in dir ("" = last used).
func SaveFileIn(title, dir, defaultName string) (string, bool) {
	panel := newSavePanel(title, dir, defaultName)

	if objc.Send[int64](panel, "runModal") != modalResponseOK {
		return "", false
	}

	return objc.GoString(objc.Msg(objc.Msg(panel, "URL"), "path")), true
}

// newSavePanel builds a save panel suggesting defaultName. When the name
// has an extension, the panel shows it and keeps it: the save panel
// otherwise hides a known extension whenever Finder hides extensions, so
// "results.csv" reads "results". The file type comes from the extension,
// so a name typed without one gets it back; the user may still hide it
// with the panel's Hide extension box.
func newSavePanel(title, dir, defaultName string) objc.ID {
	panel := objc.Msg(objc.Cls("NSSavePanel"), "savePanel")
	objc.Msg(panel, "setTitle:", nsString(title))
	objc.Msg(panel, "setCanCreateDirectories:", true)

	if u := fileURL(dir); u != objc.Nil {
		objc.Msg(panel, "setDirectoryURL:", u)
	}

	if ext := strings.TrimPrefix(filepath.Ext(defaultName), "."); ext != "" {
		if t := objc.Msg(objc.Cls("UTType"), "typeWithFilenameExtension:", nsString(ext)); t != objc.Nil {
			objc.Msg(panel, "setAllowedContentTypes:", objc.Array(t))
		}

		objc.Msg(panel, "setCanSelectHiddenExtension:", true)
		objc.Msg(panel, "setExtensionHidden:", false)
	}

	// The name goes last: setting the file type or the extension's
	// visibility rewrites the name field.
	objc.Msg(panel, "setNameFieldStringValue:", nsString(defaultName))

	return panel
}

// OpenFolder runs an open panel for choosing a single directory.
func OpenFolder(title, dir string) (string, bool) {
	panel := objc.Msg(objc.Cls("NSOpenPanel"), "openPanel")
	objc.Msg(panel, "setTitle:", nsString(title))
	objc.Msg(panel, "setCanChooseFiles:", false)
	objc.Msg(panel, "setCanChooseDirectories:", true)
	objc.Msg(panel, "setCanCreateDirectories:", true)
	objc.Msg(panel, "setAllowsMultipleSelection:", false)

	if u := fileURL(dir); u != objc.Nil {
		objc.Msg(panel, "setDirectoryURL:", u)
	}

	if objc.Send[int64](panel, "runModal") != modalResponseOK {
		return "", false
	}

	return objc.GoString(objc.Msg(objc.Msg(panel, "URL"), "path")), true
}

// NoteRecentDocumentURL registers path with macOS's shared NSDocumentController
// so Dock recents list opened folders natively.
func NoteRecentDocumentURL(path string) {
	u := fileURL(path)
	if u == objc.Nil {
		return
	}

	dc := objc.Msg(objc.Cls("NSDocumentController"), "sharedDocumentController")
	if dc != objc.Nil {
		objc.Msg(dc, "noteNewRecentDocumentURL:", u)
	}
}

// ClearRecentDocuments clears macOS's NSDocumentController recent items list.
func ClearRecentDocuments() {
	dc := objc.Msg(objc.Cls("NSDocumentController"), "sharedDocumentController")
	if dc != objc.Nil {
		objc.Msg(dc, "clearRecentDocuments:", objc.Nil)
	}
}

// SetWindowRepresentedPath sets window's representedURL for the native macOS
// titlebar proxy icon and ⌘-click path menu ("" clears representedURL).
func SetWindowRepresentedPath(window objc.ID, path string) {
	if window == objc.Nil {
		return
	}

	var u objc.ID
	if path != "" {
		u = fileURL(path)
	}

	objc.Msg(window, "setRepresentedURL:", u)
}

// WindowRepresentedPath returns the filesystem path of window's representedURL
// ("" when unset; tests and smoke checks).
func WindowRepresentedPath(window objc.ID) string {
	if window == objc.Nil {
		return ""
	}

	u := objc.Msg(window, "representedURL")
	if u == objc.Nil {
		return ""
	}

	return objc.GoString(objc.Msg(u, "path"))
}

// OpenFile runs an open panel for one file with one of the extensions.
func OpenFile(title, dir string, extensions ...string) (string, bool) {
	panel := objc.Msg(objc.Cls("NSOpenPanel"), "openPanel")
	objc.Msg(panel, "setTitle:", nsString(title))
	objc.Msg(panel, "setCanChooseFiles:", true)
	objc.Msg(panel, "setCanChooseDirectories:", false)
	objc.Msg(panel, "setAllowsMultipleSelection:", false)

	if u := fileURL(dir); u != objc.Nil {
		objc.Msg(panel, "setDirectoryURL:", u)
	}

	if len(extensions) > 0 {
		types := make([]objc.ID, 0, len(extensions))

		for _, ext := range extensions {
			if t := objc.Msg(objc.Cls("UTType"), "typeWithFilenameExtension:", nsString(ext)); t != objc.Nil {
				types = append(types, t)
			}
		}

		if len(types) > 0 {
			objc.Msg(panel, "setAllowedContentTypes:", objc.Array(types...))
		}
	}

	if objc.Send[int64](panel, "runModal") != modalResponseOK {
		return "", false
	}

	return objc.GoString(objc.Msg(objc.Msg(panel, "URL"), "path")), true
}

// Alert buttons returned by Confirm (first, second, third button).
const (
	AlertFirst  = 1000
	AlertSecond = 1001
	AlertThird  = 1002
)

// Confirm runs a modal alert and returns which button was clicked
// (AlertFirst, AlertSecond, ...). The first button is the default.
func Confirm(message, info string, buttons ...string) int {
	alert := objc.New("NSAlert")
	defer objc.Release(alert)

	objc.Msg(alert, "setMessageText:", nsString(message))
	objc.Msg(alert, "setInformativeText:", nsString(info))

	for _, b := range buttons {
		objc.Msg(alert, "addButtonWithTitle:", nsString(b))
	}

	return int(objc.Send[int64](alert, "runModal"))
}

// RevealInFinder selects a file in a Finder window.
func RevealInFinder(path string) {
	u := fileURL(path)
	if u == objc.Nil {
		return
	}

	ws := objc.Msg(objc.Cls("NSWorkspace"), "sharedWorkspace")
	objc.Msg(ws, "activateFileViewerSelectingURLs:", objc.Array(u))
}

// SetWindowDocument sets the window title and subtitle and the edited dot
// in the close button. AppKit lists the window in the Window menu as
// "title (subtitle)". italic draws the title in italics (a draft not saved
// yet); the Window menu and Mission Control still show it upright.
//
// AppKit has no API for an italic title. The title is a text field in the
// toolbar's title view (_NSToolbarTitleField on macOS 27), and AppKit sets
// its font again when the title or the subtitle changes (measured on the
// Mini: a key change or a resize keeps it). So the font is set after each
// call and once more on the next turn of the run loop.
func SetWindowDocument(window objc.ID, title, subtitle string, edited, italic bool) {
	objc.Msg(window, "setTitle:", nsString(title))
	objc.Msg(window, "setSubtitle:", nsString(subtitle))
	objc.Msg(window, "setDocumentEdited:", edited)

	setTitleItalic(window, title, italic)

	objc.Retain(window)
	After(0, func() {
		defer objc.Release(window)

		if objc.GoString(objc.Msg(window, "title")) == title {
			setTitleItalic(window, title, italic)
		}
	})
}

// setTitleItalic sets the font of window's title field in italics or
// upright. It does nothing when it finds no field showing title.
func setTitleItalic(window objc.ID, title string, italic bool) {
	if tf := titleField(window, title); tf != objc.Nil {
		setItalic(tf, italic)
	}
}

// TitleItalic reports whether window's title is drawn in italics; found is
// false when no title field shows its title (smoke checks).
func TitleItalic(window objc.ID) (italic, found bool) {
	tf := titleField(window, objc.GoString(objc.Msg(window, "title")))
	if tf == objc.Nil {
		return false, false
	}

	return FontIsItalic(objc.Msg(tf, "font")), true
}

// titleField finds the text field that shows title in window's title bar:
// a depth-first walk of the frame view that skips the content view.
func titleField(window objc.ID, title string) objc.ID {
	content := objc.Msg(window, "contentView")
	if content == objc.Nil || title == "" {
		return objc.Nil
	}

	textField := objc.Cls("NSTextField")

	var walk func(v objc.ID) objc.ID

	walk = func(v objc.ID) objc.ID {
		if v == content {
			return objc.Nil
		}

		if objc.Send[bool](v, "isKindOfClass:", textField) && objc.GoString(objc.Msg(v, "stringValue")) == title {
			return v
		}

		for _, sub := range objc.ArrayItems(objc.Msg(v, "subviews")) {
			if tf := walk(sub); tf != objc.Nil {
				return tf
			}
		}

		return objc.Nil
	}

	return walk(objc.Msg(content, "superview"))
}

const promptFieldWidth = 280.0

// Prompt asks for one line of text (OK/Cancel); ok is false on Cancel.
func Prompt(message, info, value string) (text string, ok bool) {
	return runPrompt(message, info, value, nil)
}

// PromptFocus reports, from inside a real prompt, whether its text field
// has keyboard focus and how much of value is selected, then cancels the
// prompt (smoke checks).
func PromptFocus(value string) (focused bool, selected uint64) {
	runPrompt("Prompt focus check", "", value, func(window, field objc.ID) {
		focused, selected = fieldFocus(window, field)
		objc.Msg(objc.Msg(objc.Cls("NSApplication"), "sharedApplication"), "abortModal")
	})

	return focused, selected
}

// PromptSteps runs a real prompt with value and calls each step in its own
// pass of the modal run loop, then cancels the prompt (smoke checks). The
// step targets are not released: smoke checks call this a few times.
func PromptSteps(value string, steps ...func(window, field objc.ID)) {
	modes := objc.Array(objc.String("NSModalPanelRunLoopMode"), objc.String("kCFRunLoopDefaultMode"))

	runPrompt("Prompt check", "", value, func(window, field objc.ID) {
		var step func(i int)

		step = func(i int) {
			if i == len(steps) {
				objc.Msg(objc.Msg(objc.Cls("NSApplication"), "sharedApplication"), "abortModal")

				return
			}

			steps[i](window, field)

			next := objc.NewTarget(func(objc.ID) { step(i + 1) })
			objc.Msg(next, "performSelector:withObject:afterDelay:inModes:", objc.Sel(objc.ActionSelector), objc.Nil, promptStepDelay, modes)
			objc.Release(next) // the run loop retains it until it fires
		}

		step(0)
	})
}

// promptStepDelay separates PromptSteps' steps (seconds).
const promptStepDelay = 0.3

// runPrompt shows the prompt with its text field focused and its text
// selected, so typing replaces it. inspect, if set, runs once the prompt
// is up (smoke checks).
func runPrompt(message, info, value string, inspect func(window, field objc.ID)) (text string, ok bool) {
	alert := objc.New("NSAlert")
	defer objc.Release(alert)

	objc.Msg(alert, "setMessageText:", nsString(message))
	objc.Msg(alert, "setInformativeText:", nsString(info))
	objc.Msg(alert, "addButtonWithTitle:", objc.String("OK"))
	objc.Msg(alert, "addButtonWithTitle:", objc.String("Cancel"))

	field := objc.Msg(objc.Msg(objc.Cls("NSTextField"), "alloc"), "initWithFrame:", MakeRect(0, 0, promptFieldWidth, 24))
	defer objc.Release(field)

	objc.Msg(field, "setStringValue:", nsString(value))
	objc.Msg(alert, "setAccessoryView:", field)

	// NSAlert lays itself out in runModal and then focuses its default
	// button; laying out first keeps the field as initial first responder.
	objc.Msg(alert, "layout")
	window := objc.Msg(alert, "window")
	objc.Msg(window, "setInitialFirstResponder:", field)

	// Once the prompt runs, focus the field and select all of its text.
	// A run-loop perform in the modal mode (not objc.Main) also fires when
	// the prompt was opened from inside an objc.Main callback, whose
	// dispatch block keeps the main queue busy until the prompt closes.
	target := objc.NewTarget(func(objc.ID) {
		objc.Msg(window, "makeFirstResponder:", field)
		objc.Msg(field, "selectText:", objc.Nil)

		if inspect != nil {
			inspect(window, field)
		}
	})
	defer objc.Release(target)

	modes := objc.Array(objc.String("NSModalPanelRunLoopMode"), objc.String("kCFRunLoopDefaultMode"))
	objc.Msg(target, "performSelector:withObject:afterDelay:inModes:", objc.Sel(objc.ActionSelector), objc.Nil, 0.0, modes)

	if objc.Send[int64](alert, "runModal") != AlertFirst {
		return "", false
	}

	return objc.GoString(objc.Msg(field, "stringValue")), true
}

// fieldFocus reports whether field is being edited in window (its field
// editor is the first responder) and the length of the selected text.
func fieldFocus(window, field objc.ID) (focused bool, selected uint64) {
	editor := objc.Msg(field, "currentEditor")
	if editor == objc.Nil || objc.Msg(window, "firstResponder") != editor {
		return false, 0
	}

	r := objc.Send[textRange](editor, "selectedRange")

	return true, r.Length
}

// textRange is NSRange.
type textRange struct {
	Location, Length uint64
}

// Trash moves a file or folder to the Trash (recoverable, unlike delete).
func Trash(path string) error {
	u := fileURL(path)
	if u == objc.Nil {
		return fmt.Errorf("could not move %s to the Trash", path)
	}

	fm := objc.Msg(objc.Cls("NSFileManager"), "defaultManager")
	if !objc.Send[bool](fm, "trashItemAtURL:resultingItemURL:error:", u, objc.Nil, objc.Nil) {
		return fmt.Errorf("could not move %s to the Trash", path)
	}

	return nil
}

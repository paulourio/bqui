//go:build darwin

package ui

import (
	"cmp"
	"math"
	"strconv"
	"strings"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/app/picker"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/help"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/vimnav"
)

const (
	keymapsColKey   = "key"
	keymapsColDesc  = "desc"
	keymapsColWhere = "where"
	keymapsColCmd   = "cmd"

	keymapsPanelMinW = 680.0
	keymapsPanelMinH = 420.0
	keymapsPanelMaxW = 980.0
	keymapsPanelMaxH = 680.0
)

type keymapsWindow struct {
	s              *Shell
	window         objc.ID
	field          objc.ID
	action         objc.ID
	note           objc.ID
	table          *appkit.Table
	navigateOff    func()
	all            []vimnav.KeymapItem
	rows           []vimnav.KeymapItem
	index          int
	priorCtx       vimnav.PaneContext
	priorResponder objc.ID
	leader         string
}

func keymapsPanelRect(parent, screen appkit.Rect) appkit.Rect {
	w := min(keymapsPanelMaxW, max(keymapsPanelMinW, math.Round(parent.Size.Width*0.66)))
	h := min(keymapsPanelMaxH, max(keymapsPanelMinH, math.Round(parent.Size.Height*0.68)))
	if screen.Size.Width > 0 && screen.Size.Height > 0 {
		if maxW := screen.Size.Width - pickerPanelScreenPad; maxW > 0 {
			w = min(w, max(480.0, maxW))
		}
		if maxH := screen.Size.Height - pickerPanelScreenPad; maxH > 0 {
			h = min(h, max(320.0, maxH))
		}
	}
	x := math.Round(parent.Origin.X + (parent.Size.Width-w)/2)
	y := math.Round(parent.Origin.Y + (parent.Size.Height-h)/2)
	if screen.Size.Width > 0 && screen.Size.Height > 0 {
		x = max(screen.Origin.X, min(x, screen.Origin.X+screen.Size.Width-w))
		y = max(screen.Origin.Y, min(y, screen.Origin.Y+screen.Size.Height-h))
	}
	return appkit.MakeRect(x, y, w, h)
}

func (s *Shell) collectKeymapItems() []vimnav.KeymapItem {
	leader := vimnav.NormalizeLeader(s.vimCfg.Leader)
	vimEntries := vimnav.AllVimKeymaps(s.vimCfg.Editor, s.vimCfg.Navigation)
	items := make([]vimnav.KeymapItem, 0, min(len(vimEntries)+len(app.Commands), vimnav.MaxKeymapPickerRows))

	for _, e := range vimEntries {
		cmdID := cmp.Or(e.AppCommand, string(e.Leader), e.EditorAction, e.Group)
		items = append(items, vimnav.KeymapItem{
			Keys:         e.DisplayKeys(leader),
			Desc:         e.Desc,
			Context:      e.Context,
			Group:        e.Group,
			CommandID:    cmdID,
			Leader:       e.Leader,
			AppCommand:   e.AppCommand,
			EditorAction: e.EditorAction,
		})
	}

	for _, cmd := range app.Commands {
		if len(items) >= vimnav.MaxKeymapPickerRows {
			break
		}
		keys := "—"
		if sc, ok := s.keys.keymap.MenuShortcut(cmd.ID); ok {
			keys = sc.Symbols()
		}
		items = append(items, vimnav.KeymapItem{
			Keys:       keys,
			Desc:       cmd.Title,
			Context:    "Shortcut",
			Group:      "Command",
			CommandID:  cmd.ID,
			AppCommand: cmd.ID,
		})
	}

	return items
}

func (s *Shell) activeVimPaneContext() vimnav.PaneContext {
	if s == nil {
		return vimnav.CtxGlobal
	}

	if s.vim != nil {
		if ctx := s.vim.activePaneContext(); ctx != "" {
			return ctx
		}
	}

	if s.vimCfg.Editor {
		if s.editorVimMode == "VISUAL" || s.editorVimMode == "V-LINE" || s.editorVimMode == "V-BLOCK" {
			return vimnav.CtxEditorVisual
		}

		return vimnav.CtxEditorNormal
	}

	return vimnav.CtxGlobal
}

func (s *Shell) openKeymapsPicker() {
	if s == nil || s.closed {
		return
	}

	s.vim.cancelHintsIfActive()
	if s.vim != nil && s.vim.whichKey != nil {
		s.vim.whichKey.hide()
	}

	if w := s.keymapsWin; w != nil {
		w.focus()

		return
	}

	priorCtx := s.activeVimPaneContext()
	priorResp := objc.Msg(s.Window, "firstResponder")
	leader := vimnav.NormalizeLeader(s.vimCfg.Leader)
	all := s.collectKeymapItems()

	w := &keymapsWindow{
		s:              s,
		all:            all,
		index:          -1,
		priorCtx:       priorCtx,
		priorResponder: priorResp,
		leader:         leader,
	}
	s.keymapsWin = w

	parent := objc.Send[appkit.Rect](s.Window, "frame")
	var screen appkit.Rect
	if sc := objc.Msg(s.Window, "screen"); sc != objc.Nil {
		screen = objc.Send[appkit.Rect](sc, "visibleFrame")
	}
	rect := keymapsPanelRect(parent, screen)

	w.window = appkit.NewSearchPanel("Keymaps", appkit.MakeRect(0, 0, rect.Size.Width, rect.Size.Height))
	appkit.SetContentMinSize(w.window, 480, 320)
	w.field = appkit.NewSearchField("Search keymaps by key, action, pane, or command ID", func(text string) {
		w.filter(text)
	})
	appkit.SetIdentifier(w.field, "keymaps-prompt")
	w.navigateOff = appkit.SearchNavigation(w.field, w.navigate)

	w.table = appkit.NewTable(w, appkit.TableOptions{
		OnSelect: func(rows []int) {
			if len(rows) > 0 {
				w.selectRow(rows[0])
			}
		},
		OnDoubleClick: func(i int) {
			w.selectRow(i)
			w.activate()
		},
	})
	w.table.SetColumns([]appkit.TableColumn{
		{ID: keymapsColKey, Title: "Key", Width: 130, MinWidth: 80},
		{ID: keymapsColDesc, Title: "Action", Width: 300, MinWidth: 160, Fill: true},
		{ID: keymapsColWhere, Title: "Where", Width: 170, MinWidth: 110},
		{ID: keymapsColCmd, Title: "Command / Group", Width: 180, MinWidth: 100},
	})
	appkit.SetIdentifier(w.table.View, "keymaps-results")

	w.action = appkit.Button("Run", w.activate)
	w.note = appkit.SecondaryLabel("")
	appkit.SetIdentifier(w.note, "keymaps-status")

	w.layout()
	objc.Msg(w.window, "setInitialFirstResponder:", w.field)
	appkit.SetWindowCloseHandlers(w.window, appkit.WindowCloseHandlers{WillClose: w.closed})
	objc.Msg(w.window, "setFrame:display:", rect, false)
	w.focus()
	w.filter("")
}

func (w *keymapsWindow) layout() {
	content := objc.Msg(w.window, "contentView")
	a := appkit.Anchor
	foot := appkit.HStack(10, w.note, appkit.SecondaryLabel("↑ ↓  Move    ↩  Run    Esc  Close"), w.action)
	stack := appkit.VStack(8, 0, w.field, w.table.Scroll, foot)
	objc.Msg(content, "addSubview:", stack)
	for _, edge := range []string{"leadingAnchor", "topAnchor", "trailingAnchor", "bottomAnchor"} {
		pad := 12.0
		if edge == "trailingAnchor" || edge == "bottomAnchor" {
			pad = -12
		}
		appkit.Activate(appkit.Equal(a(stack, edge), a(content, edge), pad))
	}
}

func (w *keymapsWindow) focus() {
	objc.Msg(w.window, "makeKeyAndOrderFront:", objc.Nil)
	objc.Msg(w.window, "makeFirstResponder:", w.field)
}

func (w *keymapsWindow) filter(query string) {
	w.rows = vimnav.SearchKeymaps(w.all, query, w.priorCtx, w.leader)
	w.table.Reload()

	switch len(w.rows) {
	case 0:
		appkit.SetString(w.note, "No matching keymaps")
		w.index = -1
		objc.Msg(w.action, "setEnabled:", false)

		return
	case 1:
		appkit.SetString(w.note, "1 keymap")
	default:
		appkit.SetString(w.note, strconv.Itoa(len(w.rows))+" keymaps")
	}

	w.table.SelectRows(0, 0)
	w.selectRow(0)
}

func (w *keymapsWindow) selectRow(i int) {
	if i < 0 || i >= len(w.rows) {
		return
	}

	w.index = i
	it := w.rows[i]
	title := "Copy Key"
	if w.canExecute(it) {
		title = "Run"
	}
	objc.Msg(w.action, "setTitle:", objc.String(title))
	objc.Msg(w.action, "setEnabled:", true)
}

func (w *keymapsWindow) canExecute(it vimnav.KeymapItem) bool {
	if it.Leader != "" && it.Leader != vimnav.LeaderSearchKeymaps {
		return true
	}
	if it.AppCommand != "" && w.s.CommandEnabled(it.AppCommand) {
		return true
	}
	return it.EditorAction != ""
}

func (w *keymapsWindow) navigate(command string) bool {
	switch command {
	case "up", "down":
		if len(w.rows) > 0 {
			i := w.index - 1
			if command == "down" {
				i = w.index + 1
			}
			i = min(len(w.rows)-1, max(0, i))
			w.table.SelectRows(i, i)
			w.selectRow(i)
			objc.Msg(w.table.View, "scrollRowToVisible:", int64(i))
		}
	case "open":
		w.activate()
	case "close":
		objc.Msg(w.window, "close")
	default:
		return false
	}

	return true
}

func (w *keymapsWindow) activate() {
	if w.index < 0 || w.index >= len(w.rows) {
		return
	}

	it := w.rows[w.index]
	s := w.s
	objc.Msg(w.window, "close")

	switch {
	case it.Leader != "" && it.Leader != vimnav.LeaderSearchKeymaps:
		s.runVimLeader(it.Leader, "")
	case it.AppCommand != "" && s.CommandEnabled(it.AppCommand):
		s.RunCommand(it.AppCommand)
	case it.EditorAction != "":
		s.Editor.Focus()
		s.Editor.Action(it.EditorAction)
	default:
		if it.Keys != "" && it.Keys != "—" {
			appkit.CopyToPasteboard(it.Keys)
		}
		s.status(it.Keys + " — " + it.Desc + " (" + string(it.Context) + ")")
	}
}

func (w *keymapsWindow) NumberOfRows() int     { return len(w.rows) }
func (w *keymapsWindow) RowSeparator(int) bool { return false }

func (w *keymapsWindow) CellText(row int, col string) appkit.CellText {
	if row < 0 || row >= len(w.rows) {
		return appkit.CellText{}
	}

	it := w.rows[row]
	switch col {
	case keymapsColKey:
		return appkit.CellText{Text: it.Keys, Mono: true, ToolTip: it.Keys}
	case keymapsColWhere:
		return appkit.CellText{Text: string(it.Context), Secondary: true, ToolTip: string(it.Context)}
	case keymapsColCmd:
		return appkit.CellText{Text: it.CommandID, Mono: true, Secondary: true, ToolTip: it.CommandID}
	default:
		return appkit.CellText{Text: it.Desc, ToolTip: it.Desc + " (" + string(it.Context) + ")"}
	}
}

func (w *keymapsWindow) closed() {
	prior := w.priorResponder
	s := w.s
	w.all = nil
	w.rows = nil
	w.navigateOff()
	objc.Msg(w.window, "endEditingFor:", w.field)
	s.keymapsWin = nil
	win := w.window

	if !s.closing && !s.closed {
		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
		if prior != objc.Nil && prior != s.Window {
			objc.Msg(s.Window, "makeFirstResponder:", prior)
		}
	}

	objc.Main(func() { // app-wide: release the closed panel even after its owner closes
		appkit.DetachContent(win)
		objc.Release(win)
	})
}

func (s *Shell) closeKeymapsPicker() {
	if s.keymapsWin != nil {
		objc.Msg(s.keymapsWin.window, "close")
	}
}

func (s *Shell) showLocalWhichKey() {
	if s == nil || s.closed || s.vim == nil || (!s.vimCfg.Editor && !s.vimCfg.Navigation) {
		return
	}

	s.vim.showLocalWhichKey(s.activeVimPaneContext())
}

func (s *Shell) runVimLeader(cmd vimnav.LeaderCmd, word string) {
	if s == nil || s.closed || cmd == vimnav.LeaderNone {
		return
	}

	switch cmd {
	case vimnav.LeaderNone:
	case vimnav.LeaderSearchAll:
		s.openPicker()
	case vimnav.LeaderSearchKeymaps:
		s.openKeymapsPicker()
	case vimnav.LeaderSearchFiles:
		s.openPickerWith(picker.Request{Mode: picker.Names, Sources: picker.Queries})
	case vimnav.LeaderSearchGrep:
		s.openPickerWith(picker.Request{Mode: picker.SQL, Sources: picker.Queries | picker.Jobs})
	case vimnav.LeaderSearchWord:
		q := strings.TrimSpace(word)
		s.openPickerWith(picker.Request{Prompt: q, Mode: picker.SQL, Sources: picker.Queries | picker.Jobs})
	case vimnav.LeaderSearchRecent:
		s.openPickerWith(picker.Request{Mode: picker.Names, Sources: picker.Queries | picker.Jobs})
	case vimnav.LeaderSearchResume:
		if s.lastPickerReq != nil {
			s.openPickerWith(*s.lastPickerReq)
		} else {
			s.openPicker()
		}
	case vimnav.LeaderDiagnostics:
		s.ShowBottomTab(TabDiags)
		if s.vimCfg.Navigation {
			if bp, ok := s.bottomVimPane(); ok && bp.focus != nil {
				bp.focus()
			}
		}
	case vimnav.LeaderHelp:
		s.ShowHelp(help.VimMode)
	case vimnav.LeaderFormat:
		if !s.RunCommand("bqui.format") {
			s.Editor.Format()
		}
	case vimnav.LeaderFocusQueries:
		s.ShowSidebarTab(SidebarWorkbooks)
		if sp, ok := s.sidebarVimPane(); ok && sp.focus != nil {
			sp.focus()
		}
	case vimnav.LeaderFocusExplorer:
		s.ShowSidebarTab(SidebarExplorer)
		if sp, ok := s.sidebarVimPane(); ok && sp.focus != nil {
			sp.focus()
		}
	case vimnav.LeaderHover:
		s.Editor.Focus()
		s.Editor.ShowHover()
	}
}

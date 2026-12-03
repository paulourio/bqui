//go:build darwin

package ui

// copyTableImageTitle is the grid context menu's Copy submenu item that
// copies the grid as an image (CopyTableImagePath).
const copyTableImageTitle = "Visible Rows as Image"

// copyTableImage copies the grid as it shows, as an image: the column
// titles over the rows in view, without the empty space past the last
// column or row, and without the selection highlight
// (appkit.Table.VisibleImage). It draws on the next turn of the main
// loop, once the context menu and its highlight of the clicked row are
// gone.
func (p *ResultsPane) copyTableImage() {
	notify := func(msg string) {
		if p.Notify != nil {
			p.Notify(msg)
		}
	}

	p.post(func() {
		size, draw := p.Table.VisibleImage()
		copyImage(p.post, notify, "table", p.Table.View, size, draw)
	})
}

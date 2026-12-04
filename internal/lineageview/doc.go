// Package lineageview joins the lineage builder (internal/lineage) and the
// layered layout (internal/dag) for the Lineage tab and window. It turns a
// lineage.Graph into a Scene the layout can take, keeps each view's state
// by stable key, sizes the nodes from captured font metrics, and decides
// what to paint, what a click does and which banners show. It holds no
// AppKit code, so all of it is tested on Linux; the macOS view in
// internal/ui draws what it returns.
package lineageview

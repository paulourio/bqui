//go:build darwin

package webkit

import (
	"github.com/paulourio/bqui/internal/objc"
)

// WKNavigationActionPolicy values and the link-click navigation type.
const (
	policyCancel         = 0
	policyAllow          = 1
	navTypeLinkActivated = 0
)

var (
	navOwners objc.Registry[*WebView]

	navigationDelegateClass = objc.LazyClass("BQUINavigationDelegate", "NSObject",
		[]string{"WKNavigationDelegate"}, func() []objc.Method {
			return []objc.Method{
				{Sel: "webView:decidePolicyForNavigationAction:decisionHandler:", Fn: decideNavigation},
			}
		})
)

// decideNavigation answers WebKit's navigation policy question with the
// owning view's Navigate. Without an owner (the view is gone) it cancels.
func decideNavigation(self objc.ID, _ objc.SEL, _, action, handler objc.ID) {
	policy := uintptr(policyCancel)

	if w, ok := navOwners.Get(self); ok && w.opts.Navigate != nil {
		objc.WithPool(func() {
			if w.opts.Navigate(navigationOf(action)) {
				policy = policyAllow
			}
		})
	}

	objc.CallBlock(handler, policy)
}

// navigationOf reads a WKNavigationAction.
func navigationOf(action objc.ID) Navigation {
	var n Navigation

	if u := objc.Msg(objc.Msg(action, "request"), "URL"); u != objc.Nil {
		n.URL = objc.GoString(objc.Msg(u, "absoluteString"))
	}

	n.LinkActivated = objc.Send[int64](action, "navigationType") == navTypeLinkActivated

	if objc.RespondsTo(action, "shouldPerformDownload") {
		n.Download = objc.Send[bool](action, "shouldPerformDownload")
	}

	return n
}

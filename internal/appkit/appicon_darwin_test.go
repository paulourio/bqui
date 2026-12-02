//go:build darwin

package appkit

import (
	"testing"

	"github.com/paulourio/bqui/internal/appicon"
	"github.com/paulourio/bqui/internal/objc"
)

// TestSetIconOutsideBundle runs where go install leaves bqui: a test
// binary has no bundle, so the app's icon must come from the embedded
// .icns. AppKit must read every slot at its pixel size; bytes it cannot
// read leave the icon alone.
func TestSetIconOutsideBundle(t *testing.T) {
	icns, err := appicon.ICNS()
	if err != nil {
		t.Fatal(err)
	}

	onMain(t, func() {
		img := imageFromData(icns)
		if img == objc.Nil {
			t.Fatal("AppKit could not read the app icon")
		}
		defer objc.Release(img)

		reps := objc.ArrayItems(objc.Msg(img, "representations"))
		if len(reps) != len(appicon.Slots) {
			t.Fatalf("icon has %d images, want %d", len(reps), len(appicon.Slots))
		}

		want := map[int64]bool{}
		for _, s := range appicon.Slots {
			want[int64(s.Px)] = true
		}

		for _, r := range reps {
			w, h := objc.Send[int64](r, "pixelsWide"), objc.Send[int64](r, "pixelsHigh")
			if w != h || !want[w] {
				t.Errorf("icon image %dx%d px, not one of the slots", w, h)
			}

			delete(want, w)
		}

		app := SharedApplication()

		if Bundled() {
			t.Fatal("a test binary reads as bundled")
		}

		if SetIconOutsideBundle(app, []byte("not an icns file")) {
			t.Error("unreadable bytes reported as set")
		}

		if !SetIconOutsideBundle(app, icns) {
			t.Fatal("the app icon was not set")
		}

		// AppKit keeps a 512 pt snapshot of the image it was given.
		if sz := objc.Send[Size](objc.Msg(app, "applicationIconImage"), "size"); sz.Width != 512 || sz.Height != 512 {
			t.Errorf("app icon is %vx%v pt, want 512x512", sz.Width, sz.Height)
		}
	})
}

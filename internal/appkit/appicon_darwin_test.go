//go:build darwin

package appkit

import (
	"testing"

	"github.com/paulourio/bqui/internal/appicon"
	"github.com/paulourio/bqui/internal/objc"
)

// TestSetIconOutsideBundle runs where go install leaves bqui: a test
// binary has no bundle, so the app's icon must come from the embedded
// .icns. AppKit must read every slot of both variants at its pixel size;
// bytes it cannot read leave the icon alone.
func TestSetIconOutsideBundle(t *testing.T) {
	onMain(t, func() {
		app := SharedApplication()

		if Bundled() {
			t.Fatal("a test binary reads as bundled")
		}

		if SetIconOutsideBundle(app, []byte("not an icns file")) {
			t.Error("unreadable bytes reported as set")
		}

		if SetAppIcon(app, []byte("not an icns file")) {
			t.Error("SetAppIcon reported unreadable bytes as set")
		}

		for _, variant := range []appicon.Variant{appicon.Default, appicon.Christmas} {
			icns, err := appicon.ICNSFor(variant)
			if err != nil {
				t.Fatalf("%s: %v", variant, err)
			}

			slots, err := appicon.SlotsFor(variant)
			if err != nil {
				t.Fatalf("%s: %v", variant, err)
			}

			img := imageFromData(icns)
			if img == objc.Nil {
				t.Fatalf("%s: AppKit could not read the app icon", variant)
			}

			reps := objc.ArrayItems(objc.Msg(img, "representations"))
			if len(reps) != len(slots) {
				objc.Release(img)
				t.Fatalf("%s: icon has %d images, want %d", variant, len(reps), len(slots))
			}

			want := map[int64]bool{}
			for _, s := range slots {
				want[int64(s.Px)] = true
			}

			for _, r := range reps {
				w, h := objc.Send[int64](r, "pixelsWide"), objc.Send[int64](r, "pixelsHigh")
				if w != h || !want[w] {
					t.Errorf("%s: icon image %dx%d px, not one of the slots", variant, w, h)
				}

				delete(want, w)
			}

			objc.Release(img)

			if !SetAppIcon(app, icns) {
				t.Fatalf("%s: SetAppIcon failed", variant)
			}

			// AppKit keeps a 512 pt snapshot of the image it was given.
			if sz := objc.Send[Size](objc.Msg(app, "applicationIconImage"), "size"); sz.Width != 512 || sz.Height != 512 {
				t.Errorf("%s: app icon is %vx%v pt, want 512x512", variant, sz.Width, sz.Height)
			}
		}

		defICNS, err := appicon.ICNS()
		if err != nil {
			t.Fatal(err)
		}

		if !SetIconOutsideBundle(app, defICNS) {
			t.Fatal("the app icon was not set")
		}
	})
}

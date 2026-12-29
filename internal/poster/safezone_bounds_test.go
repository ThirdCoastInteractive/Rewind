package poster

import "testing"

func TestSafeZoneBoundsAreTheTeaserFrame(t *testing.T) {
	if FrameW != 1080 || FrameH != 1920 {
		t.Fatalf("frame %d x %d", FrameW, FrameH)
	}
	if RightNoGoX != FrameW-FrameW*15/100 {
		t.Fatalf("right no-go x = %d, want %d", RightNoGoX, FrameW-FrameW*15/100)
	}
	if BottomNoGoY != FrameH-FrameH*25/100 {
		t.Fatalf("bottom no-go y = %d, want %d", BottomNoGoY, FrameH-FrameH*25/100)
	}
	// Thumbnail CheckSafeZone still uses its own inset (955 / 1445), not these.
	if RightNoGoX == 955 || BottomNoGoY == 1445 {
		t.Fatal("teaser bounds collapsed onto the thumbnail inset")
	}
}

func TestSafeZoneNoGoHitsCornerOrExtent(t *testing.T) {
	inside := [4]float64{40, 1080, 870, 350}
	if bottom, right := NoGoHits(inside); bottom || right {
		t.Fatalf("host box %v hit bottom=%v right=%v", inside, bottom, right)
	}
	edge := [4]float64{0, 0, float64(RightNoGoX), float64(BottomNoGoY)}
	if bottom, right := NoGoHits(edge); bottom || right {
		t.Fatalf("bound itself hit bottom=%v right=%v", bottom, right)
	}
	if bottom, right := NoGoHits([4]float64{900, 100, 19, 10}); !right || bottom {
		t.Fatalf("extent past x: bottom=%v right=%v", bottom, right)
	}
	if bottom, right := NoGoHits([4]float64{1000, 100, 0, 0}); !right || bottom {
		t.Fatalf("corner x: bottom=%v right=%v", bottom, right)
	}
	if bottom, right := NoGoHits([4]float64{100, 1400, 10, 50}); !bottom || right {
		t.Fatalf("extent past y: bottom=%v right=%v", bottom, right)
	}
	if bottom, right := NoGoHits([4]float64{1000, 1600, 10, 10}); !bottom || !right {
		t.Fatalf("both zones: bottom=%v right=%v", bottom, right)
	}
}

func TestSafeZoneStack916Panels(t *testing.T) {
	g := GeometryForLayout("stack916", FrameW, FrameH)
	host := [4]float64{g.HostBox.X, g.HostBox.Y, g.HostBox.W, g.HostBox.H}
	if bottom, right := NoGoHits(host); bottom || right {
		t.Fatalf("stack916 host %v bottom=%v right=%v", host, bottom, right)
	}
	filler := [4]float64{g.BottomPanel.X, g.BottomPanel.Y, g.BottomPanel.W, g.BottomPanel.H}
	if bottom, right := NoGoHits(filler); !bottom || !right {
		t.Fatalf("stack916 filler %v bottom=%v right=%v", filler, bottom, right)
	}
	subject := [4]float64{g.TopPanel.X, g.TopPanel.Y, g.TopPanel.W, g.TopPanel.H}
	if bottom, right := NoGoHits(subject); bottom || !right {
		t.Fatalf("stack916 subject %v bottom=%v right=%v, want right only", subject, bottom, right)
	}
	if g.TopPanel.H != 1440 || g.BottomPanel.Y != 1440 || g.BottomPanel.H != 480 {
		t.Fatalf("stack916 panes %+v %+v", g.TopPanel, g.BottomPanel)
	}
}

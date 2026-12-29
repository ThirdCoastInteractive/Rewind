package imagegen

import "testing"

func TestValidateRejectsAPhotograph(t *testing.T) {
	err := Validate(Request{Prompt: "neon casino", Mode: "background", FrameID: "frame-1"})
	if err == nil || err.Error() == "" {
		t.Fatal("frame id must be rejected")
	}
	if err != ErrPhoto {
		t.Fatalf("err=%v", err)
	}
	err = Validate(Request{Prompt: "neon casino", Mode: "background", Image: []byte{1, 2, 3}})
	if err != ErrPhoto {
		t.Fatalf("image bytes err=%v", err)
	}
}

func TestInputHashIsIdempotentForClipart(t *testing.T) {
	raw := Request{Prompt: "stack of poker chips", Negative: "blurry", Mode: "clipart", Seed: 7}
	once := InputHash(raw)
	normalized := Normalized(raw)
	twice := InputHash(normalized)
	if once != twice {
		t.Fatalf("hash changed after normalize: %s vs %s", once, twice)
	}
	again := Normalized(normalized)
	if again.Prompt != normalized.Prompt || again.Negative != normalized.Negative {
		t.Fatalf("second normalize changed the request: %#v vs %#v", again, normalized)
	}
	if again.Width != 1024 || again.Height != 1024 {
		t.Fatalf("default size = %dx%d", again.Width, again.Height)
	}
}

func TestValidateSizeCap(t *testing.T) {
	if err := Validate(Request{Prompt: "plate", Mode: "background", Width: 1024, Height: 576}); err != nil {
		t.Fatal(err)
	}
	if err := Validate(Request{Prompt: "plate", Mode: "background", Width: 1280, Height: 720}); err == nil {
		t.Fatal("1280x720 is a cover size, not a generate size")
	}
}

func TestFixtureDoesNotNeedTheSidecar(t *testing.T) {
	t.Setenv("IMAGEGEN_FIXTURE", "1")
	var last int
	raw, err := Generate(t.Context(), Request{Prompt: "chips", Mode: "clipart", Width: 512, Height: 512}, func(step, steps int) {
		last = step
		if steps != 5 {
			t.Fatalf("steps=%d", steps)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) < 8 || raw[0] != 0x89 {
		t.Fatalf("not a png (%d bytes)", len(raw))
	}
	if last != 5 {
		t.Fatalf("last step=%d", last)
	}
}

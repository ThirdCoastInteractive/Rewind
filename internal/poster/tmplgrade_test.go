package poster

import (
	"image/color"
	"testing"

	"thirdcoast.systems/rewind/internal/thumbtmpl"
)

func TestTemplateGradeAmountZeroIsIdentity(t *testing.T) {
	img := solid(24, 16, color.RGBA{R: 180, G: 70, B: 40, A: 255})
	before := append([]uint8(nil), img.Pix...)
	if err := applyGlobalLook(img, thumbtmpl.Global{
		Grade: thumbtmpl.Grade{Kind: thumbtmpl.GradeSaturation, Amount: 0},
	}, testTheme()); err != nil {
		t.Fatal(err)
	}
	for i := range before {
		if img.Pix[i] != before[i] {
			t.Fatalf("amount 0 changed pixel %d", i)
		}
	}
}

func TestTemplateGradeFullEffects(t *testing.T) {
	theme := testTheme()
	sat := solid(8, 8, color.RGBA{R: 180, G: 80, B: 80, A: 255})
	if err := applyGrade(sat, thumbtmpl.Grade{Kind: thumbtmpl.GradeSaturation, Amount: 1}, theme); err != nil {
		t.Fatal(err)
	}
	if sat.RGBAAt(1, 1).G >= 80 {
		t.Fatalf("saturation did not push chroma: %+v", sat.RGBAAt(1, 1))
	}
	con := solid(8, 8, color.RGBA{R: 180, G: 80, B: 80, A: 255})
	if err := applyGrade(con, thumbtmpl.Grade{Kind: thumbtmpl.GradeContrast, Amount: 1}, theme); err != nil {
		t.Fatal(err)
	}
	got := con.RGBAAt(1, 1)
	if got.R <= 180 || got.G >= 80 {
		t.Fatalf("contrast did not move away from mid gray: %+v", got)
	}
	bw := solid(8, 8, color.RGBA{R: 180, G: 40, B: 40, A: 255})
	if err := applyGrade(bw, thumbtmpl.Grade{Kind: thumbtmpl.GradeBW, Amount: 1}, theme); err != nil {
		t.Fatal(err)
	}
	gray := bw.RGBAAt(1, 1)
	if abs8(gray.R, gray.G) > 1 || abs8(gray.G, gray.B) > 1 {
		t.Fatalf("bw left color: %+v", gray)
	}
	duo := solid(8, 8, color.RGBA{R: 255, G: 0, B: 0, A: 255})
	if err := applyGrade(duo, thumbtmpl.Grade{
		Kind: thumbtmpl.GradeDuotone, Amount: 1, Shadow: "#000040", Highlight: "#ffff80",
	}, theme); err != nil {
		t.Fatal(err)
	}
	if duo.RGBAAt(1, 1).R > 120 {
		t.Fatalf("duotone left the pixel red: %+v", duo.RGBAAt(1, 1))
	}
}

func TestTemplateVignetteDarkensCorners(t *testing.T) {
	img := solid(80, 46, color.RGBA{R: 255, G: 255, B: 255, A: 255})
	applyVignette(img, 0)
	if img.RGBAAt(0, 0).R != 255 {
		t.Fatal("vignette amount 0 changed a pixel")
	}
	applyVignette(img, 1)
	center := img.RGBAAt(40, 23)
	corner := img.RGBAAt(0, 0)
	if corner.R+30 >= center.R {
		t.Fatalf("corner %+v center %+v", corner, center)
	}
}

func TestTemplateGrainIsLightNoise(t *testing.T) {
	img := solid(40, 24, color.RGBA{R: 128, G: 128, B: 128, A: 255})
	applyGrain(img, 0)
	if img.RGBAAt(3, 3).R != 128 {
		t.Fatal("grain amount 0 changed a pixel")
	}
	applyGrain(img, 1)
	changed := false
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y && !changed; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := img.RGBAAt(x, y)
			if c.R != 128 || c.G != 128 || c.B != 128 {
				changed = true
				if abs8(c.R, 128) > 20 {
					t.Fatalf("grain is not light: %+v", c)
				}
				break
			}
		}
	}
	if !changed {
		t.Fatal("grain amount 1 left the image flat")
	}
}

func TestTemplateBorderKinds(t *testing.T) {
	theme := testTheme()
	solidBorder := solid(100, 60, color.RGBA{R: 200, G: 0, B: 0, A: 255})
	if err := applyTemplateBorder(solidBorder, thumbtmpl.Border{
		Kind: thumbtmpl.BorderSolid, Color: "#ffffff", Width: 0.1,
	}, theme); err != nil {
		t.Fatal(err)
	}
	if !near(solidBorder.RGBAAt(0, 30), 255, 255, 255) || !near(solidBorder.RGBAAt(50, 30), 200, 0, 0) {
		t.Fatalf("solid border edge %+v center %+v", solidBorder.RGBAAt(0, 30), solidBorder.RGBAAt(50, 30))
	}
	frame := solid(100, 60, color.RGBA{R: 200, G: 0, B: 0, A: 255})
	if err := applyTemplateBorder(frame, thumbtmpl.Border{
		Kind: thumbtmpl.BorderFrame, Color: "#ffffff", Width: 0.1,
	}, theme); err != nil {
		t.Fatal(err)
	}
	if frame.RGBAAt(0, 30).R < 240 || frame.RGBAAt(4, 30).R > 80 {
		t.Fatalf("frame border outer %+v inner %+v", frame.RGBAAt(0, 30), frame.RGBAAt(4, 30))
	}
	photo := solid(120, 100, color.RGBA{R: 200, G: 0, B: 0, A: 255})
	if err := applyTemplateBorder(photo, thumbtmpl.Border{Kind: thumbtmpl.BorderPolaroid, Width: 0.08}, theme); err != nil {
		t.Fatal(err)
	}
	lip := photo.RGBAAt(60, 96)
	photoPx := photo.RGBAAt(60, 12)
	if lip.G < 200 || photoPx.G > 30 {
		t.Fatalf("polaroid lip %+v photo %+v", lip, photoPx)
	}
}

// Package sheet tiles thumbnail template renders into one contact sheet.
package sheet

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"

	"thirdcoast.systems/rewind/internal/poster"
	"thirdcoast.systems/rewind/internal/thumbtmpl"
)

const (
	canvasWidth = 320
	cellGap     = 4
	sheetMargin = 8
)

// Sheet paints one cell for each template, theme, and aspect.
// Cells run left to right as 16:9 then 9:16 within each theme, and each row is one template.
// The canvas is 320 pixels wide. Cells keep their aspect, with an 8 pixel margin and a 4 pixel gap.
// Nil or empty templates, empty themes, and a failed cell are errors.
// A cell error names the template key, theme key, and aspect.
func Sheet(ctx context.Context, templates []thumbtmpl.Template, themes []thumbtmpl.Theme, frames []image.Image, open func(kind, pack, key string) (image.Image, error), fonts []string) (*image.RGBA, error) {
	if len(templates) == 0 {
		return nil, errors.New("templates are required")
	}
	if len(themes) == 0 {
		return nil, errors.New("themes are required")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	aspects := [...]string{thumbtmpl.Aspect16x9, thumbtmpl.Aspect9x16}
	native := frameNative(frames)
	rows := make([][]*image.RGBA, len(templates))
	for ti, tpl := range templates {
		row := make([]*image.RGBA, 0, len(themes)*len(aspects))
		for _, theme := range themes {
			for _, aspect := range aspects {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				img, _, err := poster.RenderTemplate(ctx, poster.TemplateInput{
					Template:       tpl,
					Aspect:         aspect,
					Width:          canvasWidth,
					Hook:           "JER'S HAT",
					Hook2:          "SCHEME",
					ShowName:       theme.Name,
					Theme:          theme,
					Frames:         frames,
					Native:         native,
					Cutout:         nil,
					OpenAsset:      open,
					InstalledFonts: fonts,
				})
				if err != nil {
					return nil, fmt.Errorf("template %s theme %s aspect %s: %w", tpl.Key, theme.Key, aspect, err)
				}
				if img == nil {
					return nil, fmt.Errorf("template %s theme %s aspect %s: empty image", tpl.Key, theme.Key, aspect)
				}
				row = append(row, img)
			}
		}
		rows[ti] = row
	}
	return tile(rows), nil
}

func frameNative(frames []image.Image) []image.Point {
	if len(frames) == 0 {
		return nil
	}
	native := make([]image.Point, len(frames))
	for i, frame := range frames {
		if frame == nil {
			continue
		}
		b := frame.Bounds()
		native[i] = image.Point{X: b.Dx(), Y: b.Dy()}
	}
	return native
}

func tile(rows [][]*image.RGBA) *image.RGBA {
	rowH := make([]int, len(rows))
	width := 0
	for i, row := range rows {
		w := 0
		h := 0
		for j, cell := range row {
			b := cell.Bounds()
			if b.Dy() > h {
				h = b.Dy()
			}
			if j > 0 {
				w += cellGap
			}
			w += b.Dx()
		}
		rowH[i] = h
		if w > width {
			width = w
		}
	}
	height := 0
	for i, h := range rowH {
		if i > 0 {
			height += cellGap
		}
		height += h
	}
	dst := image.NewRGBA(image.Rect(0, 0, width+2*sheetMargin, height+2*sheetMargin))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(color.NRGBA{R: 0x14, G: 0x14, B: 0x14, A: 0xff}), image.Point{}, draw.Src)
	y := sheetMargin
	for i, row := range rows {
		x := sheetMargin
		for j, cell := range row {
			b := cell.Bounds()
			draw.Draw(dst, image.Rect(x, y, x+b.Dx(), y+b.Dy()), cell, b.Min, draw.Src)
			x += b.Dx()
			if j+1 < len(row) {
				x += cellGap
			}
		}
		y += rowH[i]
		if i+1 < len(rows) {
			y += cellGap
		}
	}
	return dst
}

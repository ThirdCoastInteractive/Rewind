//go:build ignore

// Emit the same editor fragments that the authenticated page delivers.
package main

import (
	"context"
	"os"

	"github.com/a-h/templ"
	"thirdcoast.systems/rewind/cmd/web/templates"
)

func main() {
	for _, component := range []templ.Component{templates.CreativeAudio(), templates.CreativeStory(), templates.CreativeVisual()} {
		if err := component.Render(context.Background(), os.Stdout); err != nil {
			panic(err)
		}
	}
}

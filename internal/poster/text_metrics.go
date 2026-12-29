package poster

import "image"

// TextBounds returns the rasterized ink bounds for one text layer, including
// the selected font, outline, shadow, rotation, and anchor.
func TextBounds(spec Spec, layer Layer) image.Rectangle {
	return textOutputRect(spec, layer)
}

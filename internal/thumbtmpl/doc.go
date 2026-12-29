// Package thumbtmpl is the shared thumbnail template model.
//
// A template is a versioned composition in fractions of the canvas. The
// renderer picks the pixel size. Legacy stitch thumbnail layers stay in
// pixels and convert with the canvas they were authored at.
//
// Decisions locked here:
//
//   - Units are fractions of the canvas. Font size, stroke, shadow, glow,
//     border, and padding are fractions of canvas height. A legacy pixel
//     value is divided by the authored canvas, never treated as a fraction.
//   - Opacity nil means fully opaque. Zero is transparent.
//   - Anchor is the point (X, Y) refers to. The default anchor is center.
//   - Missing aspect variants scale (fractions already adapt) unless Reflow
//     is stack, which turns a side-by-side pair into a vertical stack, or
//     reject, which errors.
//   - Landscape defaults to 1920x1080. Portrait defaults to 1080x1920.
//     The upload copy must be under 2 MiB. Landscape stays at least 1280x720.
//   - A hardcoded font is checked at render time against installed faces.
//     An unknown family is an error. There is no silent fallback. {font}
//     comes from the show theme. Komika and Impact are upload-only because
//     they are not bundled OFL faces. The bundled impact-style face is
//     Archivo Black.
//   - two_tone on a legacy preset maps to emphasis on word index 1, colored
//     with fill2 or accent. It does not paint the word white.
//   - Emotion labels are empty unless a real classifier produced them.
//     Intensity falls back to the face detector score. Eyes-open is omitted
//     when there are no landmarks.
//   - make_thumbnail with a template creates and selects a draft only when
//     the project is not in review, approved, scheduled, or published.
//     A protected project is an error and writes nothing. The legacy call
//     with no template still renders 1280x720.
//   - Font files stay in pkg/typefaces. thumbnail_assets stores stickers,
//     arrows, bursts, textures, and logos.
package thumbtmpl

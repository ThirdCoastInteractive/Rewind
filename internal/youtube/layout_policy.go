package youtube

import (
	"fmt"

	"thirdcoast.systems/rewind/internal/stitch"
)

// ValidateShortsLayout requires an intentional source composition for each media segment.
// The separate visual check verifies its visible faces and all layout spans.
func ValidateShortsLayout(doc stitch.Document) error {
	for _, seg := range doc.Segments {
		if seg.Type == "gap" || seg.Type == "title" {
			continue
		}
		// Existing multicam shots override the segment's teaser layout.
		if len(seg.Shots) > 0 && len(seg.Crops) > 0 {
			continue
		}
		if seg.Layout == nil || seg.Layout.Mode == stitch.TeaserLayoutPreserveScene {
			return fmt.Errorf("Shorts segment %s needs an existing crop layout; use get_source_layout or suggest_stack_layout, then set_teaser_layout and re-export", seg.ID)
		}
		if err := seg.Layout.Validate(); err != nil {
			return fmt.Errorf("Shorts segment %s layout: %w", seg.ID, err)
		}
	}
	return nil
}

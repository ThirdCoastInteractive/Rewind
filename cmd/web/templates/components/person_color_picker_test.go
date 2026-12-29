package components

import (
	"context"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/people"
)

func TestPersonColorPickerOmitsAnEmptyDataStarHandler(t *testing.T) {
	var html strings.Builder
	swatches := []people.ColorSwatch{{Family: "Coral", Color: "#da7871"}}
	if err := PersonColorPicker(swatches, "personColorChoice", "").Render(context.Background(), &html); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(html.String(), `data-on:input=""`) {
		t.Fatal("an empty input handler stops DataStar scanning the save button")
	}
	if !strings.Contains(html.String(), `data-bind="personColorChoice"`) || !strings.Contains(html.String(), `aria-label="Coral"`) {
		t.Fatal("picker did not render the editable hex field and palette choice")
	}
}

package video_api

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/starfederation/datastar-go/datastar"
)

func parseMLPauseInput(r *http.Request, datastarSignals bool) (bool, error) {
	if datastarSignals {
		var input struct {
			MLPaused *bool `json:"mlPaused"`
			Paused   *bool `json:"paused"`
		}
		if err := datastar.ReadSignals(r, &input); err != nil {
			return false, err
		}
		if input.MLPaused != nil {
			return *input.MLPaused, nil
		}
		if input.Paused != nil {
			return *input.Paused, nil
		}
		return false, fmt.Errorf("missing paused signal")
	}
	var input struct {
		Paused *bool `json:"paused"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		return false, err
	}
	if input.Paused == nil {
		return false, fmt.Errorf("missing paused value")
	}
	return *input.Paused, nil
}

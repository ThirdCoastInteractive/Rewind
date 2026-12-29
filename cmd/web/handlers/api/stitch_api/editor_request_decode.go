package stitch_api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"

	"thirdcoast.systems/rewind/internal/stitch"
)

func (request *editorRequest) UnmarshalJSON(data []byte) error {
	type plain editorRequest
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var decoded plain
	if err := decoder.Decode(&decoded); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("editor request must contain one JSON value")
		}
		return err
	}
	*request = editorRequest(decoded)
	return stitch.MarkExplicitCaptionPositions(data, request.Operations)
}

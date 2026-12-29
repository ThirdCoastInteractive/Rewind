package download

import (
	"context"
	"errors"

	"thirdcoast.systems/rewind/pkg/ytdlp"
)

var errEmptyKickInfo = errors.New("empty kick info")

func ytdlpInfo(ctx context.Context, rawURL string) ([]byte, error) {
	info, err := ytdlp.New().GetInfo(ctx, rawURL, "--no-playlist")
	if err != nil {
		return nil, err
	}
	if info == nil || len(info.Raw) == 0 {
		return nil, errEmptyKickInfo
	}
	return append([]byte(nil), info.Raw...), nil
}

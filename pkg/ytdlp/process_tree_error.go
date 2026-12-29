package ytdlp

import "errors"

var ErrProcessTreeStillRunning = errors.New("yt-dlp process group did not stop")

package runner

// FailureCap is the number of failures that marks a video failed.
// Attempt only classifies the counter. Starting again belongs to the caller.
const FailureCap = 3

// State is the runner's view of one video.
type State string

const (
	Running State = "running"
	Waiting State = "waiting"
	Paused  State = "paused"
	Failed  State = "failed"
	Done    State = "done"
)

// Attempt returns failed once the counter reaches FailureCap, and running otherwise.
func Attempt(failures int) State {
	if failures >= FailureCap {
		return Failed
	}
	return Running
}

// Video is one candidate for the GPU. List is "open" or "sweep".
// StartedAt is larger when the video was started more recently.
type Video struct {
	ID        string
	List      string
	StartedAt int64
	Running   bool
	Paused    bool
}

// Pick returns the runnable video to work. Open beats sweep.
// A newer StartedAt wins inside one list. Paused videos are skipped.
// Sweep videos are not runnable when sweepOn is false.
func Pick(videos []Video, sweepOn bool) (Video, bool) {
	var open Video
	var openOK bool
	var sweep Video
	var sweepOK bool
	for _, v := range videos {
		if v.Paused {
			continue
		}
		switch v.List {
		case "open":
			if !openOK || v.StartedAt > open.StartedAt {
				open = v
				openOK = true
			}
		case "sweep":
			if !sweepOn {
				continue
			}
			if !sweepOK || v.StartedAt > sweep.StartedAt {
				sweep = v
				sweepOK = true
			}
		}
	}
	if openOK {
		return open, true
	}
	if sweepOK {
		return sweep, true
	}
	return Video{}, false
}

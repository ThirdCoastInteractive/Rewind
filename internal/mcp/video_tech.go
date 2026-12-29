package mcp

import (
	"strconv"
	"strings"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/videoinfo"
)

// videoTechnicalFields returns upload date and probe resolution for get_video.
// A nil video returns an empty map. Unset dates and a nil probe omit those keys.
func videoTechnicalFields(v *db.Video) map[string]any {
	out := map[string]any{}
	if v == nil {
		return out
	}
	if v.UploadDate.Valid && v.UploadDate.Time.Year() != 0 {
		if date, ok := formatUploadDate(v.UploadDate).(string); ok && date != "" {
			out["upload_date"] = date
		}
	}
	stream, ok := primaryVideoStream(v.ProbeData)
	if !ok {
		return out
	}
	if stream.Width > 0 {
		out["width"] = stream.Width
	}
	if stream.Height > 0 {
		out["height"] = stream.Height
	}
	if fps := probeStreamFPS(stream); fps > 0 {
		out["fps"] = fps
	}
	return out
}

// videoPublishFields adds the get_video publish keys. upload_date, width,
// height, and fps stay on videoTechnicalFields.
func videoPublishFields(v *db.Video) map[string]any {
	out := map[string]any{}
	if v == nil {
		return out
	}
	if v.UploadDate.Valid && v.UploadDate.Time.Year() != 0 {
		if date, ok := formatUploadDate(v.UploadDate).(string); ok && date != "" {
			out["published_at"] = date
		}
	}
	if v.DurationSeconds != nil {
		out["duration"] = *v.DurationSeconds
	}
	return out
}

func primaryVideoStream(info *videoinfo.ProbeInfo) (videoinfo.ProbeStream, bool) {
	if info == nil {
		return videoinfo.ProbeStream{}, false
	}
	for _, stream := range info.Streams {
		if stream.CodecType == "video" {
			return stream, true
		}
	}
	return videoinfo.ProbeStream{}, false
}

// probeStreamFPS parses avg_frame_rate, then r_frame_rate.
// ProbeStream has no numeric fps field.
func probeStreamFPS(stream videoinfo.ProbeStream) float64 {
	if fps := parseRationalRate(stream.AvgFrameRate); fps > 0 {
		return fps
	}
	return parseRationalRate(stream.RFrameRate)
}

func parseRationalRate(rate string) float64 {
	rate = strings.TrimSpace(rate)
	if rate == "" || rate == "N/A" {
		return 0
	}
	numStr, denStr, slash := strings.Cut(rate, "/")
	num, err := strconv.ParseFloat(strings.TrimSpace(numStr), 64)
	if err != nil || num <= 0 {
		return 0
	}
	if !slash {
		return num
	}
	den, err := strconv.ParseFloat(strings.TrimSpace(denStr), 64)
	if err != nil || den == 0 {
		return 0
	}
	return num / den
}

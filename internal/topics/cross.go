package topics

// CrossClip is one tight moment used to follow a subject across videos.
type CrossClip struct {
	ID         string
	VideoID    string
	Title      string
	Hook       string
	VideoTitle string
	Uploader   string
	ChannelKey string
	Start      float64
	End        float64
}

// PickCrossClips keeps one moment per video and alternates sources so a
// single channel does not fill the page. Fewer than two videos is not a cross-video track.
func PickCrossClips(in []CrossClip, limit int) []CrossClip {
	if limit <= 0 {
		limit = 6
	}
	seen := map[string]bool{}
	var perVideo []CrossClip
	for _, m := range in {
		if m.VideoID == "" || seen[m.VideoID] {
			continue
		}
		dur := m.End - m.Start
		if dur < 8 || dur > 50 {
			continue
		}
		seen[m.VideoID] = true
		perVideo = append(perVideo, m)
	}
	if len(perVideo) < 2 {
		return nil
	}
	order := make([]string, 0, len(perVideo))
	buckets := map[string][]CrossClip{}
	for _, m := range perVideo {
		key := m.ChannelKey
		if key == "" {
			key = "video:" + m.VideoID
		}
		if _, ok := buckets[key]; !ok {
			order = append(order, key)
		}
		buckets[key] = append(buckets[key], m)
	}
	out := make([]CrossClip, 0, limit)
	for len(out) < limit {
		took := false
		for _, key := range order {
			if len(buckets[key]) == 0 {
				continue
			}
			out = append(out, buckets[key][0])
			buckets[key] = buckets[key][1:]
			took = true
			if len(out) == limit {
				break
			}
		}
		if !took {
			break
		}
	}
	return out
}

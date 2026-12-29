package runner

const (
	minScore  = 0.85
	minMargin = 0.10
)

// Candidate is one person compared with a speaker.
type Candidate struct {
	PersonID string
	Score    float64
	Margin   float64
	Host     bool
}

// Match returns one person id. An empty result is a finished comparison, not an error.
// A manual speaker is left unmatched. A qualifying host beats any guest.
func Match(cands []Candidate, manual bool) (personID string, ok bool) {
	if manual {
		return "", false
	}
	var host Candidate
	var hostOK bool
	var guest Candidate
	var guestOK bool
	for _, c := range cands {
		if c.Score < minScore || c.Margin < minMargin {
			continue
		}
		if c.Host {
			if !hostOK || c.Score > host.Score {
				host = c
				hostOK = true
			}
			continue
		}
		if !guestOK || c.Score > guest.Score {
			guest = c
			guestOK = true
		}
	}
	if hostOK {
		return host.PersonID, true
	}
	if guestOK {
		return guest.PersonID, true
	}
	return "", false
}

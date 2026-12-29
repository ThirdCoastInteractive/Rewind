package people

import (
	"context"
	"encoding/json"
	"strings"
)

// Segment is one time range where a person speaks on one video.
// Partial is set when the identity has no turn start and end.
type Segment struct {
	VideoID   string
	Start     *float64
	End       *float64
	SpeakerID string
	Partial   bool
}

type rawTurn struct {
	Start   *float64 `json:"start"`
	End     *float64 `json:"end"`
	Speaker string   `json:"speaker"`
}

// SegmentsForSpeaker expands one identity's turn JSON. A speaker with no
// timed turn is one partial row, not a guess.
func SegmentsForSpeaker(videoID, speaker string, turns json.RawMessage) []Segment {
	speaker = strings.TrimSpace(speaker)
	partial := Segment{VideoID: videoID, SpeakerID: speaker, Partial: true}
	if len(turns) == 0 || string(turns) == "null" {
		return []Segment{partial}
	}
	var raw []rawTurn
	if err := json.Unmarshal(turns, &raw); err != nil {
		return []Segment{partial}
	}
	out := make([]Segment, 0, len(raw))
	for _, turn := range raw {
		if speaker != "" && !strings.EqualFold(strings.TrimSpace(turn.Speaker), speaker) {
			continue
		}
		seg := Segment{VideoID: videoID, SpeakerID: speaker}
		if seg.SpeakerID == "" {
			seg.SpeakerID = strings.TrimSpace(turn.Speaker)
		}
		if turn.Start == nil || turn.End == nil || *turn.End <= *turn.Start {
			seg.Partial = true
			if turn.Start != nil {
				start := *turn.Start
				seg.Start = &start
			}
			if turn.End != nil {
				end := *turn.End
				seg.End = &end
			}
		} else {
			start, end := *turn.Start, *turn.End
			seg.Start = &start
			seg.End = &end
		}
		out = append(out, seg)
	}
	if len(out) == 0 {
		return []Segment{partial}
	}
	return out
}

// Segments lists ranges where personID speaks. An unknown person is
// person not found. An empty list means the person has no speaker rows.
func (s *Store) Segments(ctx context.Context, personID, videoID string) ([]Segment, error) {
	if _, err := s.Get(ctx, personID); err != nil {
		return nil, err
	}
	person, err := parsePersonID(personID)
	if err != nil {
		return nil, err
	}
	video, err := optionalUUIDArg(videoID, "video id")
	if err != nil {
		return nil, err
	}
	pool := s.pool()
	if pool == nil {
		return nil, ErrDatabaseUnavailable
	}
	rows, err := sqlcQueries(pool).SegmentsArgs(ctx, person, video)
	if err != nil {
		return nil, err
	}
	var out []Segment
	for _, sqlcRow := range rows {
		var vid, speaker string
		var turns []byte
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&vid, sqlcRow.IVideoID); err != nil {
				return err
			}
			if err := sqlcAssign(&speaker, sqlcRow.Speaker); err != nil {
				return err
			}
			if err := sqlcAssign(&turns, sqlcRow.Turns); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return nil, err
		}
		out = append(out, SegmentsForSpeaker(vid, speaker, turns)...)
	}
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = []Segment{}
	}
	return out, nil
}

// ShowCast is the host, co-host, guest, and subject roster of one show.
type ShowCast struct {
	ShowCreatorID string
	Hosts         []Person
	CoHosts       []Person
	Guests        []Person
	Subjects      []Person
}

const showCastSQL = `
SELECT p.id::text, p.name, ` + personAliasJSON + `, coalesce(p.wiki_slug, ''), h.role
FROM person_shows h
JOIN people p ON p.id = h.person_id
WHERE h.show_creator_id = $1
  AND NOT p.hidden
  AND p.merged_into IS NULL
ORDER BY h.role, lower(p.name), p.id
`

// ShowCast loads person_shows for one show creator. An unknown show is
// show not found.
func (s *Store) ShowCast(ctx context.Context, showCreatorID string) (ShowCast, error) {
	show, err := optionalUUIDArg(showCreatorID, "show creator id")
	if err != nil || !show.Valid {
		if err != nil {
			return ShowCast{}, err
		}
		return ShowCast{}, ErrShowNotFound
	}
	pool := s.pool()
	if pool == nil {
		return ShowCast{}, ErrDatabaseUnavailable
	}
	var exists bool
	if err := func() error {
		v, err := sqlcQueries(pool).SegmentsShowCastArgs(ctx, show)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&exists, v); err != nil {
			return err
		}
		return nil
	}(); err != nil {
		return ShowCast{}, err
	}
	if !exists {
		return ShowCast{}, ErrShowNotFound
	}
	rows, err := pool.Query(ctx, showCastSQL, show)
	if err != nil {
		return ShowCast{}, err
	}
	defer rows.Close()
	cast := ShowCast{ShowCreatorID: strings.TrimSpace(showCreatorID)}
	for rows.Next() {
		var person Person
		var rawAliases string
		var role string
		if err := rows.Scan(&person.ID, &person.Name, &rawAliases, &person.WikiSlug, &role); err != nil {
			return ShowCast{}, err
		}
		aliases, err := decodeAliases(rawAliases)
		if err != nil {
			return ShowCast{}, err
		}
		person.Aliases = aliases
		person.WikiTree = WikiTree
		switch role {
		case RoleHost:
			cast.Hosts = append(cast.Hosts, person)
		case RoleCoHost:
			cast.CoHosts = append(cast.CoHosts, person)
		case RoleSubject:
			cast.Subjects = append(cast.Subjects, person)
		default:
			cast.Guests = append(cast.Guests, person)
		}
	}
	if err := rows.Err(); err != nil {
		return ShowCast{}, err
	}
	return cast, nil
}

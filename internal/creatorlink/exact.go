package creatorlink

import (
	"context"
	"errors"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"thirdcoast.systems/rewind/internal/channelid"
	"thirdcoast.systems/rewind/internal/creators"
	"thirdcoast.systems/rewind/internal/db"
)

var opaqueIdentity = regexp.MustCompile(`(?i)^[0-9a-f]{32,64}$`)

// Candidate is a reviewable exact match among channels that already exist.
type Candidate struct {
	Key       string
	Name      string
	Reason    string
	CreatorID string
	Channels  []creators.Channel
}

// Candidates returns exact name or recognizable profile-handle matches that
// cross platform boundaries. It never joins candidates transitively.
func Candidates(channels []creators.Channel) []Candidate {
	eligible := make([]creators.Channel, 0, len(channels))
	for _, ch := range channels {
		presentation := channelid.Present(ch.Platform, ch.Name, ch.Handle, ch.URL)
		if !presentation.Groupable && !ch.Groupable {
			continue
		}
		ch.Platform, ch.Name, ch.Handle = presentation.Platform, presentation.Name, presentation.Handle
		eligible = append(eligible, ch)
	}
	channels = eligible
	byToken := map[string][]int{}
	for i, ch := range channels {
		for _, token := range channelTokens(ch) {
			byToken[token.key] = append(byToken[token.key], i)
		}
	}

	type candidateWithToken struct {
		candidate Candidate
		token     string
	}
	bySet := map[string]candidateWithToken{}
	for token, indexes := range byToken {
		platforms := map[string]bool{}
		memberIDs := map[string]bool{}
		members := make([]creators.Channel, 0, len(indexes))
		for _, index := range indexes {
			ch := channels[index]
			platform := matchPlatform(ch.Platform)
			id := strings.TrimSpace(ch.ID)
			if platform == "" || id == "" || memberIDs[id] {
				continue
			}
			platforms[platform] = true
			memberIDs[id] = true
			members = append(members, ch)
		}
		if len(platforms) < 2 || len(members) < 2 || allInSameCreator(members) {
			continue
		}
		sort.Slice(members, func(i, j int) bool {
			if members[i].Platform != members[j].Platform {
				return members[i].Platform < members[j].Platform
			}
			if members[i].Name != members[j].Name {
				return members[i].Name < members[j].Name
			}
			return members[i].ID < members[j].ID
		})
		key := exactKey(members)
		candidate := Candidate{
			Key:       key,
			Name:      candidateName(members, token),
			Reason:    tokenReason(token),
			CreatorID: singleCreatorID(members),
			Channels:  members,
		}
		if previous, ok := bySet[key]; !ok || token < previous.token {
			bySet[key] = candidateWithToken{candidate: candidate, token: token}
		}
	}

	out := make([]Candidate, 0, len(bySet))
	for _, entry := range bySet {
		out = append(out, entry.candidate)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Key < out[j].Key
	})
	return out
}

// List reads existing channels and hides only exact channel sets previously
// dismissed. A changed membership gets a new key and is suggested again.
func List(ctx context.Context, dbc *db.DatabaseConnection) ([]Candidate, error) {
	if dbc == nil || dbc.Pool == nil {
		return nil, errors.New("creatorlink: nil database connection")
	}
	channels, err := creators.New(dbc).Channels(ctx)
	if err != nil {
		return nil, err
	}
	return ListFromChannels(ctx, dbc, channels)
}

// ListFromChannels reuses a complete channel snapshot already loaded by a
// caller. Filtering or pagination must happen after supplying this snapshot.
// Dismissals remain freshly read; this does not cache grouping state.
func ListFromChannels(ctx context.Context, dbc *db.DatabaseConnection, channels []creators.Channel) ([]Candidate, error) {
	if dbc == nil || dbc.Pool == nil {
		return nil, errors.New("creatorlink: nil database connection")
	}
	keys, err := dbc.Queries(ctx).ListDismissedExactCreatorSuggestions(ctx)
	if err != nil {
		return nil, err
	}
	dismissed := map[string]bool{}
	for _, key := range keys {
		dismissed[key] = true
	}

	return filterDismissed(Candidates(channels), dismissed), nil
}

func filterDismissed(candidates []Candidate, dismissed map[string]bool) []Candidate {
	out := make([]Candidate, 0, len(candidates))
	for _, candidate := range candidates {
		if !dismissed[candidate.Key] {
			out = append(out, candidate)
		}
	}
	return out
}

// DismissExact persists a dismissal only when the candidate and every channel
// snapshot still match the current database state.
func DismissExact(ctx context.Context, dbc *db.DatabaseConnection, key string, expected []creators.Selection) error {
	if dbc == nil || dbc.Pool == nil {
		return errors.New("creatorlink: nil database connection")
	}
	if !strings.HasPrefix(key, "exact:") || len(expected) < 2 {
		return ErrExactCandidateChanged
	}
	q, tx, err := dbc.NewWithTX(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := q.LockCreatorGroupingMutation(ctx); err != nil {
		return err
	}
	channels, err := creators.New(dbc).ChannelsWithQueries(ctx, q)
	if err != nil {
		return err
	}
	var candidate *Candidate
	for _, current := range Candidates(channels) {
		if current.Key == key {
			copy := current
			candidate = &copy
			break
		}
	}
	if candidate == nil || !matchesSnapshots(candidate.Channels, expected) {
		return ErrExactCandidateChanged
	}
	_, err = q.DismissExactCreatorSuggestion(ctx, &db.DismissExactCreatorSuggestionParams{
		ProposedName: candidate.Name,
		ChannelKey:   candidate.Key,
	})
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ErrExactCandidateChanged indicates the displayed candidate is stale.
var ErrExactCandidateChanged = errors.New("exact creator suggestion changed; refresh Creators and review it again")

type exactToken struct {
	key, kind string
}

func channelTokens(ch creators.Channel) []exactToken {
	presentation := channelid.Present(ch.Platform, ch.Name, ch.Handle, ch.URL)
	if !presentation.Groupable && !ch.Groupable {
		return nil
	}
	seen := map[string]bool{}
	var tokens []exactToken
	add := func(raw, kind string) {
		key := normalizeToken(raw)
		if key == "" || seen[key] {
			return
		}
		seen[key] = true
		tokens = append(tokens, exactToken{key: key, kind: kind})
	}
	add(presentation.Name, "name")
	add(presentation.Handle, "handle")
	return tokens
}

func normalizeToken(raw string) string {
	value := strings.TrimSpace(raw)
	if value == "" || strings.Contains(value, "://") || strings.HasPrefix(strings.ToLower(value), "www.") {
		return ""
	}
	value = strings.TrimPrefix(value, "@")
	var b strings.Builder
	for _, r := range strings.ToLower(value) {
		if !unicode.IsSpace(r) {
			b.WriteRune(r)
		}
	}
	value = b.String()
	if value == "" || allDigits(value) || isNativeChannelID(value) || opaqueIdentity.MatchString(value) {
		return ""
	}
	switch value {
	case "unknown", "n/a", "na", "none", "null", "source", "channel", "unknownchannel":
		return ""
	}
	return value
}

func allDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

func isNativeChannelID(value string) bool {
	upper := strings.ToUpper(value)
	if !strings.HasPrefix(upper, "UC") || len(upper) < 20 {
		return false
	}
	for _, r := range upper[2:] {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '-' {
			return false
		}
	}
	return true
}

func matchPlatform(platform string) string {
	value := strings.ToLower(strings.TrimSpace(platform))
	switch value {
	case "twitter", "twitter.com", "x.com", "x":
		return "x"
	case "youtube.com", "youtu.be", "youtube":
		return "youtube"
	case "twitch.tv", "twitch":
		return "twitch"
	case "rumble.com", "rumble":
		return "rumble"
	case "kick.com", "kick":
		return "kick"
	default:
		return value
	}
}

func exactKey(channels []creators.Channel) string {
	ids := make([]string, 0, len(channels))
	for _, ch := range channels {
		if id := strings.TrimSpace(ch.ID); id != "" {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return "exact:" + strings.Join(ids, ",")
}

func allInSameCreator(channels []creators.Channel) bool {
	if len(channels) == 0 || strings.TrimSpace(channels[0].CreatorID) == "" {
		return false
	}
	creatorID := channels[0].CreatorID
	for _, ch := range channels[1:] {
		if ch.CreatorID != creatorID {
			return false
		}
	}
	return true
}

func singleCreatorID(channels []creators.Channel) string {
	creatorID := ""
	for _, ch := range channels {
		if ch.CreatorID == "" {
			continue
		}
		if creatorID != "" && creatorID != ch.CreatorID {
			return ""
		}
		creatorID = ch.CreatorID
	}
	return creatorID
}

func candidateName(channels []creators.Channel, token string) string {
	best := ""
	for _, ch := range channels {
		if normalizeToken(ch.Name) == token {
			name := strings.TrimSpace(ch.Name)
			if betterDisplayName(name, best) {
				best = name
			}
		}
	}
	if best != "" {
		return best
	}
	return "@" + token
}

func betterDisplayName(candidate, current string) bool {
	if current == "" {
		return true
	}
	candidateHasSpaces := strings.ContainsAny(candidate, " \t")
	currentHasSpaces := strings.ContainsAny(current, " \t")
	if candidateHasSpaces != currentHasSpaces {
		return candidateHasSpaces
	}
	if len(candidate) != len(current) {
		return len(candidate) > len(current)
	}
	return candidate < current
}

func tokenReason(token string) string {
	return "Exact name or profile handle match: " + token
}

func matchesSnapshots(channels []creators.Channel, expected []creators.Selection) bool {
	if len(channels) != len(expected) {
		return false
	}
	byID := make(map[string]creators.Selection, len(expected))
	for _, snapshot := range expected {
		if snapshot.ID == "" || byID[snapshot.ID].ID != "" {
			return false
		}
		byID[snapshot.ID] = snapshot
	}
	for _, ch := range channels {
		snapshot, ok := byID[ch.ID]
		if !ok || snapshot.CreatorID != ch.CreatorID || snapshot.UpdatedAt != ch.UpdatedAt {
			return false
		}
	}
	return true
}

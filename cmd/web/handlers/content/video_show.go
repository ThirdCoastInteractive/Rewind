package content

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/showattr"
	"thirdcoast.systems/rewind/internal/videoshows"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// HandleVideoShowSave serves POST /videos/:id/show.
// An empty show_creator_id stores NULL. A person or a channel is not a show
// and is sent back with no write. A show id is stored even when that creator
// also publishes the video. The publishing channel row is left alone.
func HandleVideoShowSave(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(302, "/login")
		}

		videoUUID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		videoRow, err := common.RequireVideo(c, dbc.Queries(ctx), videoUUID, plugin.ActionVideoWrite)
		if err != nil || videoRow == nil {
			return c.String(404, "video not found")
		}

		back := "/videos/" + videoUUID.String()
		writer := videoshows.New(dbc.Pool)
		raw := strings.TrimSpace(c.FormValue("show_creator_id"))
		if raw == "" {
			if err := writer.ReplaceLegacy(ctx, videoUUID, videoRow.TenantID, nil, userID.String()); err != nil {
				slog.Error("clear video show", "error", err, "video_id", videoUUID)
				return c.String(http.StatusInternalServerError, "failed to update show")
			}
			return c.Redirect(http.StatusSeeOther, back)
		}

		showID, err := common.ParseUUID(raw)
		if err != nil || !showID.Valid {
			return c.Redirect(http.StatusSeeOther, back)
		}
		pick, ok, err := loadShowCandidate(ctx, dbc, showID)
		if err != nil {
			slog.Error("check video show creator", "error", err, "video_id", videoUUID, "show_creator_id", showID)
			return c.String(http.StatusInternalServerError, "failed to update show")
		}
		if !ok || !includeShowCandidate(pick) {
			return c.Redirect(http.StatusSeeOther, back)
		}
		if err := writer.ReplaceLegacy(ctx, videoUUID, videoRow.TenantID, &showID, userID.String()); err != nil {
			slog.Error("set video show", "error", err, "video_id", videoUUID, "show_creator_id", showID)
			return c.String(http.StatusInternalServerError, "failed to update show")
		}
		return c.Redirect(http.StatusSeeOther, back)
	}
}

// loadVideoShow reads the part-of-show control. It does not write.
// Options stay empty; a show search fills them. Links and the channel name still load.
func loadVideoShow(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID, title string) templates.VideoShowForm {
	var form templates.VideoShowForm
	if dbc == nil || dbc.Pool == nil {
		return form
	}
	var publisher, channelName string
	err := func() error {
		v, err := sqlcQueries(dbc.Pool).VideoShowLoadVideoShowArgs(ctx, videoID)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&publisher, v.Coalesce); err != nil {
			return err
		}
		if err = sqlcAssign(&channelName, v.Uploader); err != nil {
			return err
		}
		return nil
	}()
	if err != nil {
		slog.Warn("load video show", "error", err, "video_id", videoID)
		return form
	}
	form.Loaded = true
	form.ChannelName = channelName
	links, err := dbc.Queries(ctx).ListEffectiveShowsForVideo(ctx, videoID)
	if err != nil {
		slog.Warn("load effective video shows", "error", err, "video_id", videoID)
		return form
	}
	for _, link := range links {
		row := templates.VideoShowLink{ID: link.ShowCreatorID.String(), Name: link.ShowName, Source: link.Source}
		if link.EpisodeNumber != nil {
			row.EpisodeNumber = fmt.Sprint(*link.EpisodeNumber)
		}
		if link.EpisodeDate.Valid {
			row.EpisodeDate = link.EpisodeDate.Time.Format("2006-01-02")
		}
		if link.Confidence != nil {
			row.Confidence = fmt.Sprintf("%.2f", *link.Confidence)
		}
		form.Links = append(form.Links, row)
	}
	_ = title
	_ = publisher
	return form
}

// showPick is one creator row the part-of-show picker may consider.
// Person is a home creator or a creator named like a person. Channel is a
// kind-channel row or a single-channel upload identity. Show is person_shows
// membership. dedupeShowPicks drops person and channel rows.
type showPick struct {
	ID           string
	Name         string
	Person       bool
	Channel      bool
	Show         bool
	Archived     bool
	ChannelCount int
}

// dedupeShowPicks collapses show rows that share a name. Names compare by
// trim and Unicode simple case fold. A blank name does not match any other
// row. The kept id is the selected id, else the suggestion id, else the
// roster show, else the row with more channels, else the lowest id.
// Selected and suggestion ids that are not already show rows are not inserted.
func dedupeShowPicks(picks []showPick, selectedID, suggestionID string) []showPick {
	selectedID = strings.TrimSpace(selectedID)
	suggestionID = strings.TrimSpace(suggestionID)
	var groups [][]int
	indexByKey := map[string]int{}
	for i, pick := range picks {
		if pick.Person || pick.Channel {
			continue
		}
		key := foldShowName(pick.Name)
		if key == "" {
			groups = append(groups, []int{i})
			continue
		}
		gi, ok := indexByKey[key]
		if !ok {
			indexByKey[key] = len(groups)
			groups = append(groups, []int{i})
			continue
		}
		groups[gi] = append(groups[gi], i)
	}
	if len(groups) == 0 {
		return nil
	}
	out := make([]showPick, 0, len(groups))
	for _, idxs := range groups {
		kept := picks[chooseShowPick(picks, idxs, selectedID, suggestionID)]
		kept.Person = false
		out = append(out, kept)
	}
	return out
}

func chooseShowPick(picks []showPick, idxs []int, selectedID, suggestionID string) int {
	best := idxs[0]
	selected := -1
	suggested := -1
	for _, i := range idxs {
		id := strings.TrimSpace(picks[i].ID)
		if selectedID != "" && id == selectedID {
			selected = i
		}
		if suggestionID != "" && id == suggestionID {
			suggested = i
		}
		if showPickBetter(picks[i], picks[best]) {
			best = i
		}
	}
	if selected >= 0 {
		return selected
	}
	if suggested >= 0 {
		return suggested
	}
	return best
}

// showPickBetter reports whether a should be kept instead of b when nothing
// is selected or suggested. A roster show wins, then the row with more
// channels, then the lowest id.
func showPickBetter(a, b showPick) bool {
	if a.Show != b.Show {
		return a.Show
	}
	if a.ChannelCount != b.ChannelCount {
		return a.ChannelCount > b.ChannelCount
	}
	return strings.TrimSpace(a.ID) < strings.TrimSpace(b.ID)
}

// foldShowName trims and maps a show name to its simple case-fold key.
// An empty key means the name is blank and must not collapse with others.
func foldShowName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	folded := make([]rune, 0, len(name))
	for _, r := range name {
		folded = append(folded, foldShowRune(r))
	}
	return string(folded)
}

func foldShowRune(r rune) rune {
	for {
		next := unicode.SimpleFold(r)
		if next <= r {
			return next
		}
		r = next
	}
}

func loadVideoShowIDs(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID) (selected string, publisher string, err error) {
	err = func() error {
		v, err := sqlcQueries(dbc.Pool).VideoShowLoadVideoShowIDsArgs(ctx, videoID)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&selected, v.Coalesce); err != nil {
			return err
		}
		if err = sqlcAssign(&publisher, v.Coalesce_2); err != nil {
			return err
		}
		return nil
	}()
	return normalizeCreatorID(selected), normalizeCreatorID(publisher), err
}

const showCandidateColumns = `
	SELECT c.id::text,
	       c.name,
	       (SELECT COUNT(*)::int FROM channels ch WHERE ch.creator_id = c.id),
	       EXISTS (SELECT 1 FROM person_shows h WHERE h.show_creator_id = c.id),
	       EXISTS (
	           SELECT 1
	           FROM people p
	           WHERE p.creator_id = c.id
	              OR (
	                  p.merged_into IS NULL
	                  AND NOT p.hidden
	                  AND btrim(c.name) <> ''
	                  AND (
	                      lower(btrim(p.name)) = lower(btrim(c.name))
	                      OR EXISTS (
	                          SELECT 1
	                          FROM unnest(p.aliases) AS alias
	                          WHERE btrim(alias) <> ''
	                            AND lower(btrim(alias)) = lower(btrim(c.name))
	                      )
	                  )
	              )
	       ),
	       c.archived_at IS NOT NULL
	FROM creators c
`

func loadShowCandidate(ctx context.Context, dbc *db.DatabaseConnection, id pgtype.UUID) (showPick, bool, error) {
	rows, err := dbc.Pool.Query(ctx, showCandidateColumns+`
		WHERE c.id = $1
	`, id)
	if err != nil {
		return showPick{}, false, err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return showPick{}, false, err
		}
		return showPick{}, false, nil
	}
	pick, err := scanShowPick(rows)
	if err != nil {
		return showPick{}, false, err
	}
	return pick, true, nil
}

type showPickScanner interface {
	Scan(dest ...any) error
}

func scanShowPick(row showPickScanner) (showPick, error) {
	var pick showPick
	var channelCount int32
	if err := row.Scan(&pick.ID, &pick.Name, &channelCount, &pick.Show, &pick.Person, &pick.Archived); err != nil {
		return showPick{}, err
	}
	pick.ID = normalizeCreatorID(pick.ID)
	pick.ChannelCount = int(channelCount)
	return normalizeShowPick(pick), nil
}

// prepareShowPicks keeps creators that can be a show. A person's home page,
// a creator named like a person, a kind-channel row, and a creator that is
// only a single channel upload identity stay out. Archived shells stay out.
func prepareShowPicks(picks []showPick) []showPick {
	if len(picks) == 0 {
		return nil
	}
	out := make([]showPick, 0, len(picks))
	for _, pick := range picks {
		pick = normalizeShowPick(pick)
		if includeShowCandidate(pick) {
			out = append(out, pick)
		}
	}
	return out
}

func normalizeShowPick(pick showPick) showPick {
	pick.ID = normalizeCreatorID(pick.ID)
	if pick.Channel {
		return pick
	}
	if !pick.Show && pick.ChannelCount < 2 {
		pick.Channel = true
	}
	return pick
}

// includeShowCandidate reports whether a row belongs in the part-of-show list.
// Membership in person_shows makes a creator a show even with one channel.
// Two or more channels is a grouped creator, not an upload identity.
func includeShowCandidate(pick showPick) bool {
	if strings.TrimSpace(pick.ID) == "" || pick.Archived || pick.Person || pick.Channel {
		return false
	}
	if pick.Show {
		return true
	}
	return pick.ChannelCount >= 2
}

// suggestVideoShow prefers a mirror or a unique title match. When that is
// silent, the publishing creator is the suggestion if it is itself a show.
// Kino 10-10 is published by Kino Casino, so the title does not have to
// contain the show name.
func suggestVideoShow(upload showattr.Upload, mates []showattr.Mate, shows []showattr.Show) (showattr.Suggestion, bool) {
	if suggestion, ok := showattr.Suggest(upload, mates, shows); ok {
		return suggestion, true
	}
	publisher := strings.TrimSpace(upload.PublishingCreatorID)
	if publisher == "" {
		return showattr.Suggestion{}, false
	}
	var hit *showattr.Show
	for i := range shows {
		if shows[i].CreatorID != publisher {
			continue
		}
		if hit != nil {
			return showattr.Suggestion{}, false
		}
		hit = &shows[i]
	}
	if hit == nil {
		return showattr.Suggestion{}, false
	}
	return showattr.Suggestion{ShowCreatorID: hit.CreatorID, ShowName: hit.Name, Reason: "publisher"}, true
}

// loadShowHostCreatorIDs maps a show creator to the personal creator ids of
// people listed as hosts of that show.
func loadShowHostCreatorIDs(ctx context.Context, dbc *db.DatabaseConnection) (map[string][]string, error) {
	rows, err := sqlcQueries(dbc.Pool).VideoShowLoadShowHostCreatorIDs(ctx)
	if err != nil {
		return nil, err
	}
	hosts := map[string][]string{}
	for _, sqlcRow := range rows {
		var showID, personCreatorID string
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&showID, sqlcRow.HShowCreatorID); err != nil {
				return err
			}
			if err := sqlcAssign(&personCreatorID, sqlcRow.PCreatorID); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return nil, err
		}
		showID = normalizeCreatorID(showID)
		personCreatorID = normalizeCreatorID(personCreatorID)
		if showID == "" || personCreatorID == "" {
			continue
		}
		hosts[showID] = appendCreatorID(hosts[showID], personCreatorID)
	}
	return hosts, err
}

func loadShowMates(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID) ([]showattr.Mate, error) {
	rows, err := sqlcQueries(dbc.Pool).VideoShowLoadShowMatesArgs(ctx, videoID)
	if err != nil {
		return nil, err
	}
	var mates []showattr.Mate
	for _, sqlcRow := range rows {
		var publisher string
		if err := sqlcAssign(&publisher, sqlcRow); err != nil {
			return nil, err
		}
		mates = append(mates, showattr.Mate{PublishingCreatorID: normalizeCreatorID(publisher)})
	}
	return mates, err
}

func normalizeCreatorID(id string) string {
	return strings.ToLower(strings.TrimSpace(id))
}

func appendCreatorID(ids []string, id string) []string {
	for _, existing := range ids {
		if existing == id {
			return ids
		}
	}
	return append(ids, id)
}

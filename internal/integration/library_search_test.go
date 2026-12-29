//go:build integration

package integration

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/search"
)

func TestLibraryScopedSearch(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	tx, err := dbc.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	q := dbc.Queries(ctx).WithTx(tx)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	user := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	video := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	uploader := uuid.NewString()
	exec("INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')", user, user.String())
	exec(`INSERT INTO videos(id,src,archived_by,title,uploader,media,video_path,duration_seconds,assets_status) VALUES($1,'https://example.com/watch?v=literal_%',$2,'Interview with Redbar',$3,'video','/fixture.mp4',120,'{"waveform":true,"preview":false}')`, video, user, uploader)
	exec(`INSERT INTO video_transcripts(video_id,lang,format,text,search,raw,cues) VALUES($1,'en','vtt','Redbar is watching. Title only is absent.',to_tsvector('simple','Redbar is watching. Title only is absent.'),'','[]')`, video)
	window, err := q.CreateContextWindow(ctx, &db.CreateContextWindowParams{VideoID: video, StartTs: 0, EndTs: 10, Title: "Comedy discussion", Summary: "A live interview", Topics: []string{}, Entities: []string{}, Origin: "mcp", TranscriptCueEvidence: []byte("[]"), BoundaryQuality: "cue", CreatedBy: user})
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		query  string
		assets []string
		want   int
	}{
		{"", nil, 1},
		{`interview intranscript:"Redbar is watching"`, nil, 1},
		{`unfindable intranscript:"Redbar is watching"`, nil, 0},
		{`intranscript:Redbar is watching`, nil, 1},
		{`intranscript:"Redbar watching"`, nil, 0},
		{`intranscript:Interview with Redbar`, nil, 0},
		{`intitle:"Interview" intranscript:"Redbar is watching"`, nil, 1},
		{`intitle:"missing" intranscript:"Redbar is watching"`, nil, 0},
		{`incontext:"Comedy discussion"`, nil, 1},
		{`intitle: “Interview with”`, nil, 1},
		{`intitle:"Interview Redbar"`, nil, 0},
		{`inurl:"literal_%"`, nil, 1},
		{`inurl:"literal__"`, nil, 0},
		{`intitle:""`, nil, 0},
		{`intranscript:"' & ! |"`, nil, 0},
		{"", []string{"context", "transcript", "waveform"}, 1},
		{"", []string{"context", "preview"}, 0},
		{"", []string{"seek"}, 0},
	} {
		t.Run(tt.query+":"+strings.Join(tt.assets, ","), func(t *testing.T) {
			compiled := search.ParseLibrary(tt.query)
			rows, err := q.ListVideosPaginated(ctx, &db.ListVideosPaginatedParams{Uploader: &uploader, Query: &compiled.General.Raw, Tsquery: &compiled.General.TSQuery, FieldClauses: compiled.FieldsJSON(), RequiredAssets: tt.assets, SortOrder: "newest", PageLimit: 24})
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) != tt.want {
				t.Fatalf("got %d rows, want %d", len(rows), tt.want)
			}
		})
	}
	ids := []pgtype.UUID{video}
	exec(`INSERT INTO context_windows(video_id,start_ts,end_ts,title,kind,parent_id,created_by)
        VALUES ($1,1,4,'Teaser','short',$2,$3)`, video, window.ID, user)
	spans, err := q.ListLibraryCoverageSpans(ctx, ids)
	if err != nil || len(spans) != 1 || spans[0].StartTs != 0 || spans[0].EndTs != 10 {
		t.Fatalf("expected the chapter without its short, got %v, %v", spans, err)
	}
	// The general context asset includes shorts, while coverage excludes them.
	exec("DELETE FROM context_windows WHERE parent_id=$1", window.ID)
	exec("UPDATE context_windows SET stale=true WHERE id=$1", window.ID)
	rows, err := q.ListVideosPaginated(ctx, &db.ListVideosPaginatedParams{Uploader: &uploader, RequiredAssets: []string{"context"}, SortOrder: "newest", PageLimit: 24})
	if err != nil || len(rows) != 0 {
		t.Fatalf("stale context matched: %d, %v", len(rows), err)
	}

	spans, err = q.ListLibraryCoverageSpans(ctx, ids)
	if err != nil || len(spans) != 0 {
		t.Fatalf("stale or short coverage %v, %v", spans, err)
	}

	t.Run("preferred transcript summary tracks edits", func(t *testing.T) {
		check := func(speech bool, end float64) {
			t.Helper()
			trs, err := q.ListLibraryTranscriptSummaries(ctx, ids)
			if err != nil || len(trs) != 1 {
				t.Fatalf("summary count %d: %v", len(trs), err)
			}
			tr := trs[0]
			if tr.HasSpeech == nil || *tr.HasSpeech != speech || tr.CueEnd == nil || *tr.CueEnd != end || tr.UnsummarizedText != "" || string(tr.UnsummarizedCues) != "[]" {
				t.Fatalf("summary %+v, want speech=%t end=%v", tr, speech, end)
			}
		}
		check(true, 0)
		exec(`INSERT INTO video_transcripts(video_id,lang,format,text,raw,cues)
            VALUES ($1,'de','vtt','hallo','','[{"start":0,"end":123,"text":"hallo"}]')`, video)
		exec(`UPDATE video_transcripts SET cues='[{"start":0,"end":100,"text":"[NO AUDIO]"},{"start":10,"end":20,"text":"(silence)"}]'
            WHERE video_id=$1 AND lang='en'`, video)
		check(false, 100)
		exec(`UPDATE video_transcripts SET cues='[{"start":0,"end":90,"text":"welcome"}]' WHERE video_id=$1 AND lang='en'`, video)
		check(true, 90)
		exec(`DELETE FROM video_transcripts WHERE video_id=$1 AND lang='en'`, video)
		check(true, 123)
		exec(`DELETE FROM library_transcript_summary WHERE transcript_id IN (SELECT id FROM video_transcripts WHERE video_id=$1)`, video)
		legacy, err := q.ListLibraryTranscriptSummaries(ctx, ids)
		if err != nil || len(legacy) != 1 || legacy[0].HasSpeech != nil || legacy[0].UnsummarizedText != "hallo" || !strings.Contains(string(legacy[0].UnsummarizedCues), "123") {
			t.Fatalf("legacy fallback %v: %v", legacy, err)
		}
	})
	t.Run("long transcript excerpts require a real match", func(t *testing.T) {
		for _, before := range []string{"", "embeddedneedle "} {
			var snippet string
			body := before + strings.Repeat("filler ", 500) + "actual needle here " + strings.Repeat("ending ", 500)
			err := tx.QueryRow(ctx, `SELECT library_transcript_excerpt($1, to_tsquery('simple','needle:*'),'needle')`, body).Scan(&snippet)
			if err != nil || !strings.Contains(snippet, "actual needle") || len(snippet) > 400 {
				t.Fatalf("excerpt %q: %v", snippet, err)
			}
		}
	})

	t.Run("explicit sources and title relevance", func(t *testing.T) {
		uploader := uuid.NewString()
		insertVideo := func(title, description string) pgtype.UUID {
			id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
			exec(`INSERT INTO videos(id,src,archived_by,title,description,uploader,media,video_path,search)
				VALUES ($1,$1::uuid::text,$2,$3,$4,$5,'video','/fixture.mp4',video_search_vector($3,$5,NULL,$4))`,
				id, user, title, description, uploader)
			return id
		}
		titleHit := insertVideo("Auroracable segment", "")
		descriptionHit := insertVideo("New session", strings.Repeat("Auroracable ", 50))
		speechHit := insertVideo("Caption session", "")
		chapterHit := insertVideo("Chapters session", "")
		commentHit := insertVideo("Comments session", "")
		splitComment := insertVideo("Split comment session", "")
		exec(`INSERT INTO video_transcripts(video_id,lang,format,text,search,raw,cues)
			VALUES ($1,'en','vtt','Auroracable captions',to_tsvector('simple','Auroracable captions'),'','[]')`, speechHit)
		_, err := q.CreateContextWindow(ctx, &db.CreateContextWindowParams{
			VideoID: chapterHit, StartTs: 0, EndTs: 10, Title: "Auroracable chapter", Origin: "mcp",
			Topics: []string{}, Entities: []string{}, TranscriptCueEvidence: []byte("[]"), BoundaryQuality: "cue", CreatedBy: user,
		})
		if err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO video_comments(video_id,source,comment_id,text,raw,search)
			SELECT id, 'fixture', comment_id, body, '{}'::jsonb, to_tsvector('simple', body)
			FROM (VALUES ($1::uuid, 'whole', 'Auroracable reply'),
			             ($2::uuid, 'first', 'Auroracable'), ($2::uuid, 'second', 'reply')) c(id, comment_id, body)`,
			commentHit, splitComment)

		for _, tt := range []struct {
			scope, query string
			want         []pgtype.UUID
		}{
			{"library", "auroracable", []pgtype.UUID{titleHit, descriptionHit}},
			{"library", "auroracable—seg", []pgtype.UUID{titleHit}},
			{"library", "“Auroracable segment”", []pgtype.UUID{titleHit}},
			{"transcript", "auroracable", []pgtype.UUID{speechHit}},
			{"chapter", "auroracable", []pgtype.UUID{chapterHit}},
			{"comments", "auroracable reply", []pgtype.UUID{commentHit}},
			{"comments", `"auroracable reply"`, []pgtype.UUID{commentHit}},
		} {
			compiled := search.ParseLibrary(tt.query).General
			rows, err := q.ListVideosPaginated(ctx, &db.ListVideosPaginatedParams{
				Uploader: &uploader, Query: &compiled.Raw, Tsquery: &compiled.TSQuery,
				SearchIn: &tt.scope, SortOrder: "relevance", PageLimit: 24,
			})
			if err != nil || len(rows) != len(tt.want) {
				t.Fatalf("%s %q returned %d rows, want %d: %v", tt.scope, tt.query, len(rows), len(tt.want), err)
			}
			if tt.scope == "comments" && !strings.Contains(rows[0].SearchMatchSnippet, "Auroracable reply") {
				t.Fatalf("expected excerpt from a matching comment, got %q", rows[0].SearchMatchSnippet)
			}
			if tt.scope == "transcript" {
				snippets, err := q.ListLibraryTranscriptSnippets(ctx, &db.ListLibraryTranscriptSnippetsParams{VideoIds: tt.want, Tsquery: compiled.TSQuery, RawQuery: compiled.Raw})
				if err != nil || len(snippets) != 1 || snippets[0].VideoID != speechHit || snippets[0].Snippet == "" || snippets[0].Snippet != rows[0].SearchMatchSnippet {
					t.Fatalf("page excerpt mismatch %v, %v", snippets, err)
				}
				deferSnippets := true
				deferred, err := q.ListVideosPaginated(ctx, &db.ListVideosPaginatedParams{
					Uploader: &uploader, Query: &compiled.Raw, Tsquery: &compiled.TSQuery, SearchIn: &tt.scope,
					SortOrder: "newest", PageLimit: 24, DeferTranscriptSnippets: &deferSnippets,
				})
				if err != nil || len(deferred) != 1 || deferred[0].SearchMatchSnippet != "" || !deferred[0].SearchMatchTranscript {
					t.Fatalf("incorrect deferred results %v, %v", deferred, err)
				}
			}
			for i, id := range tt.want {
				if rows[i].ID != id {
					t.Fatalf("%s result %d ID = %s, want %s", tt.scope, i, rows[i].ID, id)
				}
			}
		}
	})
}

func TestLibraryTranscriptCache(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := dbc.Pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	id := func() pgtype.UUID { return pgtype.UUID{Bytes: uuid.New(), Valid: true} }
	user, first, second := id(), id(), id()
	exec("INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')", user, user.String())
	for _, video := range []pgtype.UUID{first, second} {
		exec("INSERT INTO videos(id,src,archived_by,title,media,video_path) VALUES($1,$2,$3,'Fixture','metadata','/fixture.mp4')", video, video.String(), user)
	}
	add := func(video pgtype.UUID, lang, body string) {
		exec("INSERT INTO video_transcripts(video_id,lang,format,text,search,raw,cues) VALUES($1,$2,'vtt',$3,to_tsvector('simple',$3),'','[]')", video, lang, body)
	}
	add(first, "en", "the the the")
	add(first, "fr", "the")
	add(second, "en", "the")
	scope := "transcript"
	compiled := search.ParseLibrary("the").General
	p := db.ListVideosPaginatedParams{TenantID: db.OSSTenant(), LibraryUserID: user, SearchIn: &scope, Tsquery: &compiled.TSQuery, Query: &compiled.Raw, SortOrder: "relevance", PageLimit: 1}
	check := func(want int64, video pgtype.UUID) {
		t.Helper()
		rows, err := dbc.ListLibraryVideos(ctx, &p)
		if err != nil {
			t.Fatal(err)
		}
		if want == 0 {
			if len(rows) != 0 {
				t.Fatalf("unexpected matches: %d", len(rows))
			}
			return
		}
		if len(rows) != 1 || rows[0].TotalCount != want || rows[0].ID != video || !rows[0].SearchMatchTranscript {
			t.Fatalf("wrong matches: %+v", rows)
		}
		direct, err := dbc.Queries(ctx).ListVideosPaginated(ctx, &p)
		if err != nil || len(direct) != 1 || direct[0].ID != video || direct[0].SearchMatchSnippet != rows[0].SearchMatchSnippet || direct[0].SavedToMine != rows[0].SavedToMine {
			t.Fatalf("cached and direct paths disagree: %v", err)
		}
	}
	none := pgtype.UUID{}
	check(0, none)
	exec("UPDATE videos SET media='video' WHERE id IN ($1,$2)", first, second)
	check(2, first)
	p.PageOffset = 1
	check(2, second)
	p.PageOffset = 0
	p.MineUserID = user
	exec("DELETE FROM user_videos WHERE user_id=$1", user)
	check(0, none)
	exec("INSERT INTO user_videos(user_id,video_id) VALUES($1,$2)", user, second)
	check(1, second)
	p.MineUserID = none
	p.FieldClauses = search.ParseLibrary(`intitle:"absent"`).FieldsJSON()
	check(0, none)
	p.FieldClauses = nil
	exec("UPDATE video_transcripts SET text='different',search=to_tsvector('simple','different') WHERE video_id=$1", first)
	check(1, second)
	exec("UPDATE videos SET deleted_at=now() WHERE id=$1", second)
	check(0, none)
	exec("UPDATE videos SET deleted_at=NULL WHERE id=$1", second)
	check(1, second)
	other := id()
	exec("UPDATE videos SET tenant_id=$2 WHERE id=$1", second, other)
	check(0, none)
	p.TenantID = other
	check(1, second)
	exec("DELETE FROM video_transcripts WHERE video_id=$1", second)
	check(0, none)
	add(second, "en", "the")
	check(1, second)
	exec("UPDATE videos SET media='metadata' WHERE id=$1", second)
	check(0, none)
}

func TestLibraryPageCache(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := dbc.Pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	id := func() pgtype.UUID { return pgtype.UUID{Bytes: uuid.New(), Valid: true} }
	user, other := id(), id()
	for _, u := range []pgtype.UUID{user, other} {
		exec("INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')", u, u.String())
	}
	videos := []pgtype.UUID{id(), id(), id()}
	for i, v := range videos {
		exec("INSERT INTO videos(id,src,archived_by,title,media,video_path) VALUES($1,$2,$3,$4,'video','/fixture.mp4')", v, v.String(), user, []string{"Alpha", "Beta", "Gamma"}[i])
		exec("INSERT INTO video_transcripts(video_id,lang,format,text,search,raw,cues) VALUES($1,'en','vtt','test word',to_tsvector('simple','test word'),'','[]')", v)
	}
	scope := "transcript"
	compiled := search.ParseLibrary("word").General
	p := db.ListVideosPaginatedParams{TenantID: db.OSSTenant(), LibraryUserID: user, SearchIn: &scope, Tsquery: &compiled.TSQuery, Query: &compiled.Raw, SortOrder: "alpha", PageLimit: 1}
	loads, streams := 0, 0
	opt := db.LibraryPageOptions{ReadyLimit: 2000, Ready: func(_ context.Context, _ *db.Queries, m []*db.ListLibraryMatchesRow) ([]*db.ListLibraryMatchesRow, error) {
		loads++
		return m, nil
	}, OnCards: func(rows []*db.ListVideosPaginatedRow) error {
		streams++
		if len(rows) != 1 || rows[0].SearchMatchSnippet != "" {
			t.Fatal("expected one card before its excerpt")
		}
		return nil
	}}
	check := func(want pgtype.UUID, total int64, matchLoads, excerptLoads int) {
		t.Helper()
		rows, err := dbc.LibraryPage(ctx, &p, opt)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 1 || rows[0].ID != want || rows[0].TotalCount != total || !strings.Contains(rows[0].SearchMatchSnippet, "word") {
			t.Fatalf("wrong page: %v", rows)
		}
		if loads != matchLoads || streams != excerptLoads {
			t.Fatalf("got %d match loads and %d excerpt loads", loads, streams)
		}
	}
	check(videos[0], 3, 1, 1)
	// Shared ordering is independent of personal saves. The saved flag is live.
	exec("DELETE FROM user_videos WHERE user_id=$1", user)
	check(videos[0], 3, 1, 1)
	p.PageOffset = 2
	check(videos[2], 3, 1, 2)
	p.PageOffset = 0
	check(videos[0], 3, 1, 2)
	p.LibraryUserID = other
	check(videos[0], 3, 2, 3)
	p.SortOrder = "alpha-desc"
	check(videos[2], 3, 3, 4)
	tx, err := dbc.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, "UPDATE videos SET title='Omega' WHERE id=$1", videos[1]); err != nil {
		t.Fatal(err)
	}
	if err = tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	check(videos[2], 3, 3, 4)
	exec("UPDATE videos SET title='Omega' WHERE id=$1", videos[1])
	check(videos[1], 3, 4, 5)
	exec("UPDATE videos SET deleted_at=now() WHERE id=$1", videos[1])
	check(videos[2], 2, 5, 6)
}

func TestLibraryColdSearch(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := dbc.Pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	q := dbc.Queries(ctx)
	user, video := pgtype.UUID{Bytes: uuid.New(), Valid: true}, pgtype.UUID{Bytes: uuid.New(), Valid: true}
	exec("INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')", user, user.String())
	exec("INSERT INTO videos(id,src,archived_by,title,media,video_path) VALUES($1,$2,$3,'Fixture','video','/fixture.mp4')", video, video.String(), user)
	exec("INSERT INTO video_transcripts(video_id,lang,format,text,search,raw,cues) VALUES($1,'en','vtt','the',to_tsvector('simple','the'),'','[]')", video)
	body := "the people the theme the " + strings.Repeat("example ", 500) + "needle road"
	exec("INSERT INTO video_transcripts(video_id,lang,format,text,search,raw,cues) VALUES($1,'fr','vtt',$2,to_tsvector('simple',$2),'','[]')", video, body)
	scope := "transcript"
	check := func(raw string, want int) {
		t.Helper()
		c := search.ParseLibrary(raw).General
		p := db.ListVideosPaginatedParams{TenantID: db.OSSTenant(), LibraryUserID: user, SearchIn: &scope, Tsquery: &c.TSQuery, Query: &c.Raw, SortOrder: "relevance", PageLimit: 24}
		direct, err := q.ListVideosPaginated(ctx, &p)
		if err != nil || len(direct) != want {
			t.Fatalf("vector result %s %d: %v", raw, len(direct), err)
		}
		rows, err := dbc.ListLibraryVideos(ctx, &p)
		if err != nil || len(rows) != want {
			t.Fatalf("indexed result %s %d: %v", raw, len(rows), err)
		}
		if want > 0 && (rows[0].SearchMatchSnippet == "" || rows[0].SearchMatchSnippet != direct[0].SearchMatchSnippet) {
			t.Fatalf("different excerpt for %s", raw)
		}
	}
	for _, raw := range []string{"the", `"the"`, "needle", `"needle road"`, "the -absent", "the road", "the people", "the them", "the peo", "the people theme", `"the people"`} {
		check(raw, 1)
	}
	check(`"people the people"`, 0)
	exec("UPDATE video_transcripts SET text='other',search=to_tsvector('simple','other') WHERE video_id=$1", video)
	check("the", 0)
	check("the people", 0)
	exec("UPDATE video_transcripts SET text='theme',search=to_tsvector('simple','theme') WHERE video_id=$1 AND lang='en'", video)
	check("the", 1)
	check(`"the"`, 0)
	if _, err := q.CreateContextWindow(ctx, &db.CreateContextWindowParams{
		VideoID: video, StartTs: 0, EndTs: 10, Title: "The first you", Origin: "mcp",
		Topics: []string{}, Entities: []string{}, TranscriptCueEvidence: []byte("[]"), BoundaryQuality: "cue", CreatedBy: user,
	}); err != nil {
		t.Fatal(err)
	}
	scope = "chapter"
	check("the", 1)
	check("you", 1)
	var sparse int
	if err := dbc.QueryRow(ctx, "SELECT count(*) FROM library_chapter_postings WHERE video_id=$1", video).Scan(&sparse); err != nil || sparse == 0 {
		t.Fatalf("missing sparse chapter scores: %d %v", sparse, err)
	}
	exec("UPDATE context_windows SET stale=true WHERE video_id=$1", video)
	check("the", 0)
	check("you", 0)
	exec("DELETE FROM video_transcripts WHERE video_id=$1", video)
	var n int
	if err := dbc.QueryRow(ctx, "SELECT (SELECT count(*) FROM library_transcript_scores)+(SELECT count(*) FROM library_transcript_openings)+(SELECT count(*) FROM library_chapter_scores)+(SELECT count(*) FROM library_chapter_postings)+(SELECT count(*) FROM library_transcript_positions)").Scan(&n); err != nil || n != 0 {
		t.Fatalf("stale search projections %d: %v", n, err)
	}
}

func TestLibraryPositionSearch(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	var ok bool
	err := dbc.QueryRow(ctx, `WITH d AS (
		SELECT '''the'':1A,18B,51 ''people'':7,54C ''theme'':53 ''other'':10'::tsvector AS doc
	), rebuilt AS (
		SELECT string_agg(fragment,' ')::tsvector AS doc
		FROM d, LATERAL library_position_parts(d.doc)
		WHERE prefix=ANY(library_query_keys('the & people:*'))
	)
	SELECT ts_rank_cd(d.doc,q)=ts_rank_cd(r.doc,q) AND r.doc @@ q
	  AND cardinality(library_query_keys('the & theme:*'))=1
	  AND library_query_keys('the & nonexistent:*') IS NULL
	  AND library_query_keys('the & !people:*') IS NULL
	  AND library_query_keys('the <-> people') IS NULL
	  AND cardinality(library_query_keys('(the <-> people)'))=2
	  AND library_query_keys('(the <-> missing)') IS NULL
	  AND library_query_keys('(the <-> people) & !them:*') IS NULL
	FROM d, rebuilt r, to_tsquery('simple','the & people:*') q`).Scan(&ok)
	if err != nil || !ok {
		t.Fatalf("position reconstruction or fallback mismatch: %v", err)
	}
}

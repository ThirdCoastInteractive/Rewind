//go:build integration

package content

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"thirdcoast.systems/rewind/internal/db"
)

func TestPeopleHubCurrentReferencesAndAppearances(t *testing.T) {
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig("postgres://rewind_test:disposable-test-only@localhost:15439/rewind_test?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	dbc := &db.DatabaseConnection{Pool: pool}
	exec := func(sql string) {
		t.Helper()
		if _, e := pool.Exec(ctx, sql); e != nil {
			t.Fatal(e)
		}
	}
	// Temporary fixture tables shadow the disposable database's schema on its single connection.
	exec(`CREATE TEMP TABLE people(id uuid,name text,aliases text[],wiki_slug text,creator_id uuid,hidden bool,merged_into uuid,representative_id uuid,revision int DEFAULT 1,created_at timestamptz DEFAULT now(),wiki_tree text,text_style jsonb,color text);
 CREATE TEMP TABLE person_aliases(person_id uuid,alias text,offensive bool);
 CREATE TEMP TABLE creators(id uuid,name text);
 CREATE TEMP TABLE person_shows(person_id uuid,show_creator_id uuid,role text);
 CREATE TEMP TABLE videos(id uuid,title text,created_at timestamptz DEFAULT now(),tenant_id uuid,deleted_at timestamptz,duration_seconds float8 DEFAULT 60);
 CREATE TEMP TABLE speaker_turns(video_id uuid,source_fingerprint text,turn_hash text,turns jsonb);
 CREATE TEMP TABLE voice_profiles(id uuid,person_id uuid,tenant_id uuid,enabled bool,eligibility text,creator_id uuid,actor_id uuid,created_at timestamptz,updated_at timestamptz);
 CREATE TEMP TABLE voice_profile_references(id uuid,profile_id uuid,video_id uuid,source_fingerprint text,turn_hash text,speaker text,created_at timestamptz DEFAULT now(),actor_id uuid,sample_start_seconds float8,sample_end_seconds float8,sample_spans jsonb);
 CREATE TEMP TABLE video_speaker_identities(person_id uuid,video_id uuid,source_fingerprint text,turn_hash text,speaker text);
 CREATE TEMP TABLE voice_reference_embeddings(reference_id uuid,model_fingerprint text,sample_count int,speech_seconds float8);
 CREATE TEMP TABLE voice_auto_matches(video_id uuid,source_fingerprint text,turn_hash text,speaker text,profile_id uuid,model_fingerprint text,score float8,margin float8 DEFAULT 0,updated_at timestamptz DEFAULT now());
 CREATE TEMP TABLE speaker_match_proposals(video_id uuid,source_fingerprint text,turn_hash text,speaker text,person_id uuid,person_name text,score float8,updated_at timestamptz DEFAULT now());
 CREATE TEMP TABLE speaker_match_rejections(video_id uuid,source_fingerprint text,turn_hash text,speaker text,person_id uuid);`)
	exec(`CREATE TEMP TABLE face_index_sets(id uuid,video_id uuid,status text,active bool,asset_fingerprint text);
 CREATE TEMP TABLE face_observations(id uuid,set_id uuid,sample_ts float8,score float8,eligible bool,dismissed bool,person_id uuid,assignment text);`)
	exec(`INSERT INTO people VALUES('00000000-0000-0000-0000-000000000001','PPP',ARRAY['Alias','Hidden insult'],NULL,NULL,false,NULL,'00000000-0000-0000-0000-000000000051');
	 INSERT INTO people SELECT ('00000000-0000-0000-0000-'||lpad(n::text,12,'0'))::uuid,format('A Fixture %03s',n),'{}'::text[],NULL,NULL,false,NULL,NULL FROM generate_series(100,220) n;
	 UPDATE people SET hidden=true WHERE id='00000000-0000-0000-0000-000000000100';
 INSERT INTO videos(id,title,tenant_id) VALUES('00000000-0000-0000-0000-000000000011','Seed',NULL),('00000000-0000-0000-0000-000000000012','Matched episode',NULL),('00000000-0000-0000-0000-000000000013','Stale match',NULL),('00000000-0000-0000-0000-000000000014','Other workspace','00000000-0000-0000-0000-000000000099'),('00000000-0000-0000-0000-000000000015','Face only',NULL);
 INSERT INTO speaker_turns SELECT id,'source','current','[{"speaker":"speaker_0","start":1.25},{"speaker":"speaker_1","start":8.5}]'::jsonb FROM videos;
 INSERT INTO voice_profiles VALUES('00000000-0000-0000-0000-000000000021','00000000-0000-0000-0000-000000000001','00000000-0000-0000-0000-000000000000',true,'public_figure'),('00000000-0000-0000-0000-000000000022','00000000-0000-0000-0000-000000000001','00000000-0000-0000-0000-000000000099',true,'public_figure');
 INSERT INTO video_speaker_identities SELECT '00000000-0000-0000-0000-000000000001',id,'source','current','speaker_0' FROM videos WHERE title IN ('Seed','Other workspace');
 INSERT INTO video_speaker_identities VALUES('00000000-0000-0000-0000-000000000001','00000000-0000-0000-0000-000000000011','source','current','speaker_1');
 INSERT INTO voice_profile_references VALUES('00000000-0000-0000-0000-000000000031','00000000-0000-0000-0000-000000000021','00000000-0000-0000-0000-000000000011','source','current','speaker_0',now()),('00000000-0000-0000-0000-000000000032','00000000-0000-0000-0000-000000000021','00000000-0000-0000-0000-000000000011','source','current','speaker_1',now()),('00000000-0000-0000-0000-000000000033','00000000-0000-0000-0000-000000000021','00000000-0000-0000-0000-000000000011','source','old','speaker_0',now()),('00000000-0000-0000-0000-000000000034','00000000-0000-0000-0000-000000000022','00000000-0000-0000-0000-000000000014','source','current','speaker_0',now());
 INSERT INTO voice_reference_embeddings VALUES('00000000-0000-0000-0000-000000000031','model',3,20),('00000000-0000-0000-0000-000000000032','model',2,6),('00000000-0000-0000-0000-000000000032','model',2,6),('00000000-0000-0000-0000-000000000034','model',3,30);
 INSERT INTO voice_auto_matches VALUES('00000000-0000-0000-0000-000000000012','source','current','speaker_0','00000000-0000-0000-0000-000000000021','model',0.84),('00000000-0000-0000-0000-000000000013','source','old','speaker_0','00000000-0000-0000-0000-000000000021','model',0.9);`)
	exec(`INSERT INTO face_index_sets VALUES
 ('00000000-0000-0000-0000-000000000041','00000000-0000-0000-0000-000000000011','succeeded',true,'seed'),
 ('00000000-0000-0000-0000-000000000042','00000000-0000-0000-0000-000000000015','succeeded',true,'face-only'),
 ('00000000-0000-0000-0000-000000000043','00000000-0000-0000-0000-000000000013','succeeded',false,'stale'),
 ('00000000-0000-0000-0000-000000000044','00000000-0000-0000-0000-000000000012','succeeded',true,'dismissed');
 INSERT INTO face_observations VALUES
 ('00000000-0000-0000-0000-000000000051','00000000-0000-0000-0000-000000000041',9.75,.92,true,false,'00000000-0000-0000-0000-000000000001','manual'),
 ('00000000-0000-0000-0000-000000000052','00000000-0000-0000-0000-000000000042',11.5,.81,true,false,'00000000-0000-0000-0000-000000000001','automatic'),
 ('00000000-0000-0000-0000-000000000055','00000000-0000-0000-0000-000000000042',12,.75,true,false,'00000000-0000-0000-0000-000000000001','automatic'),
 ('00000000-0000-0000-0000-000000000053','00000000-0000-0000-0000-000000000043',13,.90,true,false,'00000000-0000-0000-0000-000000000001','manual'),
 ('00000000-0000-0000-0000-000000000054','00000000-0000-0000-0000-000000000044',14,.90,true,true,'00000000-0000-0000-0000-000000000001','manual');`)
	exec(`INSERT INTO person_aliases VALUES('00000000-0000-0000-0000-000000000001','Alias',false),('00000000-0000-0000-0000-000000000001','Hidden insult',true);
 INSERT INTO speaker_match_proposals(video_id,source_fingerprint,turn_hash,speaker,person_id,person_name,score) VALUES
 ('00000000-0000-0000-0000-000000000012','source','current','speaker_2','00000000-0000-0000-0000-000000000001','PPP',0.6),
 ('00000000-0000-0000-0000-000000000013','source','old','speaker_3','00000000-0000-0000-0000-000000000001','PPP',0.6),
 ('00000000-0000-0000-0000-000000000012','source','current','speaker_4','00000000-0000-0000-0000-000000000001','PPP',0.6);
 INSERT INTO speaker_match_rejections VALUES('00000000-0000-0000-0000-000000000012','source','current','speaker_4','00000000-0000-0000-0000-000000000001');`)
	var id pgtype.UUID
	id.Scan("00000000-0000-0000-0000-000000000001")
	tenant := pgtype.UUID{Valid: true}
	rows, err := listPeopleDirectoryPage(ctx, dbc, "alias", pgtype.UUID{}, tenant, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ID != id.String() || rows[0].Appearances != 3 || rows[0].PortraitAvailable || len(rows[0].Aliases) != 0 {
		t.Fatalf("wrong directory page summary %#v", rows)
	}
	detail, err := listPeopleDirectoryPageFilter(ctx, dbc, "", id, tenant, 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(detail) != 1 || detail[0].Usable != 1 || detail[0].Pending != 1 || detail[0].Stale != 1 || detail[0].Appearances != 3 || detail[0].Manual != 1 || detail[0].Matched != 1 || detail[0].ReviewCount != 2 || !detail[0].PortraitAvailable || len(detail[0].Aliases) != 1 || detail[0].Aliases[0] != "Alias" {
		t.Fatalf("wrong person detail %#v", detail)
	}
	var hiddenID pgtype.UUID
	_ = hiddenID.Scan("00000000-0000-0000-0000-000000000100")
	hiddenRows, err := listPeopleDirectoryPageFilter(ctx, dbc, "", hiddenID, tenant, 0, "hidden")
	if err != nil || len(hiddenRows) != 1 || !hiddenRows[0].Hidden {
		t.Fatalf("hidden directory lookup failed: %#v, %v", hiddenRows, err)
	}
	allRows, err := listPeopleDirectoryAll(ctx, dbc, "", pgtype.UUID{}, tenant, "")
	if err != nil || len(allRows) != 121 || allRows[0].ID != id.String() || allRows[0].Appearances != 3 {
		var first any
		if len(allRows) > 0 {
			first = allRows[0]
		}
		t.Fatalf("unbounded merge/name lookup or global appearance sort failed: rows=%d first=%#v err=%v", len(allRows), first, err)
	}
	firstPage, err := listPeopleDirectoryPage(ctx, dbc, "", pgtype.UUID{}, tenant, 0)
	if err != nil || len(firstPage) != 101 || firstPage[0].ID != id.String() {
		t.Fatalf("page one must preserve global appearance ordering: rows=%d first=%#v err=%v", len(firstPage), firstPage[0], err)
	}
	secondPage, err := listPeopleDirectoryPage(ctx, dbc, "", pgtype.UUID{}, tenant, 100)
	if err != nil || len(secondPage) != 21 {
		t.Fatalf("second directory page should contain the remaining 20 people and lookahead row: rows=%d err=%v", len(secondPage), err)
	}
	pendingRows, err := listPeopleDirectoryPageFilter(ctx, dbc, "", pgtype.UUID{}, tenant, 0, "pending")
	if err != nil || len(pendingRows) != 1 || pendingRows[0].ID != id.String() {
		t.Fatalf("pending filter mismatch: %#v, %v", pendingRows, err)
	}
	offensiveSearch, err := listPeopleDirectoryPageFilter(ctx, dbc, "Hidden insult", pgtype.UUID{}, tenant, 0, "")
	if err != nil || len(offensiveSearch) != 1 || len(offensiveSearch[0].Aliases) != 0 || offensiveSearch[0].Name == "Hidden insult" {
		t.Fatalf("offensive alias should match without being displayed: %#v, %v", offensiveSearch, err)
	}
	refs, err := loadPersonReferences(ctx, dbc, id, tenant, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 3 {
		t.Fatalf("other workspace reference exposed: %#v", refs)
	}
	videos, err := loadPersonAppearances(ctx, dbc, id, tenant, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := hydratePersonVideoTurns(ctx, dbc, videos); err != nil {
		t.Fatal(err)
	}
	if len(videos) != 3 {
		t.Fatalf("stale or cross-workspace appearances: %#v", videos)
	}
	faceOnlySeen := false
	for _, v := range videos {
		for _, speaker := range v.Speakers {
			if speaker.Kind == "Face" {
				if speaker.Start != 9.75 && speaker.Start != 11.5 && speaker.Start != 12 {
					t.Fatalf("bad face seek time %#v", speaker)
				}
				if v.Title == "Face only" {
					faceOnlySeen = true
				}
			} else if speaker.Start != 1.25 && speaker.Start != 8.5 {
				t.Fatalf("bad seek time %#v", speaker)
			}
		}
	}
	if !faceOnlySeen {
		t.Fatal("face-only video should be included in person appearances")
	}
	exec(`UPDATE voice_profiles SET eligibility='private' WHERE tenant_id='00000000-0000-0000-0000-000000000000'`)
	videos, err = loadPersonAppearances(ctx, dbc, id, tenant, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(videos) != 2 {
		t.Fatalf("manual/face evidence should remain after voice is disabled: %#v", videos)
	}
	for _, video := range videos {
		for _, evidence := range video.Speakers {
			if evidence.Kind == "Voice match" {
				t.Fatalf("ineligible voice match exposed: %#v", videos)
			}
		}
	}
}

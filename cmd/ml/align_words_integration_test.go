package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/transcription"
)

func TestWordRepairCheckpointsOnPartialAlignment(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pool := workerTestPool(t, ctx, 2)
	dbc := &db.DatabaseConnection{Pool: pool}
	q := db.New(pool)
	video := uuidValue(t)
	insertWorkerTestVideo(t, ctx, pool, video)
	if _, err := pool.Exec(ctx, "UPDATE videos SET video_path='/downloads/fixture.mp4',duration_seconds=15 WHERE id=$1", video); err != nil {
		t.Fatal(err)
	}
	const cues = `[{"start":1,"end":2,"text":"hello"},{"start":10,"end":11,"text":"there"}]`
	if _, err := pool.Exec(ctx, `INSERT INTO video_transcripts(video_id,lang,format,text,raw,cues) VALUES($1,'en','json','hello there','',$2::jsonb)`, video, cues); err != nil {
		t.Fatal(err)
	}
	if err := transcription.QueueMissingWordTimes(ctx, q, video); err != nil {
		t.Fatal(err)
	}
	var jobID pgtype.UUID
	if err := pool.QueryRow(ctx, "SELECT id FROM ml_jobs WHERE video_id=$1 AND kind='align_words'", video).Scan(&jobID); err != nil {
		t.Fatal(err)
	}
	var retry atomic.Bool
	var helloCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			fmt.Fprint(w, `{"state":"ready"}`)
			return
		}
		var req struct {
			Text  string
			Start float64
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			http.Error(w, "bad request", 400)
			return
		}
		if req.Text == "hello" {
			helloCalls.Add(1)
		}
		if req.Text == "there" && !retry.Load() {
			fmt.Fprint(w, `{"state":"partial_unalignable","words":[]}`)
			return
		}
		fmt.Fprintf(w, `{"state":"valid","words":[{"text":%q,"start":%f,"end":%f}]}`, req.Text, req.Start, req.Start+.4)
	}))
	defer server.Close()
	t.Setenv("ALIGNMENT_URL", server.URL)
	for attempt, expected := range []string{"retry_wait", "succeeded"} {
		retry.Store(attempt == 1)
		job, err := q.ClaimMLJobByID(ctx, &db.ClaimMLJobByIDParams{ID: jobID, WorkerID: "timing-test", MaxAttempts: 4})
		if err != nil {
			t.Fatal(err)
		}
		runErr := handleAlignWords(ctx, dbc, job)
		if err := finishMLJob(ctx, q, job, runErr); err != runErr {
			t.Fatalf("finish %d: %v", attempt, err)
		}
		// A repeated intake after publishing partial cues should find the
		// same retry, even though the transcript fingerprint changed.
		if err := transcription.QueueMissingWordTimes(ctx, q, video); err != nil {
			t.Fatal(err)
		}
		var state string
		var jobs, timed int
		var original bool
		if err := pool.QueryRow(ctx, `SELECT j.status,
            (SELECT count(*) FROM ml_jobs WHERE video_id=j.video_id AND kind='align_words'),
            (SELECT count(*) FROM jsonb_array_elements(t.cues) c WHERE c ? 'censor_alignment'),
            b.transcript->'cues'=$2::jsonb
            FROM ml_jobs j JOIN video_transcripts t ON t.video_id=j.video_id
            LEFT JOIN transcript_repair_backups b ON b.job_id=j.id WHERE j.id=$1`, jobID, cues).Scan(&state, &jobs, &timed, &original); err != nil {
			t.Fatalf("inspect checkpoint: %v, job error: %v", err, runErr)
		}
		if state != expected || jobs != 1 || timed != attempt+1 || !original || helloCalls.Load() != 1 {
			t.Fatalf("attempt %d, status %s, jobs %d, timed %d, original backup %v, hello requests %d, err %v", attempt, state, jobs, timed, original, helloCalls.Load(), runErr)
		}
	}
}

func TestAlignmentRefusesConcurrentTextCorrection(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pool := workerTestPool(t, ctx, 2)
	video, job := insertPipelineJob(t, ctx, pool, "align_words", "processing", 40, true)
	if _, err := pool.Exec(ctx, "UPDATE videos SET video_path='/downloads/fixture.mp4',duration_seconds=15 WHERE id=$1", video); err != nil {
		t.Fatal(err)
	}
	const cues = `[{"start":1,"end":2,"text":"hello"}]`
	if _, err := pool.Exec(ctx, `INSERT INTO video_transcripts(video_id,lang,format,text,raw,cues) VALUES($1,'en','json','hello','',$2::jsonb)`, video, cues); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			fmt.Fprint(w, `{"state":"ready"}`)
			return
		}
		if _, err := pool.Exec(ctx, "UPDATE video_transcripts SET text='human correction' WHERE video_id=$1", video); err != nil {
			t.Error(err)
		}
		fmt.Fprint(w, `{"state":"valid","words":[{"text":"hello","start":1.1,"end":1.4}]}`)
	}))
	defer server.Close()
	t.Setenv("ALIGNMENT_URL", server.URL)
	if err := handleAlignWords(ctx, &db.DatabaseConnection{Pool: pool}, job); err == nil || !strings.Contains(err.Error(), "changed during repair") {
		t.Fatalf("expected stale input refusal, got %v", err)
	}
	var preserved bool
	if err := pool.QueryRow(ctx, `SELECT text='human correction' AND cues=$2::jsonb
        AND NOT EXISTS (SELECT 1 FROM transcript_repair_backups WHERE job_id=$3)
        FROM video_transcripts WHERE video_id=$1`, video, cues, job.ID).Scan(&preserved); err != nil || !preserved {
		t.Fatalf("stale alignment changed transcript or created backup: %v", err)
	}
}

func TestAlignmentYieldsPastUnresolvedPrefix(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pool := workerTestPool(t, ctx, 2)
	dbc := &db.DatabaseConnection{Pool: pool}
	q := db.New(pool)
	video := uuidValue(t)
	insertWorkerTestVideo(t, ctx, pool, video)
	if _, err := pool.Exec(ctx, "UPDATE videos SET video_path='/downloads/fixture.mp4',duration_seconds=505 WHERE id=$1", video); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO video_transcripts(video_id,lang,format,text,raw,cues)
        SELECT $1,'en','json',string_agg('hello',' '),'',
        jsonb_agg(jsonb_build_object('start',5*i+1,'end',5*i+2,'text','hello') ORDER BY i)
        FROM generate_series(0,100) i`, video); err != nil {
		t.Fatal(err)
	}
	if err := transcription.QueueMissingWordTimes(ctx, q, video); err != nil {
		t.Fatal(err)
	}
	var id pgtype.UUID
	if err := pool.QueryRow(ctx, "SELECT id FROM ml_jobs WHERE video_id=$1 AND kind='align_words'", video).Scan(&id); err != nil {
		t.Fatal(err)
	}
	var attempt, tail atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			fmt.Fprint(w, `{"state":"ready"}`)
			return
		}
		var req struct{ Start float64 }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		if req.Start > 500 {
			tail.Add(1)
		} else if attempt.Load() < 2 {
			if attempt.Load() == 1 {
				t.Error("second chunk retried unresolved prefix")
			}
			fmt.Fprint(w, `{"state":"partial_unalignable","words":[]}`)
			return
		}
		fmt.Fprintf(w, `{"state":"valid","words":[{"text":"hello","start":%f,"end":%f}]}`, req.Start, req.Start+.4)
	}))
	defer server.Close()
	t.Setenv("ALIGNMENT_URL", server.URL)
	for i, want := range []struct {
		status                                   string
		next, failures, budget, timed, tailCalls int
	}{
		{"queued", 100, 0, 0, 0, 0},
		{"retry_wait", 0, 1, 1, 1, 1},
		{"succeeded", 0, 0, 2, 101, 1},
	} {
		attempt.Store(int32(i))
		job, err := q.ClaimMLJobByID(ctx, &db.ClaimMLJobByIDParams{ID: id, WorkerID: "timing-test", MaxAttempts: 2})
		if err != nil {
			t.Fatal(err)
		}
		runErr := handleAlignWords(ctx, dbc, job)
		if err := finishMLJob(ctx, q, job, runErr); err != runErr {
			t.Fatal(err)
		}
		var state string
		var cursor, failures, budget, timed int
		if err := pool.QueryRow(ctx, `SELECT j.status,(j.checkpoint->>'next_cue')::int, j.failure_count,j.attempt_cap_count,
            (SELECT count(*) FROM jsonb_array_elements(t.cues) c WHERE c ? 'censor_alignment')
            FROM ml_jobs j JOIN video_transcripts t ON t.video_id=j.video_id WHERE j.id=$1`, id).Scan(&state, &cursor, &failures, &budget, &timed); err != nil {
			t.Fatalf("checkpoint %v, run %v", err, runErr)
		}
		if state != want.status || cursor != want.next || failures != want.failures || budget != want.budget || timed != want.timed || int(tail.Load()) != want.tailCalls {
			t.Fatalf("claim %d: status=%s cursor=%d failures=%d budget=%d timed=%d tail=%d error=%v", i, state, cursor, failures, budget, timed, tail.Load(), runErr)
		}
	}
}

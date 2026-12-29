//go:build exports_e2e_fixture

// Disposable exports queue fixture. Run with:
//
//	go run ./scripts/e2e/fixture/main.go
//
// It refuses any database except the isolated rewind_test service on port 15439.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/utils/passwords"
)

const disposableDSN = "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable"

type fixture struct {
	Schema, DSN, ExportsDir, DownloadsDir string
	QueuedIDs                             []string
	ProcessingID, DoneID, ErrorID         string
	Env                                   map[string]string
}

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if os.Getenv("DATABASE_URL") != disposableDSN {
		fatal("DATABASE_URL must exactly match the isolated rewind_test service on 127.0.0.1:15439")
	}
	adminCfg, err := pgxpool.ParseConfig(disposableDSN)
	check(err)
	admin, err := pgxpool.NewWithConfig(ctx, adminCfg)
	check(err)
	defer admin.Close()
	schema := "exports_e2e_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err = admin.Exec(ctx, `CREATE SCHEMA `+pgxIdentifier(schema)); err != nil {
		fatal(err.Error())
	}
	keep := false
	defer func() {
		if !keep {
			_, _ = admin.Exec(context.Background(), `DROP SCHEMA `+pgxIdentifier(schema)+` CASCADE`)
		}
	}()
	var ext string
	check(admin.QueryRow(ctx, `SELECT COALESCE(string_agg(DISTINCT quote_ident(n.nspname),','),'') FROM pg_extension e JOIN pg_namespace n ON n.oid=e.extnamespace`).Scan(&ext))
	cfg, err := pgxpool.ParseConfig(disposableDSN)
	check(err)
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + "," + strings.Trim(ext, ",") + ",public"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	check(err)
	defer pool.Close()
	goose.SetTableName(schema + ".goose_db_version")
	dbc := &db.DatabaseConnection{Pool: pool}
	err = dbc.Migrate(ctx)
	goose.SetTableName("goose_db_version")
	check(err)
	hash, err := passwords.NewPassword(passwords.PasswordInput{Password: "e2e_test_password"})
	check(err)
	owner, project := uuid.New(), uuid.New()
	_, err = pool.Exec(ctx, `INSERT INTO users(id,user_name,email,password,enabled,role) VALUES($1,'e2e_test','e2e_test@localhost',$2,true,'admin')`, owner, hash)
	check(err)
	_, err = pool.Exec(ctx, `INSERT INTO stitch_projects(id,created_by,title,format,quality,segments,global_filters) VALUES($1,$2,'Exports E2E project','mp4','high','[]','[]')`, project, owner)
	check(err)
	if _, err = pool.Exec(ctx, `UPDATE export_queue_control SET concurrency=3 WHERE id=true`); err != nil {
		fatal(err.Error())
	}
	root, err := os.MkdirTemp("", "rewind-exports-e2e-")
	check(err)
	exportsDir, downloadsDir := filepath.Join(root, "exports"), filepath.Join(root, "downloads")
	check(os.MkdirAll(exportsDir, 0o755))
	check(os.MkdirAll(downloadsDir, 0o755))
	if err = os.MkdirAll(filepath.Join(exportsDir, "stitch"), 0o755); err != nil {
		fatal(err.Error())
	}
	// Create a real short MP4 and a 360x640 artwork card inside the disposable
	// fixture directory; these never touch bin/download.
	mediaPath := filepath.Join(exportsDir, "stitch", "fixture.mp4")
	ffmpeg, err := exec.LookPath("ffmpeg")
	check(err)
	cmd := exec.Command(ffmpeg, "-y", "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=640x360:rate=24", "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000", "-t", "5", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-shortest", mediaPath)
	if output, e := cmd.CombinedOutput(); e != nil {
		fatal(fmt.Sprintf("generate fixture MP4: %v: %s", e, output))
	}
	poster := image.NewRGBA(image.Rect(0, 0, 360, 640))
	for y := 0; y < 640; y++ {
		for x := 0; x < 360; x++ {
			r := uint8(14 + float64(y)*0.05)
			g := uint8(31 + float64(x)*0.08)
			b := uint8(58 + float64(y)*0.13)
			poster.Set(x, y, color.RGBA{r, g, b, 255})
		}
	}
	draw.Draw(poster, image.Rect(0, 355, 360, 640), &image.Uniform{C: color.RGBA{R: 12, G: 16, B: 27, A: 210}}, image.Point{}, draw.Over)
	draw.Draw(poster, image.Rect(22, 392, 338, 395), &image.Uniform{C: color.RGBA{R: 92, G: 190, B: 255, A: 255}}, image.Point{}, draw.Src)
	posterFile := filepath.Join(exportsDir, "stitch", "fixture.poster.png")
	pf, e := os.Create(posterFile)
	check(e)
	check(png.Encode(pf, poster))
	check(pf.Close())
	result := fixture{Schema: schema, DSN: disposableDSN + "&options=" + url.QueryEscape("-c search_path="+schema+","+strings.Trim(ext, ",")+",public"), ExportsDir: exportsDir, DownloadsDir: downloadsDir}
	insert := func(id uuid.UUID, title, status string, progress, attempts int, started *time.Time, errText, filePath, posterPath string) {
		_, e := pool.Exec(ctx, `INSERT INTO stitch_jobs(id,created_by,project_id,title,format,quality,segments,global_filters,status,progress_pct,file_path,size_bytes,attempts,started_at,finished_at,last_error,render_kind,document_snapshot,poster_path,stage,progress_out_us,progress_speed,last_progress_at,log_tail) VALUES($1,$2,$3,$4,'mp4','high','[]','[]',$5::text::export_status,$6,$7,$8,$9,$10,CASE WHEN $5::text IN ('ready','error') THEN now() END,NULLIF($11,''),'export','{"width":1920,"height":1080,"segments":[]}'::jsonb,NULLIF($12,''),CASE WHEN $5::text='processing' THEN 'rendering' END,$6*1000000,2.5,now(),CASE WHEN $5::text='processing' THEN E'frame 12/60\\nencoding audio' ELSE '' END)`, id, owner, project, title, status, progress, filePath, int64(11*1024*1024), attempts, started, errText, posterPath)
		check(e)
	}
	for i := 0; i < 12; i++ {
		id := uuid.New()
		result.QueuedIDs = append(result.QueuedIDs, id.String())
		title := fmt.Sprintf("Lemon landscape queue %02d", i+1)
		jobPoster := filepath.Join(exportsDir, "stitch", id.String()+".poster.png")
		check(copyFile(posterFile, jobPoster))
		insert(id, title, "queued", 0, 0, nil, "", "", jobPoster)
	}
	processing := uuid.New()
	result.ProcessingID = processing.String()
	started := time.Now().Add(-8 * time.Second)
	processingPoster := filepath.Join(exportsDir, "stitch", processing.String()+".poster.png")
	check(copyFile(posterFile, processingPoster))
	insert(processing, "Lemon landscape render in progress", "processing", 36, 1, &started, "", "", processingPoster)
	done := uuid.New()
	result.DoneID = done.String()
	posterPath := filepath.Join(exportsDir, "stitch", done.String()+".poster.png")
	check(copyFile(posterFile, posterPath))
	doneMedia := filepath.Join(exportsDir, "stitch", done.String()+".mp4")
	check(copyFile(mediaPath, doneMedia))
	insert(done, "Lemon landscape ready export", "ready", 100, 1, &started, "", doneMedia, posterPath)
	failed := uuid.New()
	result.ErrorID = failed.String()
	insert(failed, "Lemon landscape failed export", "error", 42, 3, &started, "Synthetic fixture failure", "", "")
	// A tick trigger for browser verification: the processing row's progress and
	// live log tail change every 900 ms until the fixture process is stopped.
	_, err = pool.Exec(ctx, `CREATE FUNCTION e2e_tick(job uuid) RETURNS void LANGUAGE plpgsql AS $$ DECLARE lines text[]; BEGIN SELECT string_to_array(COALESCE(log_tail,'')||E'\nfixture tick',E'\n') INTO lines FROM stitch_jobs WHERE id=job; IF cardinality(lines)>200 THEN lines:=lines[cardinality(lines)-199:]; END IF; UPDATE stitch_jobs SET progress_pct=CASE WHEN progress_pct>=90 THEN 36 ELSE progress_pct+2 END,progress_out_us=(CASE WHEN progress_pct>=90 THEN 36 ELSE progress_pct+2 END)*1000000,progress_speed=2.5,last_progress_at=now(),log_tail=array_to_string(lines,E'\n') WHERE id=job AND status='processing'; END $$`)
	check(err)
	// Emit fixture details before the optional ticker so parent can configure server/E2E.
	result.Env = map[string]string{"DATABASE_URL": result.DSN, "EXPORTS_DIR": exportsDir, "DOWNLOADS_DIR": downloadsDir, "EXPORTS_E2E_QUEUED_IDS": mustJSON(result.QueuedIDs), "EXPORTS_E2E_PROCESSING_ID": result.ProcessingID, "EXPORTS_E2E_DONE_ID": result.DoneID, "EXPORTS_E2E_ERROR_ID": result.ErrorID}
	b, err := json.MarshalIndent(result, "", "  ")
	check(err)
	fmt.Println(string(b))
	keep = true
	if os.Getenv("EXPORTS_E2E_TICK") != "1" {
		return
	}
	ticker := time.NewTicker(900 * time.Millisecond)
	defer ticker.Stop()
	for range ticker.C {
		if _, e := pool.Exec(context.Background(), `SELECT e2e_tick($1)`, processing); e != nil {
			fatal(e.Error())
		}
	}
}

func pgxIdentifier(v string) string { return `"` + strings.ReplaceAll(v, `"`, `""`) + `"` }
func check(err error) {
	if err != nil {
		fatal(err.Error())
	}
}
func copyFile(from, to string) error {
	in, e := os.Open(from)
	if e != nil {
		return e
	}
	defer in.Close()
	out, e := os.Create(to)
	if e != nil {
		return e
	}
	if _, e = out.ReadFrom(in); e != nil {
		_ = out.Close()
		return e
	}
	return out.Close()
}
func mustJSON(v any) string { b, e := json.Marshal(v); check(e); return string(b) }
func fatal(s string)        { panic(s) }

//go:build thumbnail_e2e_fixture

// Create an isolated, disposable database schema and media source for real UI
// thumbnail tests. Run with:
//
//	go run -tags=thumbnail_e2e_fixture ./scripts/e2e/thumbnail-fixture
package main

import (
	"context"
	"encoding/json"
	"fmt"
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
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/utils/passwords"
)

const disposableDSN = "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable"
const fixtureUser = "thumbnail_e2e"
const fixturePassword = "thumbnail_e2e_password"

type output struct {
	Schema     string            `json:"schema"`
	VideoID    string            `json:"video_id"`
	VideoPath  string            `json:"video_path"`
	ProjectID  string            `json:"project_id"`
	OwnerID    string            `json:"owner_id"`
	Username   string            `json:"username"`
	Password   string            `json:"password"`
	WebURL     string            `json:"web_url"`
	WorkDir    string            `json:"work_dir"`
	EnvPath    string            `json:"env_path"`
	Env        map[string]string `json:"env"`
	CleanupSQL string            `json:"cleanup_sql"`
}

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if os.Getenv("THUMBNAIL_E2E_DSN") != "" && os.Getenv("THUMBNAIL_E2E_DSN") != disposableDSN {
		fatal("THUMBNAIL_E2E_DSN must be the isolated rewind_test service on port 15439")
	}
	adminCfg, err := pgxpool.ParseConfig(disposableDSN)
	check(err)
	admin, err := pgxpool.NewWithConfig(ctx, adminCfg)
	check(err)
	defer admin.Close()
	schema := "thumbnail_e2e_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	_, err = admin.Exec(ctx, `CREATE SCHEMA `+ident(schema))
	check(err)
	keep := false
	defer func() {
		if !keep {
			_, _ = admin.Exec(context.Background(), `DROP SCHEMA `+ident(schema)+` CASCADE`)
		}
	}()
	var extensions string
	check(admin.QueryRow(ctx, `SELECT COALESCE(string_agg(DISTINCT quote_ident(n.nspname),','),'') FROM pg_extension e JOIN pg_namespace n ON n.oid=e.extnamespace`).Scan(&extensions))
	cfg, err := pgxpool.ParseConfig(disposableDSN)
	check(err)
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + "," + strings.Trim(extensions, ",") + ",public"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	check(err)
	defer pool.Close()
	goose.SetTableName(schema + ".goose_db_version")
	dbc := &db.DatabaseConnection{Pool: pool}
	err = dbc.Migrate(ctx)
	goose.SetTableName("goose_db_version")
	check(err)

	root, err := os.MkdirTemp("", "rewind-thumbnail-e2e-")
	check(err)
	if strings.Contains(strings.ToLower(filepath.Clean(root)), strings.ToLower(filepath.Join("rewind-app", "bin"))) {
		fatal("temporary fixture unexpectedly resolved inside the repository bin directory")
	}
	videoPath := filepath.Join(root, "thumbnail-source.mp4")
	ffmpeg, err := exec.LookPath("ffmpeg")
	check(err)
	cmd := exec.Command(ffmpeg, "-hide_banner", "-loglevel", "error", "-y", "-f", "lavfi", "-i", "testsrc2=size=1280x720:rate=24:duration=18", "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=18", "-shortest", "-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-c:a", "aac", "-movflags", "+faststart", videoPath)
	if raw, e := cmd.CombinedOutput(); e != nil {
		fatal(fmt.Sprintf("generate fixture video: %v: %s", e, raw))
	}

	owner, video, project := uuid.New(), uuid.New(), uuid.New()
	hash, err := passwords.NewPassword(passwords.PasswordInput{Password: fixturePassword})
	check(err)
	_, err = pool.Exec(ctx, `INSERT INTO users(id,user_name,email,password,enabled,role) VALUES($1,$2,'thumbnail-e2e@localhost',$3,true,'admin')`, owner, fixtureUser, hash)
	check(err)
	_, err = pool.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,video_path,duration_seconds,tenant_id,media) VALUES($1,$2,$3,'Thumbnail E2E source',$4,18,'00000000-0000-0000-0000-000000000000','video')`, video, video.String(), owner, videoPath)
	check(err)
	document := stitch.Document{Version: stitch.CurrentVersion, Title: "Thumbnail E2E Project", FPS: 24, Width: 1920, Height: 1080, Segments: []stitch.Segment{{ID: "thumb-e2e-segment", Type: "video", VideoID: video.String(), StartUS: 0, SourceInUS: 0, DurationUS: 16_000_000}}}
	if err = stitch.Validate(document); err != nil {
		fatal(fmt.Sprintf("fixture project document: %v", err))
	}
	docJSON, err := json.Marshal(document)
	check(err)
	_, err = pool.Exec(ctx, `INSERT INTO stitch_projects(id,created_by,title,format,quality,segments,global_filters,document,document_version,editor_enabled) VALUES($1,$2,$3,'mp4','high','[]','[]',$4,1,true)`, project, owner, document.Title, docJSON)
	check(err)

	secret := uuid.NewString() + uuid.NewString()
	encryptionKey := strings.ReplaceAll(uuid.NewString(), "-", "") + strings.ReplaceAll(uuid.NewString(), "-", "")
	exports := filepath.Join(root, "exports")
	downloads := filepath.Join(root, "downloads")
	check(os.MkdirAll(exports, 0o700))
	check(os.MkdirAll(downloads, 0o700))
	dsn := disposableDSN + "&options=" + url.QueryEscape("-c search_path="+schema+","+strings.Trim(extensions, ",")+",public")
	env := map[string]string{
		"DATABASE_DSN":   dsn,
		"WEBSERVER_PORT": "19116",
		"SESSION_SECRET": secret,
		"ENCRYPTION_KEY": encryptionKey,
		"REWIND_ROLES":   "web",
		"EXPORTS_DIR":    exports,
		"DOWNLOADS_DIR":  downloads,
	}
	envPath := filepath.Join(root, "thumbnail-fixture.json")
	result := output{Schema: schema, VideoID: video.String(), VideoPath: videoPath, ProjectID: project.String(), OwnerID: owner.String(), Username: fixtureUser, Password: fixturePassword, WebURL: "http://localhost:19116", WorkDir: root, EnvPath: envPath, Env: env, CleanupSQL: `DROP SCHEMA ` + ident(schema) + ` CASCADE`}
	b, err := json.MarshalIndent(result, "", "  ")
	check(err)
	check(os.WriteFile(envPath, b, 0o600))
	fmt.Println(string(b))
	keep = true
}

func ident(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }
func check(err error) {
	if err != nil {
		fatal(err.Error())
	}
}
func fatal(message string) { fmt.Fprintln(os.Stderr, message); os.Exit(1) }

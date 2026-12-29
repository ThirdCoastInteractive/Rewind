// Command media-fixture fills the disposable capture database.
// It refuses every database except rewind_test on localhost port 15439.
// Thumbnails are the public source posters, fetched with yt-dlp --skip-download.
// Playback files are generated. People, comments, and portraits are invented.
// Nothing is read from a live archive, and no file is written under bin/.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/frames"
	"thirdcoast.systems/rewind/internal/shownote"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/utils/passwords"
)

const (
	userID      = "40000000-0000-4000-8000-000000000001"
	adminID     = "40000000-0000-4000-8000-000000000002"
	videoStan   = "5cd1063e-c78a-5bf6-8a9b-af6352daa169"
	videoAlec   = "5d5ace38-96cc-5068-917f-dd92fc939dbc"
	videoAnge   = "dbf18e08-80a4-5274-8d35-931af49d7830"
	videoBen    = "264d7b2c-90f2-5a25-b2f1-a9fcbaf61352"
	videoAndras = "eed0418c-f48e-5ee5-b205-0c437a67d473"
	videoApoc   = "819a3cea-6b89-5b40-abb2-542238316fbf"
	channelStan = "b9ee7600-9428-435b-86a2-c7d8786236fa"
	stitchID    = "54000000-0000-4000-8000-000000000001"
	showID      = "52000000-0000-4000-8000-000000000001"
	clipID      = "50000000-0000-4000-8000-000000000001"
	modelID     = "fixture-visual-512"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	raw := os.Getenv("CAPTURE_DATABASE_URL")
	u, err := parseDSN(raw)
	if err != nil {
		fatal(err.Error())
	}
	if os.Getenv("CAPTURE_FIXTURE") != "rewind-redesign-media" {
		fatal("Set CAPTURE_FIXTURE=rewind-redesign-media")
	}
	root := os.Getenv("DOWNLOADS_DIR")
	if root == "" {
		root = filepath.Join(os.TempDir(), "rewind-media-fixture")
	}
	if strings.Contains(strings.ToLower(filepath.Clean(root)), strings.ToLower(filepath.Join("rewind-app", "bin"))) {
		fatal("DOWNLOADS_DIR must stay outside bin/")
	}
	if err = os.MkdirAll(root, 0o700); err != nil {
		fatal(err.Error())
	}
	pool, err := pgxpool.New(ctx, raw)
	if err != nil {
		fatal(err.Error())
	}
	defer pool.Close()
	var dbname string
	if err = pool.QueryRow(ctx, `SELECT current_database()`).Scan(&dbname); err != nil {
		fatal(err.Error())
	}
	if dbname != u {
		fatal("connected database does not match the disposable fixture")
	}
	if err = (&db.DatabaseConnection{Pool: pool}).Migrate(ctx); err != nil {
		fatal(err.Error())
	}
	password := os.Getenv("TEST_PASSWORD")
	if password == "" {
		password = "e2e_test_password"
	}
	hash, err := passwords.NewPassword(passwords.PasswordInput{Password: password})
	if err != nil {
		fatal(err.Error())
	}
	runSQL(ctx, pool, `INSERT INTO users(id,user_name,email,password,enabled,role) VALUES($1,'e2e_test','e2e_test@fixture.local',$3,true,'user'),($2,'e2e_admin','e2e_admin@fixture.local',$3,true,'admin') ON CONFLICT(id) DO NOTHING`, userID, adminID, string(hash))
	seedCatalog(ctx, pool)
	files := writeMedia(root)
	probe := `{"streams":[{"index":0,"codec_type":"video","codec_name":"h264","width":1280,"height":720,"pix_fmt":"yuv420p","r_frame_rate":"24/1","avg_frame_rate":"24/1","duration":"30.000000"},{"index":1,"codec_type":"audio","codec_name":"aac","sample_rate":"48000","channels":2,"duration":"30.000000"}],"format":{"format_name":"mp4","duration":"30.000000","nb_streams":2}}`
	for _, f := range files {
		runSQL(ctx, pool, `UPDATE videos SET media='file', video_path=$2, thumbnail_path=$3, file_size=$4, availability='public', probe_data=$5::jsonb WHERE id=$1`, f.id, f.video, f.thumb, f.size, probe)
	}
	seedLibrary(ctx, pool, files)
	fmt.Printf("fixture ready\ndownloads=%s\nuser=e2e_test\nadmin=e2e_admin\nvideo=%s\nstitch=%s\nshow=%s\nclip=%s\ncreator_path=/creators/channels/%s\n", root, videoStan, stitchID, showID, clipID, channelStan)
}

type mediaFile struct {
	id, video, thumb string
	size             int64
	fingerprint      string
}

func writeMedia(root string) []mediaFile {
	ids := []struct {
		id, title string
		rgb       color.RGBA
	}{
		{videoStan, "Stan Miller", color.RGBA{28, 48, 84, 255}},
		{videoAlec, "Alec Steele", color.RGBA{92, 48, 24, 255}},
		{videoAnge, "AngeTheGreat", color.RGBA{24, 64, 52, 255}},
		{videoBen, "Applied Science", color.RGBA{48, 36, 72, 255}},
		{videoAndras, "Andras Vujovits", color.RGBA{64, 56, 28, 255}},
		{videoApoc, "Apoc", color.RGBA{56, 28, 48, 255}},
	}
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		fatal("ffmpeg is required to build fixture playback files")
	}
	sources := publicSources()
	var out []mediaFile
	for _, item := range ids {
		dir := filepath.Join(root, item.id)
		if err = os.MkdirAll(dir, 0o700); err != nil {
			fatal(err.Error())
		}
		video := filepath.Join(dir, item.id+".video.mp4")
		colorHex := fmt.Sprintf("0x%02x%02x%02x", item.rgb.R, item.rgb.G, item.rgb.B)
		cmd := exec.Command(ffmpeg, "-hide_banner", "-loglevel", "error", "-y",
			"-f", "lavfi", "-i", "color=c="+colorHex+":size=1280x720:rate=24:duration=30",
			"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=30",
			"-shortest", "-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-c:a", "aac", "-movflags", "+faststart", video)
		if raw, e := cmd.CombinedOutput(); e != nil {
			fatal(fmt.Sprintf("fixture video %s: %v: %s", item.title, e, raw))
		}
		info, err := os.Stat(video)
		if err != nil {
			fatal(err.Error())
		}
		thumb := filepath.Join(dir, item.id+".thumbnail.jpg")
		src := sources[item.id]
		if src == "" {
			fatal("no public source for " + item.id)
		}
		fetchPoster(thumb, src)
		writeWaveform(dir)
		writeSeek(dir)
		h := sha256.New()
		fmt.Fprint(h, item.id)
		fmt.Fprintf(h, "|%d", info.Size())
		out = append(out, mediaFile{id: item.id, video: video, thumb: thumb, size: info.Size(), fingerprint: hex.EncodeToString(h.Sum(nil))[:24]})
	}
	return out
}

func writeSeek(videoDir string) {
	dir := filepath.Join(videoDir, "seek")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		fatal(err.Error())
	}
	manifest := `{"format":"rewind-seek-v1","levels":[]}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "seek.json"), []byte(manifest), 0o600); err != nil {
		fatal(err.Error())
	}
}

func writeWaveform(videoDir string) {
	dir := filepath.Join(videoDir, "waveform")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		fatal(err.Error())
	}
	const buckets = 300
	peaks := make([]byte, buckets*2)
	for i := 0; i < buckets; i++ {
		amp := int16(8000)
		if i%10 < 3 {
			amp = 200
		}
		peaks[i*2] = byte(amp)
		peaks[i*2+1] = byte(amp >> 8)
	}
	if err := os.WriteFile(filepath.Join(dir, "peaks.i16"), peaks, 0o600); err != nil {
		fatal(err.Error())
	}
	manifest := `{"format":"rewind-waveform-v1","bucket_ms":100,"sample_rate_hz":8000,"channels":1,"duration_seconds":30,"peaks_path":"peaks.i16"}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "waveform.json"), []byte(manifest), 0o600); err != nil {
		fatal(err.Error())
	}
}

func publicSources() map[string]string {
	raw, err := os.ReadFile("tests/fixtures/media/selected-public-metadata.json")
	if err != nil {
		fatal(err.Error())
	}
	var doc struct {
		Videos []struct {
			ID  string `json:"id"`
			Src string `json:"src"`
		} `json:"videos"`
	}
	if err = json.Unmarshal(raw, &doc); err != nil {
		fatal(err.Error())
	}
	out := make(map[string]string, len(doc.Videos))
	for _, video := range doc.Videos {
		if video.ID == "" || video.Src == "" {
			fatal("public metadata is missing a source")
		}
		out[video.ID] = video.Src
	}
	return out
}

func fetchPoster(path, src string) {
	ytdlp, err := exec.LookPath("yt-dlp")
	if err != nil {
		fatal("yt-dlp is required to fetch public thumbnails")
	}
	base := filepath.Join(filepath.Dir(path), ".public-poster")
	cmd := exec.Command(ytdlp, "--skip-download", "--write-thumbnail", "--convert-thumbnails", "jpg", "--no-progress", "--no-warnings", "-o", base, src)
	if raw, err := cmd.CombinedOutput(); err != nil {
		fatal(fmt.Sprintf("public thumbnail: %v: %s", err, raw))
	}
	jpg := base + ".jpg"
	data, err := os.ReadFile(jpg)
	if err != nil || len(data) < 1000 || data[0] != 0xFF || data[1] != 0xD8 {
		fatal("yt-dlp did not write a jpeg thumbnail")
	}
	if err = os.WriteFile(path, data, 0o600); err != nil {
		fatal(err.Error())
	}
	_ = os.Remove(jpg)
}

func seedCatalog(ctx context.Context, pool *pgxpool.Pool) {
	raw, err := os.ReadFile("tests/fixtures/media/selected-public-metadata.json")
	if err != nil {
		fatal(err.Error())
	}
	runSQL(ctx, pool, `INSERT INTO channels(id,platform,identity_key,uploader,canonical_url)
SELECT x.id,x.platform,x.identity_key,x.uploader,x.canonical_url
FROM jsonb_populate_recordset(NULL::channels, $1::jsonb->'channels') x
ON CONFLICT(id) DO NOTHING`, string(raw))
	runSQL(ctx, pool, `INSERT INTO videos(id,src,title,uploader,uploader_id,channel_id,channel_row_id,upload_date,duration_seconds,view_count,like_count,media,archived_by,tenant_id)
SELECT x.id,x.src,x.title,x.uploader,x.uploader_id,x.channel_id,x.channel_row_id,x.upload_date,x.duration_seconds,x.view_count,x.like_count,'metadata',$2,'00000000-0000-0000-0000-000000000000'::uuid
FROM jsonb_populate_recordset(NULL::videos, $1::jsonb->'videos') x
ON CONFLICT(id) DO NOTHING`, string(raw), userID)
}

func seedLibrary(ctx context.Context, pool *pgxpool.Pool, files []mediaFile) {
	contrast := `[{"start":18,"end":26,"text":"Contrast is the first decision in the composition."}]`
	plain := `[{"start":4,"end":12,"text":"This fixture line keeps the sample searchable."}]`
	runSQL(ctx, pool, `INSERT INTO video_transcripts(video_id,lang,format,text,raw,cues,source)
SELECT id,'en','json','Contrast is the first decision in the composition.','',$2::jsonb,'upload' FROM videos WHERE id=$1
ON CONFLICT(video_id,lang) DO UPDATE SET text=EXCLUDED.text, cues=EXCLUDED.cues, source='upload', search=to_tsvector('simple', EXCLUDED.text)`, videoStan, contrast)
	runSQL(ctx, pool, `INSERT INTO video_transcripts(video_id,lang,format,text,raw,cues,source)
SELECT id,'en','json','This fixture line keeps the sample searchable.','',$1::jsonb,'upload' FROM videos WHERE id<>$2
ON CONFLICT(video_id,lang) DO NOTHING`, plain, videoStan)
	runSQL(ctx, pool, `UPDATE videos SET transcript_coverage=1 WHERE id=$1`, videoStan)

	clips := []struct {
		id, video, title string
		start, end       float64
	}{
		{clipID, videoStan, "Contrast in the composition", 2, 12},
		{"50000000-0000-4000-8000-000000000002", videoStan, "A clear design idea", 12, 22},
		{"50000000-0000-4000-8000-000000000003", videoAlec, "Power hammer restoration", 4, 14},
		{"50000000-0000-4000-8000-000000000004", videoAnge, "Engine simulation note", 4, 14},
		{"50000000-0000-4000-8000-000000000005", videoBen, "Coil project note", 4, 12},
		{"50000000-0000-4000-8000-000000000006", videoAndras, "Tool changer note", 4, 14},
		{"50000000-0000-4000-8000-000000000007", videoApoc, "Character editor note", 4, 12},
	}
	for _, c := range clips {
		runSQL(ctx, pool, `INSERT INTO clips(id,video_id,start_ts,end_ts,duration,created_by,title) VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT(id) DO NOTHING`,
			c.id, c.video, c.start, c.end, c.end-c.start, userID, c.title)
	}
	runSQL(ctx, pool, `INSERT INTO user_videos(user_id,video_id) SELECT $1,id FROM videos ON CONFLICT DO NOTHING`, userID)

	doc := stitch.Document{
		Version: stitch.CurrentVersion, Title: "Public sample sequence", FPS: 24, Width: 1280, Height: 720,
		Segments: []stitch.Segment{
			{ID: "composition", Type: "video", VideoID: videoStan, Text: "Composition starts with a clear idea", StartUS: 0, SourceInUS: 2_000_000, DurationUS: 8_000_000},
			{ID: "workshop", Type: "video", VideoID: videoAlec, Text: "Restoring the power hammer", StartUS: 8_000_000, SourceInUS: 2_000_000, DurationUS: 8_000_000},
			{ID: "engine", Type: "video", VideoID: videoAnge, Text: "From code to a working engine", StartUS: 16_000_000, SourceInUS: 2_000_000, DurationUS: 8_000_000},
		},
		Captions: []stitch.Caption{}, Overlays: []stitch.Overlay{}, TimingLinks: []stitch.Group{}, PositionGroups: []stitch.Group{},
	}
	if err := stitch.Validate(doc); err != nil {
		fatal(err.Error())
	}
	docJSON, err := json.Marshal(doc)
	if err != nil {
		fatal(err.Error())
	}
	runSQL(ctx, pool, `INSERT INTO stitch_projects(id,created_by,title,format,quality,segments,global_filters,document,document_version,editor_enabled)
VALUES($1,$2,$3,'mp4','high','[]','[]',$4,1,true) ON CONFLICT(id) DO NOTHING`, stitchID, userID, doc.Title, docJSON)

	markdown := "# Fixture rundown\n\nStan Miller's lesson treats contrast as the first design decision.\n\nThe power hammer restoration and the engine simulation sit beside it in the sample sequence.\n"
	runSQL(ctx, pool, `INSERT INTO show_notes(id,owner_id,title,description,tenant_id) VALUES($1,$2,'Public sample rundown','Fixture show for the media capture.', '00000000-0000-0000-0000-000000000000') ON CONFLICT(id) DO NOTHING`, showID, userID)
	runSQL(ctx, pool, `INSERT INTO show_note_hosts(show_note_id,user_id,role) VALUES($1,$2,'owner') ON CONFLICT DO NOTHING`, showID, userID)
	runSQL(ctx, pool, `INSERT INTO show_note_documents(show_note_id,markdown,revision,snapshot,snapshot_revision)
VALUES($1,$2,0,$3,0) ON CONFLICT(show_note_id) DO NOTHING`, showID, markdown, shownote.EncodeInitialDocument(markdown))
	runSQL(ctx, pool, `UPDATE show_notes SET workspace_migrated_at=COALESCE(workspace_migrated_at, now()) WHERE id=$1`, showID)

	runSQL(ctx, pool, `INSERT INTO download_jobs(id,url,archived_by,status,video_id,finished_at) VALUES($1,'https://www.youtube.com/watch?v=W9JAaxDpwfY',$2,'succeeded',$3,now()) ON CONFLICT(id) DO NOTHING`,
		"58000000-0000-4000-8000-000000000001", userID, videoStan)
	runSQL(ctx, pool, `INSERT INTO watched_channels(id,created_by,url,label,cron_schedule,enabled,first_scan_done,next_scan_at)
VALUES('59000000-0000-4000-8000-000000000001',$1,'https://www.youtube.com/channel/UCw1PhINYrZcunZYrRWBahHg','Stan Miller','0 0 1 1 *',true,true, now()+interval '100 years')
ON CONFLICT(id) DO NOTHING`, userID)

	runSQL(ctx, pool, `INSERT INTO context_windows(id,video_id,start_ts,end_ts,title,summary,topics,entities,origin,transcript_cue_evidence,boundary_quality,created_by)
VALUES('57000000-0000-4000-8000-000000000001',$1,16,28,'Contrast in the lesson','The sample transcript names contrast as the first design decision.', ARRAY['composition']::text[], ARRAY['Stan Miller']::text[], 'user', $2::jsonb, 'cue', $3)
ON CONFLICT(id) DO NOTHING`, videoStan, contrast, userID)

	seedPeople(ctx, pool, files)
	seedDesk(ctx, pool)
	seedAnalyzer(ctx, pool)
	seedAgents(ctx, pool)
}

func seedPeople(ctx context.Context, pool *pgxpool.Pool, files []mediaFile) {
	runSQL(ctx, pool, `INSERT INTO embedding_models(id,name,revision,recipe,dimensions,license)
VALUES($1,'Fixture visual','fixture','solid-color',512,'fixture-only') ON CONFLICT(id) DO NOTHING`, modelID)
	people := []struct{ id, name, video, color string }{
		{"51000000-0000-4000-8000-000000000001", "Stan Miller", videoStan, "#1c3054"},
		{"51000000-0000-4000-8000-000000000002", "Alec Steele", videoAlec, "#5c3018"},
		{"51000000-0000-4000-8000-000000000003", "AngeTheGreat", videoAnge, "#184034"},
		{"51000000-0000-4000-8000-000000000004", "Applied Science", videoBen, "#302448"},
		{"51000000-0000-4000-8000-000000000005", "Andras Vujovits", videoAndras, "#40381c"},
		{"51000000-0000-4000-8000-000000000006", "Apoc", videoApoc, "#381c30"},
	}
	byVideo := map[string]mediaFile{}
	for _, f := range files {
		byVideo[f.id] = f
	}
	zeros := "[" + strings.Repeat("0,", 511) + "0]"
	for i, p := range people {
		runSQL(ctx, pool, `INSERT INTO people(id,name,color) VALUES($1,$2,$3) ON CONFLICT(id) DO NOTHING`, p.id, p.name, p.color)
		file := byVideo[p.video]
		setID := fmt.Sprintf("51100000-0000-4000-8000-%012d", i+1)
		faceID := fmt.Sprintf("51200000-0000-4000-8000-%012d", i+1)
		runSQL(ctx, pool, `INSERT INTO face_index_sets(id,video_id,model_id,asset_fingerprint,interval_seconds,start_ts,end_ts,status,active)
VALUES($1,$2,$3,$4,5,0,30,'succeeded',true) ON CONFLICT(id) DO NOTHING`, setID, p.video, modelID, file.fingerprint)
		runSQL(ctx, pool, `INSERT INTO face_observations(id,set_id,sample_index,face_index,sample_ts,frame_ref,width,height,box,score,eligible,embedding,person_id,assignment)
VALUES($1,$2,0,0,4,'fixture',320,320,'{"x1":40,"y1":40,"x2":280,"y2":280}',0.9,true,$3::vector,$4,'manual')
ON CONFLICT(id) DO NOTHING`, faceID, setID, zeros, p.id)
		runSQL(ctx, pool, `UPDATE people SET representative_id=$2 WHERE id=$1 AND representative_id IS NULL`, p.id, faceID)
		portrait := portraitJPEG(i)
		asset := frames.Asset{ID: p.video, Directory: filepath.Dir(file.video), File: file.video}
		if err := frames.StoreFacePreview(asset, file.fingerprint, setID, 0, 0, []byte(`{"x1":40,"y1":40,"x2":280,"y2":280}`), 320, 320, portrait); err != nil {
			fatal(err.Error())
		}
	}
}

func portraitJPEG(n int) []byte {
	palette := []color.RGBA{{180, 196, 220, 255}, {210, 160, 120, 255}, {140, 190, 170, 255}, {180, 160, 210, 255}, {210, 190, 120, 255}, {200, 140, 170, 255}}
	img := image.NewRGBA(image.Rect(0, 0, 320, 320))
	draw.Draw(img, img.Bounds(), image.NewUniform(palette[n%len(palette)]), image.Point{}, draw.Src)
	var b strings.Builder
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 80}); err != nil {
		fatal(err.Error())
	}
	return []byte(b.String())
}

func seedDesk(ctx context.Context, pool *pgxpool.Pool) {
	runSQL(ctx, pool, `INSERT INTO commenters(id,source,author_id,display_name,comment_count) VALUES
('56000000-0000-4000-8000-000000000001','youtube','plotter-fan','Plotter Fan',1),
('56000000-0000-4000-8000-000000000002','youtube','engine-notes','Engine Notes',1),
('56000000-0000-4000-8000-000000000003','youtube','hammer-restorer','Hammer Restorer',1)
ON CONFLICT(id) DO NOTHING`)
	runSQL(ctx, pool, `INSERT INTO video_comments(id,video_id,source,comment_id,author,author_id,text,raw,commenter_id) VALUES
('56100000-0000-4000-8000-000000000001',$1,'youtube','sample-c1','Plotter Fan','plotter-fan','The tool changer in this sample is the part I would rebuild first.','{}',$2),
('56100000-0000-4000-8000-000000000002',$3,'youtube','sample-c2','Engine Notes','engine-notes','Hearing the simulated engine makes the model easier to trust.','{}',$4)
ON CONFLICT(id) DO NOTHING`, videoAndras, "56000000-0000-4000-8000-000000000001", videoAnge, "56000000-0000-4000-8000-000000000002")
	runSQL(ctx, pool, `INSERT INTO commenter_edges(id,from_channel_id,commenter_id,kind,weight,evidence,video_id) VALUES
('56200000-0000-4000-8000-000000000001',$1,'56000000-0000-4000-8000-000000000001','commented_by',2,'{"note":"fixture comment"}',$2),
('56200000-0000-4000-8000-000000000002',$3,'56000000-0000-4000-8000-000000000002','commented_by',1,'{"note":"fixture comment"}',$4)
ON CONFLICT(id) DO NOTHING`, "90e04fe9-e2d5-4e99-bb29-637e8742a68f", videoAndras, "06b0993e-465a-4a9c-b4ed-ec06b7c5d906", videoAnge)
	runSQL(ctx, pool, `INSERT INTO channel_edges(id,from_channel_id,to_channel_id,kind,evidence,video_id,weight) VALUES
('56300000-0000-4000-8000-000000000001',$1,$2,'mention','Mention in the sample catalog',$3,2)
ON CONFLICT(id) DO NOTHING`, channelStan, "b6f8afbb-fdbe-4a75-b130-5569a00fa373", videoStan)
	runSQL(ctx, pool, `INSERT INTO campaigns(id,kind,normalized_text,comment_count,commenter_count,video_count) VALUES
('56400000-0000-4000-8000-000000000001','copypaste','Same note posted again',1,1,1) ON CONFLICT(id) DO NOTHING`)
	runSQL(ctx, pool, `INSERT INTO osint_flags(id,kind,commenter_id,video_id,score,evidence) VALUES
('56500000-0000-4000-8000-000000000001','newcomer','56000000-0000-4000-8000-000000000003',$1,0.4,'{"why":"First comment from this name on the channel."}')
ON CONFLICT(id) DO NOTHING`, videoAlec)
	runSQL(ctx, pool, `INSERT INTO commenter_watchlist(user_id,commenter_id,note) VALUES($1,'56000000-0000-4000-8000-000000000001','Pinned from the sample comments.') ON CONFLICT DO NOTHING`, userID)
}

func seedAnalyzer(ctx context.Context, pool *pgxpool.Pool) {
	runSQL(ctx, pool, `INSERT INTO channel_analyzer(channel_id,file_count,catalog_count,transcript_count,coverage_sum,coverage_n,avail_public,uploads_by_month,refreshed_at)
SELECT c.id, 1, 1, CASE WHEN v.transcript_coverage>0 THEN 1 ELSE 0 END, v.transcript_coverage, 1, 1,
 jsonb_build_object(to_char(v.upload_date,'YYYY-MM'), jsonb_build_object('video',1,'long_views',v.view_count,'long_seconds',v.duration_seconds,'long_dur_n',1,'long_likes',v.like_count)),
 now()
FROM channels c JOIN videos v ON v.channel_row_id=c.id
ON CONFLICT(channel_id) DO UPDATE SET file_count=EXCLUDED.file_count, catalog_count=EXCLUDED.catalog_count, transcript_count=EXCLUDED.transcript_count,
 coverage_sum=EXCLUDED.coverage_sum, coverage_n=EXCLUDED.coverage_n, avail_public=EXCLUDED.avail_public, uploads_by_month=EXCLUDED.uploads_by_month, refreshed_at=now(), dirty_at=NULL`)
	runSQL(ctx, pool, `INSERT INTO channel_count_weeks(channel_id,week_start,video_count,view_sum,like_sum)
SELECT v.channel_row_id, date_trunc('week', v.upload_date)::date, 1, v.view_count, v.like_count FROM videos v
ON CONFLICT(channel_id,week_start) DO NOTHING`)
	runSQL(ctx, pool, `INSERT INTO visual_index_sets(id,video_id,model_id,asset_fingerprint,interval_seconds,start_ts,end_ts,status,active)
SELECT '51300000-0000-4000-8000-000000000001', id, $2, 'fixture-scene-fingerprint', 5, 0, 30, 'succeeded', true FROM videos WHERE id=$1
ON CONFLICT(id) DO NOTHING`, videoStan, modelID)
}

func seedAgents(ctx context.Context, pool *pgxpool.Pool) {
	runSQL(ctx, pool, `INSERT INTO agent_activity_sessions(id,user_id,client,active_calls,last_seen_at,profile,profile_updated_at) VALUES
('fixture-plotter',$1,'rewind-mcp',0,now()+interval '10 minutes','{"name":"Plotter notes","description":"Finished a pass over the pen plotter sample.","current_task":"Noted the tool changer.","state":"finished"}',now()),
('fixture-engine',$1,'rewind-mcp',0,now()+interval '10 minutes','{"name":"Engine notes","description":"Finished a pass over the engine simulation.","current_task":"Noted the simulated engine.","state":"finished"}',now())
ON CONFLICT(id) DO UPDATE SET last_seen_at=now()+interval '10 minutes', profile=EXCLUDED.profile, profile_updated_at=now(), active_calls=0`, userID)
	runSQL(ctx, pool, `DELETE FROM agent_activity_events WHERE session_id IN ('fixture-plotter','fixture-engine')`)
	runSQL(ctx, pool, `INSERT INTO agent_activity_events(session_id,call_id,tool,status,duration_ms,resources,profile) VALUES
('fixture-plotter','51400000-0000-4000-8000-000000000001','search_transcript','completed',120,'{}','{"name":"Plotter notes","state":"finished"}'),
('fixture-engine','51400000-0000-4000-8000-000000000002','search_transcript','completed',140,'{}','{"name":"Engine notes","state":"finished"}')`)
	messages := `[{"role":"user","content":"What does the Stan Miller lesson say about contrast?"},{"role":"assistant","content":"The transcript says contrast is the first decision in the composition."}]`
	runSQL(ctx, pool, `INSERT INTO agent_conversations(id,user_id,title) VALUES('53000000-0000-4000-8000-000000000001',$1,'Contrast in the sample lesson') ON CONFLICT(id) DO NOTHING`, userID)
	runSQL(ctx, pool, `INSERT INTO agent_runs(id,conversation_id,user_id,status,runtime,messages) VALUES('53100000-0000-4000-8000-000000000001','53000000-0000-4000-8000-000000000001',$1,'completed','local',$2::jsonb) ON CONFLICT(id) DO NOTHING`, userID, messages)
}

func parseDSN(raw string) (string, error) {
	if raw == "" {
		return "", fmt.Errorf("set CAPTURE_DATABASE_URL to the disposable rewind_test database on localhost port 15439")
	}
	// pgx accepts postgres URLs. Check the host, port, and database before connecting.
	cfg, err := pgxpool.ParseConfig(raw)
	if err != nil {
		return "", err
	}
	host := cfg.ConnConfig.Host
	if host != "localhost" && host != "127.0.0.1" {
		return "", fmt.Errorf("seed refuses host %s", host)
	}
	if cfg.ConnConfig.Port != 15439 {
		return "", fmt.Errorf("seed refuses port %d", cfg.ConnConfig.Port)
	}
	name := cfg.ConnConfig.Database
	if name != "rewind_test" && name != "rewind_capture_v030" {
		return "", fmt.Errorf("seed refuses database %s", name)
	}
	return name, nil
}

func runSQL(ctx context.Context, pool *pgxpool.Pool, sql string, args ...any) {
	if _, err := pool.Exec(ctx, sql, args...); err != nil {
		fatal(fmt.Sprintf("%s: %v", firstLine(sql), err))
	}
}

func firstLine(sql string) string {
	line := strings.TrimSpace(strings.Split(sql, "\n")[0])
	if len(line) > 120 {
		return line[:120]
	}
	return line
}

func fatal(message string) {
	fmt.Fprintln(os.Stderr, message)
	os.Exit(1)
}

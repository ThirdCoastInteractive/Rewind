package runtimecfg

import (
	"math"
	"strconv"
	"strings"
)

// WhisperPresets are the models offered for installation and selection in Settings.
var WhisperPresets = []string{"tiny", "base", "small", "medium", "large-v3", "large-v3-turbo"}

const DefaultWhisperModel = "large-v3-turbo"

// LibraryMaxBytes caps all stored library assets. Zero disables uploads.
const LibraryMaxBytes = "library.max_bytes"

const WikiAutomaticPages = "wiki.automatic_pages"

// LibraryByteLimit also understands decimal strings written before this option
// was registered. An unset or malformed legacy cap leaves uploads disabled.
func LibraryByteLimit(raw []byte) int64 {
	value := strings.Trim(string(raw), "\" \t\r\n")
	// Postgres JSONB retains trailing fractional zeros on whole numbers.
	if whole, fraction, ok := strings.Cut(value, "."); ok && strings.Trim(fraction, "0") == "" {
		value = whole
	}
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// Setting describes a live option and the service that imports its bootstrap value.
type Setting struct {
	Key     string   `json:"key"`
	Label   string   `json:"label"`
	Kind    string   `json:"kind"`
	Default any      `json:"default"`
	Env     string   `json:"env,omitempty"`
	Owner   string   `json:"owner"`
	Min     float64  `json:"min,omitempty"`
	Max     float64  `json:"max,omitempty"`
	Choices []string `json:"choices,omitempty"`
}

// Fractional reports whether a numeric setting accepts fractional values.
func (s Setting) Fractional() bool {
	_, ok := s.Default.(float64)
	return s.Kind == "number" && ok
}

// Definition is the flat API representation used by services and MCP.
type Definition struct {
	Setting
	Group string `json:"group"`
}

type Section struct {
	ID, Title, Description string
	Panels                 []Panel
}

type Panel struct {
	Title, Description string
	Settings           []Setting
}

// Catalog defines the editable runtime settings, their validation and their
// position on the instance settings page. The runtime registry uses the same entries.
var Catalog = []Section{

	{"agent", "Agent", "Choose how your assistant works, and how much it can do in a run.", []Panel{
		{"Assistant model", "The local model used for conversations and archive tools.", []Setting{
			{"agent.writing_model", "Writing model (blank uses assistant)", "string", "", "", "web", 0, 0, nil},
			{"agent.discovery_model", "Discovery model (blank uses assistant)", "string", "", "", "web", 0, 0, nil},
			{"agent.thumbnail_model", "Thumbnail model (blank uses assistant)", "string", "", "", "web", 0, 0, nil},
			{"agent.review_model", "Review model (blank uses assistant)", "string", "", "", "web", 0, 0, nil},
			{"agent.model", "Agent model", "string", "qwen3.5:4b", "AGENT_MODEL", "ml", 0, 0, nil},
		}},
		{"Run limits & context", "Bound the work per run. Continue picks up from a saved checkpoint.", []Setting{
			{"agent.max_calls", "Tool calls per run", "number", 64, "", "web", 1, 1000, nil},
			{"agent.max_minutes", "Minutes per run", "number", 30, "", "web", 1, 240, nil},
			{"agent.context_tokens", "Context tokens", "number", 16384, "", "web", 4096, 131072, nil},
			{"agent.temperature", "Temperature", "number", 0.2, "", "web", 0, 2, nil},
			{"agent.max_output", "Output tokens per step", "number", 2048, "", "web", 256, 8192, nil},
			{"agent.concurrency", "Concurrent conversations", "number", 2, "", "web", 1, 8, nil},
		}},
	}},
	{"models", "Models & ML", "Manage your models and the work they power.", []Panel{
		{"Inference & memory", "Share capacity between interactive conversations and background work.", []Setting{
			{"ml.concurrent", "Concurrent jobs per ML kind", "number", 2, "", "ml", 1, 8, nil},
			{"ml.resident", "Resident Ollama models", "number", 2, "OLLAMA_MAX_LOADED_MODELS", "ml", 1, 8, nil},
			{"ml.keep_alive", "Idle residency seconds", "number", 300, "", "ml", 0, 3600, nil},
			{"gpu.max_use_percent", "GPU use cap percent", "number", 70, "", "ml", 1, 100, nil},
			{"gpu.reserve_mb", "GPU megabytes left free", "number", 4096, "", "ml", 0, 65536, nil},
		}},
		{"Job scheduling", "Control which background work runs and how often it retries.", []Setting{
			{"ml.max_attempts", "Maximum consecutive ML claims before a job fails", "number", 50, "", "ml", 1, 1000, nil},
			{"ml.paused", "Video processing paused", "boolean", false, "", "ml", 0, 0, nil},
			{"ml.catchup", "Archive catchup sweeps", "boolean", false, "", "ml", 0, 0, nil},
			{"ml.priority_shows", "Priority show creator ids, comma separated", "string", "77dd420f-36ba-4a80-84d6-3cda5047ffae,74a8502f-a33f-4d24-8454-c7e2fa958eae,2dbdb2c1-ca02-4f9b-80fe-c0e5b6ec2ea8", "", "ml", 0, 0, nil},
		}},
		{"Context windows", "Models that select meaningful passages from transcripts.", []Setting{
			{"ml.context_model", "Context window model", "string", "huihui_ai/qwen3.5-abliterated:4b", "CONTEXT_MODEL", "ml", 0, 0, nil},
			{"ml.challengers", "Context model fallbacks (comma separated)", "string", "qwen3.5:4b", "CONTEXT_MODEL_CHALLENGERS", "ml", 0, 0, nil},
		}},
		{"Transcription", "Turn speech into searchable text with Whisper.", []Setting{
			{"whisper.model", "Whisper model", "string", DefaultWhisperModel, "WHISPER_MODEL", "ml", 0, 0, WhisperPresets},
			{"whisper.language", "Transcription language", "string", "en", "WHISPER_LANGUAGE", "ml", 0, 0, nil},
			{"whisper.task", "Transcription task", "string", "transcribe", "WHISPER_TASK", "ml", 0, 0, []string{"transcribe", "translate"}},
			{"whisper.device", "Whisper device", "string", "cpu", "WHISPER_DEVICE", "ml", 0, 0, []string{"cpu", "cuda", "auto"}},
			{"whisper.ingest_device", "Ingest Whisper device (blank inherits Whisper device)", "string", "", "WHISPER_INGEST_DEVICE", "ml", 0, 0, []string{"", "cpu", "cuda", "auto"}},
			{"whisper.threads", "Whisper CPU threads (0 uses CPU cores minus two)", "number", 0, "WHISPER_THREADS", "ml", 0, 256, nil},
			{"whisper.server_args", "Additional supported whisper-server flags", "string", "", "WHISPER_SERVER_ARGS", "ml", 0, 0, nil},
			{"whisper.timeout", "Transcription timeout seconds (0 unlimited)", "number", 0, "WHISPER_TIMEOUT_SECONDS", "ml", 0, 86400, nil},
			{"whisper.pool_size", "Whisper servers (auto or a count)", "string", "auto", "", "ml", 0, 0, nil},
			{"whisper.max_pool", "Whisper server cap", "number", 2, "", "ml", 1, 8, nil},
			{"whisper.workstation_busy", "Workstation is using the GPU", "boolean", false, "", "ml", 0, 0, nil},
			{"transcription.slice_seconds", "Caption slice seconds (0 is 900 on CUDA and 300 on CPU)", "number", 0, "", "ml", 0, 1200, nil},
		}},
		{"Vision", "Visual search and indexing of existing videos.", []Setting{
			{"vision.device", "Vision device", "string", "cpu", "VISION_DEVICE", "ml", 0, 0, []string{"cpu", "cuda"}},
			{"vision.clip_model", "Visual search model", "string", "ViT-B-32__openai", "", "ml", 0, 0, []string{"ViT-B-32__openai"}},
			{"vision.backfill", "Visual backfill enabled", "boolean", false, "VISUAL_BACKFILL_ENABLED", "ml", 0, 0, nil},
			{"vision.face_auto_scan", "Scan newly acquired video media for faces", "boolean", true, "FACE_AUTO_SCAN_ENABLED", "ml", 0, 0, nil},
			{"vision.face_grouping", "Group selected face scans", "boolean", true, "FACE_AUTO_GROUP_ENABLED", "ml", 0, 0, nil},
		}},
		{"Audio analysis", "Identify speakers and automatically detect laughter and applause.", []Setting{
			{"diarize.model", "Diarization model", "string", "off", "DIARIZE_MODEL", "ml", 0, 0, []string{"off", "nemotron-3"}},
			{"diarize.device", "Diarization device", "string", "cpu", "DIARIZE_DEVICE", "ml", 0, 0, []string{"cpu", "cuda"}},
			{"diarize.backfill", "Diarization backfill", "boolean", false, "DIARIZE_BACKFILL", "ml", 0, 0, nil},
			{"audio_events.model", "Sound events", "string", "yamnet", "AUDIO_EVENTS_MODEL", "ml", 0, 0, []string{"yamnet", "off"}},
			{"audio_events.backfill", "Audio event backfill", "boolean", false, "AUDIO_EVENTS_BACKFILL", "ml", 0, 0, nil},
		}},
		{"Text classification", "Classify sentiment and toxicity in comments and speech.", []Setting{
			{"textcls.sentiment_model", "Comment/speech sentiment model", "string", "twitter-roberta-sentiment", "", "ml", 0, 0, []string{"twitter-roberta-sentiment"}},
			{"textcls.toxicity_model", "Comment/speech toxicity model", "string", "unbiased-toxic-roberta", "", "ml", 0, 0, []string{"unbiased-toxic-roberta"}},
			{"textcls.device", "Text classifier device", "string", "cpu", "TEXTCLS_DEVICE", "ml", 0, 0, []string{"cpu", "cuda"}},
		}},
		{"Clip judgments", "Assess generated shorts with a local model or the selected hosted provider.", []Setting{
			{"clip_judgment.provider", "Clip judgment provider", "string", "ollama", "CLIP_JUDGMENT_PROVIDER", "ml", 0, 0, []string{"off", "ollama", "jev"}},
			{"clip_judgment.model", "Clip judgment model (blank uses context model)", "string", "", "CLIP_JUDGMENT_MODEL", "ml", 0, 0, nil},
			{"clip_judgment.jev_model", "Jev judgment model", "string", "jev-latest", "CLIP_JUDGMENT_JEV_MODEL", "ml", 0, 0, nil},
		}},
	}},
	{"downloads", "Downloads", "Control download quality and throughput.", []Panel{
		{"Download behavior", "These defaults apply to new download work.", []Setting{
			{"downloads.workers", "Download workers per container", "number", 2, "DOWNLOAD_WORKERS", "downloader", 1, 32, nil},
			{"storage.downloads_min_free_bytes", "Minimum free bytes on the archive download volume", "number", 1073741824, "", "downloader", 0, 1e15, nil},
			{"storage.downloads_min_free_percent", "Minimum free percent on the archive download volume", "number", 0, "", "downloader", 0, 100, nil},
			{"storage.spool_min_free_bytes", "Minimum free bytes on the download spool volume", "number", 1073741824, "", "downloader", 0, 1e15, nil},
			{"storage.spool_min_free_percent", "Minimum free percent on the download spool volume", "number", 0, "", "downloader", 0, 100, nil},
			{"downloads.max_height", "Maximum video height (0 unlimited)", "number", 0, "", "web", 0, 8640, []string{"0", "360", "480", "720", "1080", "1440", "2160"}},
			{"downloads.user_agent", "Download user agent", "string", "", "USER_AGENT", "downloader", 0, 0, nil},
		}},
	}},
	{"processing", "Processing & Exports", "Balance background processing, playback previews, and output quality.", []Panel{
		{"Worker capacity", "Workers finish active jobs before applying a lower concurrency limit.", []Setting{
			{"processing.ingest_workers", "Ingest workers per container", "number", 2, "INGEST_WORKERS", "ingest", 1, 32, nil},
			{"processing.asset_workers", "Asset generation workers per container", "number", 2, "ASSET_WORKERS", "ingest", 1, 32, nil},
			{"processing.ffmpeg_threads", "FFmpeg threads for ingest/assets (keeps the host decoder free)", "number", 2, "FFMPEG_THREADS", "ingest", 1, 8, nil},
			{"processing.encoder_workers", "Encoder workers per container", "number", 2, "ENCODER_WORKERS", "encoder", 1, 32, nil},
			{"processing.export_encoder", "Export video encoder", "string", "cpu", "EXPORT_ENCODER", "encoder", 0, 0, []string{"cpu", "auto", "nvenc"}},
			{"processing.frame_workers", "Frame workers per container", "number", 2, "FRAME_WORKERS", "encoder", 1, 4, nil},
			{"processing.export_threads", "Threads for one export encode. 0 uses the CPU count, capped at 16.", "number", 0, "EXPORT_THREADS", "encoder", 0, 32, nil},
		}},
		{"Caption import", "Choose how captions enter the archive.", []Setting{
			{"ingest.catchup_caption_import", "Import caption sidecars during asset catchup", "boolean", false, "", "ingest", 0, 0, nil},
		}},
		{"Clip readiness", "Minimum transcript coverage required before a video is ready for clipping.", []Setting{
			{"clipready.min_transcript_coverage", "Minimum transcript coverage for clipping readiness", "number", 0.95, "", "web", 0.5, 1, nil},
		}},
		{"Seek previews", "Enable additional preview levels for more precise navigation.", []Setting{
			{"seek.xfine", "Extra-fine seek previews", "boolean", false, "SEEK_ENABLE_XFINE", "ingest", 0, 0, nil},
			{"seek.xxfine", "Double-fine seek previews", "boolean", false, "SEEK_ENABLE_XXFINE", "ingest", 0, 0, nil},
			{"seek.xxxfine", "Triple-fine seek previews", "boolean", false, "SEEK_ENABLE_XXXFINE", "ingest", 0, 0, nil},
		}},
		{"Playback previews", "Control the length of Stitch preview renders.", []Setting{
			{"stitch.preview_max_seconds", "Maximum Stitch preview range in seconds", "number", 15, "", "web", 1, 60, nil},
		}},
		{"Export defaults", "Defaults for newly requested exports.", []Setting{
			{"exports.format", "Default export format", "string", "mp4", "", "web", 0, 0, []string{"mp4", "webm"}},
			{"exports.quality", "Default export quality", "string", "high", "", "web", 0, 0, []string{"high", "max"}},
			{"exports.storage_bytes", "Export storage limit bytes (0 unlimited)", "number", 0, "", "web", 0, 1e15, nil},
			{"storage.exports_min_free_bytes", "Minimum free bytes on the export volume", "number", 1073741824, "", "encoder", 0, 1e15, nil},
			{"storage.exports_min_free_percent", "Minimum free percent on the export volume", "number", 0, "", "encoder", 0, 100, nil},
		}},
		{"Curse word filter", "Cover strong profanity and slurs in timed speech and subtitles. Include moderate words for a stricter edit. Including mild words covers both groups. Review YouTube titles, thumbnails and frequent profanity separately.", []Setting{
			{"censor.enabled", "Curse word filter", "boolean", false, "", "web", 0, 0, nil},
			{"censor.mode", "Replacement", "string", "silence", "", "web", 0, 0, []string{"silence", "tone", "clip"}},
			{"censor.moderate", "Include moderate words and abbreviations", "boolean", false, "", "web", 0, 0, nil},
			{"censor.mild", "Include mild and moderate words", "boolean", false, "", "web", 0, 0, nil},
			{"censor.mask", "Subtitle mask", "string", "asterisks", "", "web", 0, 0, []string{"asterisks", "bleep"}},
			{"censor.extra", "Extra words", "string", "", "", "web", 0, 0, nil},
			{"censor.allow", "Allow list", "string", "", "", "web", 0, 0, nil},
			{"censor.pad_ms", "Pad around each word (ms)", "number", 50, "", "web", 0, 500, nil},
			{"censor.tone_hz", "Tone frequency (Hz)", "number", 1000, "", "web", 200, 4000, nil},
			{"censor.clip", "Uploaded sound id", "string", "", "", "web", 0, 0, nil},
		}},
	}},
	{"publishing", "Publishing", "Set the requirements for publishing videos.", []Panel{
		{"Publication rules", "These checks apply when a video is submitted for publication.", []Setting{
			{"publishing.shorts_portrait", "Require 1080x1920 Shorts exports", "boolean", true, "", "web", 0, 0, nil},
			{"publishing.forbid_source_links", "Disallow original source links in public metadata", "boolean", false, "", "web", 0, 0, nil},
			{"publishing.allow_notifications", "Allow subscriber notifications", "boolean", true, "", "web", 0, 0, nil},
		}},
	}},
	{"osint", "OSINT", "Configure comment and chat analysis.", []Panel{
		{"Detection thresholds", "Set the thresholds used to flag activity for review.", []Setting{
			{"osint.toxicity_flag", "Toxicity flag threshold", "number", 0.7, "", "ml", 0, 1, nil},
			{"osint.raid_ratio", "Raid burst vs median ratio", "number", 4, "", "ml", 1, 20, nil},
			{"osint.style_min_n", "Min comments before style sock suggest", "number", 8, "", "ml", 3, 100, nil},
		}},
	}},
	{"wiki", "Wiki", "Choose how archive records contribute pages to the wiki.", []Panel{
		{"Automatic pages", "People and topics remain searchable when automatic page creation is off.", []Setting{
			{WikiAutomaticPages, "Create wiki pages for new people and qualifying topics", "boolean", true, "", "web", 0, 0, nil},
		}},
	}},
	{"library", "Library", "Manage shared media used in thumbnails.", []Panel{
		{"Asset storage", "The cap applies to stored plates and clipart across the library.", []Setting{
			{LibraryMaxBytes, "Asset library storage limit in bytes (0 disables uploads)", "number", 0, "", "web", 0, math.MaxInt64, nil},
		}},
	}},
}

// Registry provides the same flat list to validation, bootstrap, API and MCP callers.
var Registry = func() []Definition {
	var all []Definition
	for _, section := range Catalog {
		for _, panel := range section.Panels {
			for _, s := range panel.Settings {
				all = append(all, Definition{Setting: s, Group: section.Title})
			}
		}
	}
	return all
}()

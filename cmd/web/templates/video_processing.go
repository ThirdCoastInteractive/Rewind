package templates

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/plugin"
	"thirdcoast.systems/rewind/pkg/utils/format"
)

type mlCopy struct {
	Headline string
	Detail   string
}

func videoAutomationHoldLabel(raw []byte) string {
	var hold struct {
		Kinds  []string `json:"kinds"`
		Reason string   `json:"reason"`
	}
	if len(raw) > 0 && json.Unmarshal(raw, &hold) != nil {
		return "Current automation status unavailable."
	}
	if len(hold.Kinds) == 0 {
		return "No automation paused for this video."
	}
	label := "Automation paused for " + strings.Join(hold.Kinds, ", ")
	if hold.Reason != "" {
		return label + " · " + hold.Reason
	}
	return label + "."
}

// TranscriptProgressView holds values rendered in the live caption progress region.
type TranscriptProgressView struct {
	Live          bool
	Speakers      string
	ContextEnd    string
	Active        bool
	Percent       *int
	CoveredLabel  string
	DurationLabel string
	SlicesDone    int
	SlicesTotal   int
	Device        string
	RTF           float64
	ETA           string
}

func mlQueueSummary(counts []*db.CountMLJobsRow) string {
	if len(counts) == 0 {
		return "No ML jobs."
	}
	var queued, processing, cooldown, cancelled, paused, waiting, succeeded, failed int64
	for _, row := range counts {
		if row == nil {
			continue
		}
		switch row.Status {
		case "queued":
			queued += row.N
		case "retry_wait":
			cooldown += row.N
		case "processing":
			processing += row.N
		case "cancelled":
			cancelled += row.N
		case "paused":
			paused += row.N
		case "waiting_model", "waiting_assets":
			waiting += row.N
		case "succeeded":
			succeeded += row.N
		case "failed":
			failed += row.N
		}
	}
	return fmt.Sprintf("%d queued · %d running · %d waiting · %d cooling down · %d paused · %d succeeded · %d failed · %d cancelled", queued, processing, waiting, cooldown, paused, succeeded, failed, cancelled)
}

func mlCountByKind(counts []*db.CountMLJobsRow, kind string) int64 {
	var n int64
	for _, row := range counts {
		if row == nil || (kind != "" && kind != "all" && row.Kind != kind) {
			continue
		}
		switch row.Status {
		case "queued", "retry_wait", "processing", "waiting_model", "waiting_assets":
			n += row.N
		}
	}
	return n
}

func mlCountByStatus(counts []*db.CountMLJobsRow, status string) int64 {
	var n int64
	for _, row := range counts {
		if row == nil {
			continue
		}
		if status == "all" || status == "" {
			n += row.N
			continue
		}
		switch status {
		case "queued":
			if row.Status == "queued" {
				n += row.N
			}
		case "cooldown":
			if row.Status == "retry_wait" {
				n += row.N
			}
		case "processing":
			if row.Status == "processing" {
				n += row.N
			}
		case "waiting":
			if row.Status == "waiting_model" || row.Status == "waiting_assets" {
				n += row.N
			}
		default:
			if row.Status == status {
				n += row.N
			}
		}
	}
	return n
}

func llamaServerKilled(raw string) bool {
	haystack := strings.ToLower(raw)
	return strings.Contains(haystack, "llama-server") || strings.Contains(haystack, "llama runner") || strings.Contains(haystack, "signal: killed")
}

func currentAndEarlierMLJobs(jobs []*db.MlJob) (current, earlier []*db.MlJob) {
	seen := map[string]bool{}
	for _, job := range jobs {
		if job == nil {
			continue
		}
		if seen[job.Kind] {
			earlier = append(earlier, job)
			continue
		}
		seen[job.Kind] = true
		current = append(current, job)
	}
	return current, earlier
}

func allAssetsScope(scope *string) bool {
	if scope == nil {
		return true
	}
	trimmed := strings.TrimSpace(*scope)
	return trimmed == "" || trimmed == "all"
}

// AllAssetsQueueNote is the line above the asset buttons while an all-assets job is queued or running.
func AllAssetsQueueNote(jobs []*db.IngestJob) string {
	var queued, failed *db.IngestJob
	for _, job := range jobs {
		if job == nil || !allAssetsScope(job.AssetScope) {
			continue
		}
		switch string(job.Status) {
		case "queued", "processing":
			if queued == nil {
				queued = job
			}
		case "failed":
			if failed == nil {
				failed = job
			}
		}
	}
	if queued == nil {
		return ""
	}
	note := "All assets are queued."
	if string(queued.Status) == "processing" {
		note = "All assets are regenerating."
	}
	if failed != nil && failed.CreatedAt.Time.Before(queued.CreatedAt.Time) && failed.LastError != nil && strings.TrimSpace(*failed.LastError) != "" {
		note += " The previous attempt failed: " + strings.TrimSpace(*failed.LastError) + "."
	}
	return note
}

func relevantMLHealth(jobs []*db.MlJob, health []*db.MlRuntimeHealth, hasTranscript bool) []*db.MlRuntimeHealth {
	want := map[string]bool{}
	if !hasTranscript {
		want["transcribe"] = true
	}
	for _, j := range jobs {
		if j == nil {
			continue
		}
		want[j.Kind] = true
	}
	var out []*db.MlRuntimeHealth
	for _, h := range health {
		if h == nil || strings.TrimSpace(h.LastError) == "" || !want[h.Kind] {
			continue
		}
		switch h.Kind {
		case "comment_classify", "visual_index":
			continue
		}
		out = append(out, h)
	}
	return out
}

func latestMLJob(jobs []*db.MlJob, kind string) *db.MlJob {
	for _, j := range jobs {
		if j != nil && j.Kind == kind {
			return j
		}
	}
	return nil
}

func mlHealth(health []*db.MlRuntimeHealth, kind string) *db.MlRuntimeHealth {
	for _, h := range health {
		if h != nil && h.Kind == kind {
			return h
		}
	}
	return nil
}

func mlJobLooksUnhealthy(status string, attempts int32, lastError string) bool {
	switch status {
	case "waiting_model", "waiting_assets", "retry_wait", "failed", "paused", "cancelled":
		return true
	case "queued":
		// Queue claim counts and stale errors do not establish a current runtime failure.
		return false
	default:
		return false
	}
}

func healthHasError(h *db.MlRuntimeHealth) bool {
	return h != nil && strings.TrimSpace(h.LastError) != ""
}

// SkipRange is one manual section that transcription, chapters, speakers, sound events, visual search, and faces leave alone. The video file stays.
type SkipRange struct {
	ID    string
	Label string
}

// GeneratedAssets is what this video has already saved, plus which detectors are on.
type GeneratedAssets struct {
	JobActions            map[string][]string
	MediaErrors           map[string]string
	MediaUnavailable      bool
	TranscriptPartial     bool
	CaptionState          string
	ContextRequested      bool
	HasTranscript         bool
	Windows               int
	ShortCount            int
	RefinedShortCount     int
	HasSpeakers           bool
	SpeakerTurns          int
	HasVoiceMatch         bool
	VoiceMatchCount       int
	VoiceProfilesEligible bool
	HasSoundEvents        bool
	ClipJudgmentCount     int
	ClipJudgmentOn        bool
	SpeechScoreCount      int
	HasFaces              bool
	FaceCount             int
	SpeakersOn            bool
	SoundEventsOn         bool
	Paused                bool
	SkipRanges            []SkipRange
}

type mlWorkflowButton struct {
	Kind       string
	Label      string
	Help       string
	State      string
	StateLabel string
	Detail     string
	Disabled   bool
	Signal     string
}

type videoProcessingSection struct {
	Label  string
	Stages []mlWorkflowButton
}

func workflowAttention(state string) bool {
	return state == "failed" || state == "cancelled" || state == "stopped"
}

func videoProcessingSummary(workflows []mlWorkflowButton, mediaErrors map[string]string) (ready, active, attention, total int) {
	total = len(workflows)
	for _, stage := range workflows {
		switch {
		case workflowAttention(stage.State):
			attention++
		case stage.State == "ready":
			ready++
		case stage.State == "running", stage.State == "queued":
			active++
		}
	}
	for _, msg := range mediaErrors {
		if strings.TrimSpace(msg) != "" {
			attention++
		}
	}
	return ready, active, attention, total
}

func videoProcessingSections(workflows []mlWorkflowButton, mediaErrors map[string]string) []videoProcessingSection {
	attention := videoProcessingSection{Label: "Needs attention"}
	progress := videoProcessingSection{Label: "In progress"}
	waiting := videoProcessingSection{Label: "Waiting"}
	ready := videoProcessingSection{Label: "Available"}
	other := videoProcessingSection{Label: "Other analysis"}
	for _, stage := range workflows {
		switch {
		case workflowAttention(stage.State):
			attention.Stages = append(attention.Stages, stage)
		case stage.State == "ready":
			ready.Stages = append(ready.Stages, stage)
		case stage.State == "running", stage.State == "queued":
			progress.Stages = append(progress.Stages, stage)
		case stage.State == "waiting", stage.State == "blocked", stage.State == "paused":
			waiting.Stages = append(waiting.Stages, stage)
		default:
			other.Stages = append(other.Stages, stage)
		}
	}
	scopes := make([]string, 0, len(mediaErrors))
	for scope := range mediaErrors {
		scopes = append(scopes, scope)
	}
	sort.Strings(scopes)
	labels := map[string]string{"thumbnail": "Thumbnail", "preview": "Preview", "seek": "Seek thumbnails", "waveform": "Waveform", "streams": "Playback streams", "probe": "Media metadata", "all": "Media preparation"}
	for _, scope := range scopes {
		detail := firstSentence(collapseSpace(mediaErrors[scope]), 240)
		if detail == "" {
			continue
		}
		label := labels[scope]
		if label == "" {
			label = "Media preparation (" + scope + ")"
		}
		attention.Stages = append(attention.Stages, mlWorkflowButton{Kind: "media-" + scope, Label: label, State: "failed", StateLabel: "Failed", Detail: detail, Disabled: true})
	}
	return []videoProcessingSection{attention, progress, waiting, ready, other}
}

func mlWorkflowButtons(assets GeneratedAssets, jobs []*db.MlJob, health []*db.MlRuntimeHealth) []mlWorkflowButton {
	current := func(kind string) *db.MlJob {
		job := latestMLJob(jobs, kind)
		if job != nil && job.Status == "waiting_model" && strings.TrimSpace(job.LastError) == "" {
			if runtime := mlHealth(health, kind); healthHasError(runtime) {
				copy := *job
				copy.LastError = runtime.LastError
				return &copy
			}
		}
		return job
	}
	contextJob := current("context_windows")
	context := contextWorkflow(assets, contextJob)
	if !assets.HasTranscript && assets.CaptionState == "no_speech" {
		context.State, context.StateLabel, context.Detail, context.Disabled = "off", "No speech", "Chapters need spoken captions.", true
	} else if wait := workflowDependencyDetail(contextJob, jobs); wait != "" {
		context.Detail = wait
	}
	workflows := []mlWorkflowButton{
		captionsWorkflow(assets, current("transcribe")),
		soundEventsWorkflow(assets, current("audio_events")),
		speakersWorkflow(assets, current("diarize")),
		voiceMatchWorkflow(assets, current("voice_match")),
		context,
		boundariesWorkflow(assets, current("refine_boundaries")),
		clipJudgmentWorkflow(assets, current("clip_judgment")),
		facesWorkflow(assets, current("face_index")),
		commentToneWorkflow(jobs),
		speechToneWorkflow(assets, jobs),
	}
	if assets.MediaUnavailable {
		for i := range workflows {
			stage := &workflows[i]
			if stage.Kind != "comment-tone" && (stage.State == "missing" || stage.State == "blocked") {
				stage.State, stage.StateLabel, stage.Detail, stage.Disabled = "blocked", "Needs source video", "Waiting for the media archive.", true
			}
		}
	}
	return workflows
}

func captionsWorkflow(assets GeneratedAssets, job *db.MlJob) mlWorkflowButton {
	ready := "Transcript saved"
	if assets.TranscriptPartial {
		ready = "Partial transcript saved"
	}
	state, label, detail, disabled := assetWorkflowState(assets.HasTranscript, ready, "No transcript saved yet.", job)
	if job != nil && job.Status == "processing" {
		if progress := mlTranscribeProgress(job.Checkpoint, job.FailureCount); progress != "" {
			detail = progress
		}
	}
	if !assets.HasTranscript && assets.CaptionState == "no_speech" {
		state, label, detail, disabled = "ready", "No speech", "Rewind checked this video and found no speech to caption.", true
	} else if (assets.CaptionState == "missing" || assets.CaptionState == "needs_recovery") && state == "missing" && !assets.Paused {
		state, label, detail, disabled = "waiting", "Automatic", "Rewind will queue captions as space becomes available.", true
	} else if assets.CaptionState == "held" {
		state, label, detail, disabled = "paused", "Paused", "Caption automation was paused for this video.", true
	}
	if assets.TranscriptPartial && state == "ready" {
		state, label = "waiting", "Partial"
	}
	return mlWorkflowButton{Kind: "captions", Label: "Captions", Help: "Speech-to-text for this video. Ready means a transcript is saved.", State: state, StateLabel: label, Detail: detail, Disabled: disabled, Signal: "wfCaptions"}
}

func contextWorkflow(assets GeneratedAssets, job *db.MlJob) mlWorkflowButton {
	readyDetail := fmt.Sprintf("%d context windows saved", assets.Windows)
	state, label, detail, disabled := assetWorkflowState(assets.Windows > 0, readyDetail, "No chapters generated yet.", job)
	if (!assets.HasTranscript || assets.TranscriptPartial) && state == "missing" {
		state, label, detail, disabled = "blocked", "Needs captions", "Waiting for captions", true
		if assets.TranscriptPartial {
			detail = "Waiting for fuller captions"
		}
	}
	if assets.Windows == 0 && job != nil && (job.Status == "cancelled" || job.Status == "failed") {
		detail = contextFailureDetail(job)
		state = "failed"
		label = "Failed"
		if job.Status == "cancelled" {
			label = "Cancelled"
		}
		disabled = false
	}
	if assets.ContextRequested && !workflowBusy(job) && state == "blocked" {
		detail = "Requested. Context will queue when captions are ready."
	}
	return mlWorkflowButton{Kind: "context", Label: "Context", Help: "Chapters, topics, and quotes from the transcript.", State: state, StateLabel: label, Detail: detail, Disabled: disabled, Signal: "wfContext"}
}

func contextFailureDetail(job *db.MlJob) string {
	raw := ""
	if job != nil {
		raw = job.LastError
	}
	if llamaServerKilled(raw) {
		return "The chapter model was killed while loading."
	}
	headline := mlErrorCopy(raw).Headline
	if headline == "" {
		headline = "The last context run failed."
	}
	return headline
}

func speakersWorkflow(assets GeneratedAssets, job *db.MlJob) mlWorkflowButton {
	ready := "Speaker turns saved"
	if assets.SpeakerTurns > 0 {
		ready = fmt.Sprintf("%d speaker turns saved", assets.SpeakerTurns)
	}
	state, label, detail, disabled := assetWorkflowState(assets.HasSpeakers, ready, "No speaker turns yet", job)
	if job != nil && job.Status == "processing" {
		detail = mlJobProgress(job.Checkpoint)
		if detail == "" {
			detail = "Detecting speaker turns."
		}
		if assets.SpeakerTurns > 0 {
			detail = fmt.Sprintf("%s %d turns already saved.", detail, assets.SpeakerTurns)
		}
	}
	if !assets.SpeakersOn && state == "missing" {
		state, label, detail, disabled = "off", "Off", "Turn speaker detection on in model settings", true
	}
	return mlWorkflowButton{Kind: "speakers", Label: "Speakers", Help: "Who is speaking, from the audio.", State: state, StateLabel: label, Detail: detail, Disabled: disabled, Signal: "wfSpeakers"}
}

func commentToneWorkflow(jobs []*db.MlJob) mlWorkflowButton {
	job := latestMLJob(jobs, plugin.KindClassify)
	ready := mlKindSucceeded(jobs, plugin.KindClassify)
	state, label, detail, disabled := assetWorkflowState(ready, "Comment scores saved.", "No comment scores yet.", job)
	state, label, detail, disabled = toneFailure(job, state, label, detail, disabled)
	return mlWorkflowButton{
		Kind: "comment-tone", Label: "Comment tone",
		Help:  "Score comment sentiment and toxicity. Running again keeps the dossiers on Investigate.",
		State: state, StateLabel: label, Detail: detail, Disabled: disabled, Signal: "wfCommentTone",
	}
}

func speechToneWorkflow(assets GeneratedAssets, jobs []*db.MlJob) mlWorkflowButton {
	job := latestMLJob(jobs, plugin.KindSpeechTone)
	ready := assets.SpeechScoreCount > 0 || mlKindSucceeded(jobs, plugin.KindSpeechTone)
	readyDetail := "Speech scores saved"
	if assets.SpeechScoreCount > 0 {
		readyDetail = fmt.Sprintf("%d segments scored", assets.SpeechScoreCount)
	}
	state, label, detail, disabled := assetWorkflowState(ready, readyDetail, "No speech scores yet", job)
	if !assets.HasTranscript && state == "missing" {
		state, label, detail, disabled = "blocked", "Needs captions", "Waiting for captions", true
	}
	state, label, detail, disabled = toneFailure(job, state, label, detail, disabled)
	return mlWorkflowButton{
		Kind: "speech-tone", Label: "Speech tone",
		Help:  "Score speech sentiment and toxicity from the transcript. Saved scores stay until a new run replaces them.",
		State: state, StateLabel: label, Detail: detail, Disabled: disabled, Signal: "wfSpeechTone",
	}
}

func mlKindSucceeded(jobs []*db.MlJob, kind string) bool {
	for _, job := range jobs {
		if job != nil && job.Kind == kind && job.Status == "succeeded" {
			return true
		}
	}
	return false
}

func toneFailure(job *db.MlJob, state, label, detail string, disabled bool) (string, string, string, bool) {
	if job == nil || job.Status != "failed" || state != "failed" {
		return state, label, detail, disabled
	}
	if headline := mlErrorCopy(job.LastError).Headline; headline != "" {
		detail = headline
	}
	return state, label, detail, disabled
}

func soundEventsWorkflow(assets GeneratedAssets, job *db.MlJob) mlWorkflowButton {
	state, label, detail, disabled := assetWorkflowState(assets.HasSoundEvents, "Sound events saved", "No sound events yet", job)
	if !assets.SoundEventsOn && state == "missing" {
		state, label, detail, disabled = "off", "Off", "Turn sound event detection on in model settings", true
	}
	return mlWorkflowButton{Kind: "events", Label: "Sound events", Help: "Laughter, applause, and other non-speech sounds.", State: state, StateLabel: label, Detail: detail, Disabled: disabled, Signal: "wfEvents"}
}

func voiceMatchWorkflow(assets GeneratedAssets, job *db.MlJob) mlWorkflowButton {
	ready := "Voice matches saved"
	if assets.VoiceMatchCount > 0 {
		ready = fmt.Sprintf("%d speaker matches saved", assets.VoiceMatchCount)
	}
	state, label, detail, disabled := assetWorkflowState(assets.HasVoiceMatch, ready, "No voice matches yet", job)
	if !assets.SpeakersOn && !workflowBusy(job) {
		state, label, detail, disabled = "off", "Off", "Turn speaker detection on in model settings", true
	} else if !assets.HasSpeakers && !workflowBusy(job) {
		state, label, detail, disabled = "blocked", "Needs speakers", "Run speaker detection first", true
	} else if !assets.VoiceProfilesEligible && !assets.HasVoiceMatch && !workflowBusy(job) {
		state, label, detail, disabled = "blocked", "No profiles", "Enroll a speaker voice reference first", true
	}
	return mlWorkflowButton{Kind: "voice-match", Label: "Voice match", Help: "Match diarized speakers to enrolled voice profiles.", State: state, StateLabel: label, Detail: detail, Disabled: disabled, Signal: "wfVoiceMatch"}
}

func boundariesWorkflow(assets GeneratedAssets, job *db.MlJob) mlWorkflowButton {
	ready := "Short boundaries refined"
	if assets.RefinedShortCount > 0 {
		ready = fmt.Sprintf("%d/%d shorts refined", assets.RefinedShortCount, assets.ShortCount)
	} else if job != nil && job.Status == "succeeded" {
		ready = "Boundaries checked"
	}
	isReady := assets.RefinedShortCount > 0 || (job != nil && job.Status == "succeeded" && assets.Windows > 0)
	state, label, detail, disabled := assetWorkflowState(isReady, ready, "No refined boundaries yet", job)
	if assets.Windows == 0 && !workflowBusy(job) {
		state, label, detail, disabled = "blocked", "Needs context", "Run Context first", true
	}
	return mlWorkflowButton{Kind: "boundaries", Label: "Boundaries", Help: "Align generated short boundaries to waveform, reactions, and speaker turns.", State: state, StateLabel: label, Detail: detail, Disabled: disabled, Signal: "wfBoundaries"}
}

func clipJudgmentWorkflow(assets GeneratedAssets, job *db.MlJob) mlWorkflowButton {
	ready := "Clip judgments saved"
	if assets.ClipJudgmentCount > 0 {
		ready = fmt.Sprintf("%d clips judged", assets.ClipJudgmentCount)
	}
	state, label, detail, disabled := assetWorkflowState(assets.ClipJudgmentCount > 0, ready, "No clip judgments yet", job)
	if !assets.ClipJudgmentOn && !workflowBusy(job) {
		state, label, detail, disabled = "off", "Off", "Enable clip judgment in model settings", true
	} else if assets.Windows == 0 && !workflowBusy(job) {
		state, label, detail, disabled = "blocked", "Needs context", "Run Context first", true
	}
	return mlWorkflowButton{Kind: "clip-judgment", Label: "Clip judgment", Help: "Score and rank candidate clips from context windows.", State: state, StateLabel: label, Detail: detail, Disabled: disabled, Signal: "wfClipJudgment"}
}

func facesWorkflow(assets GeneratedAssets, job *db.MlJob) mlWorkflowButton {
	ready := "Faces indexed"
	if assets.FaceCount > 0 {
		ready = fmt.Sprintf("%d faces detected", assets.FaceCount)
	}
	state, label, detail, disabled := assetWorkflowState(assets.HasFaces, ready, "No face scan yet", job)
	return mlWorkflowButton{Kind: "faces", Label: "Faces", Help: "Detect and group people appearing in this video.", State: state, StateLabel: label, Detail: detail, Disabled: disabled, Signal: "wfFaces"}
}

func assetWorkflowState(ready bool, readyDetail, missingDetail string, job *db.MlJob) (state, label, detail string, disabled bool) {
	detail = missingDetail
	if ready {
		detail = readyDetail
	}
	if job != nil {
		if wait := workflowWait(job); wait != "" {
			return "blocked", "Blocked", wait, true
		}
		switch job.Status {
		case "processing":
			if progress := mlJobProgress(job.Checkpoint); progress != "" {
				detail = progress
			}
			if detail == missingDetail {
				detail = "The worker has started this stage."
			}
			return "running", "Running", detail, true
		case "queued":
			if !ready {
				detail = "Waiting for a worker."
			}
			return "queued", "Queued", detail, true
		case "waiting_model", "waiting_assets":
			detail = workflowFailureDetail(job, mlJobStatusLabel(job.Status, job.Attempts, job.LastError))
			if ready {
				detail += " · " + readyDetail + "."
			}
			return "waiting", "Waiting", detail, false
		case "retry_wait":
			detail = workflowFailureDetail(job, "The previous attempt did not finish.") + " · " + mlJobRetryState(job.RetryAt)
			if ready {
				detail += " · " + readyDetail + "."
			}
			return "waiting", "Retry scheduled", detail, true
		case "paused":
			return "paused", "Paused", detail, false
		case "cancelled":
			if ready {
				return "cancelled", "Update cancelled", readyDetail + ". The replacement was cancelled.", false
			}
			return "cancelled", "Cancelled", workflowFailureDetail(job, "This run was cancelled."), false
		case "failed":
			if ready {
				return "failed", "Update failed", workflowFailureDetail(job, "The last run failed.") + " · " + readyDetail + ".", false
			}
			return "failed", "Failed", workflowFailureDetail(job, "The worker reported a failure without a reason."), false
		case "stopped":
			return "stopped", "Stopped", workflowFailureDetail(job, "Automatic attempts have stopped."), false
		}
	}
	if ready {
		return "ready", "Ready", readyDetail, false
	}
	return "missing", "Missing", missingDetail, false
}

func workflowFailureDetail(job *db.MlJob, defaultDetail string) string {
	raw := strings.ToLower(job.LastError)
	if job.Kind == "audio_events" {
		if message := extractJSONError(job.LastError); message != "" && strings.Contains(raw, "could not be decoded") {
			return firstSentence(message, 240)
		}
		switch {
		case strings.Contains(raw, "yamnet is not installed"):
			return "The YAMNet sound detector is missing. Install it in model settings."
		case strings.Contains(raw, "audio_events_url is not configured"):
			return "The sound detector service is not configured. Check the instance's sound event settings."
		case strings.Contains(raw, "connection refused"):
			return "Rewind could not reach the sound detector service. Check whether it is running."
		case strings.Contains(raw, "waiting_assets: no video file"):
			return "The sound detector cannot read the archived video file. Restore the file or archive it again."
		}
	}
	if strings.TrimSpace(job.LastError) == "coverage_low" {
		return "The last pass covered less than 90% of the recording."
	}
	copy := mlErrorCopy(job.LastError)
	if copy.Detail != "" {
		return copy.Headline + " · " + copy.Detail
	}
	if copy.Headline != "" {
		return copy.Headline
	}
	return defaultDetail
}

func workflowDependencyDetail(job *db.MlJob, jobs []*db.MlJob) string {
	wait := workflowWait(job)
	if wait == "" {
		return ""
	}
	_, kind, _ := strings.Cut(job.WaitReason, ":")
	dependency := latestMLJob(jobs, kind)
	if dependency == nil {
		return wait
	}
	switch dependency.Status {
	case "processing":
		return wait + " · now running"
	case "retry_wait":
		return wait + " · retry scheduled"
	case "failed", "stopped":
		return wait + " · dependency failed"
	}
	return wait
}

func workflowWait(job *db.MlJob) string {
	if job == nil {
		return ""
	}
	switch job.Status {
	case "queued", "waiting_model", "waiting_assets", "retry_wait":
	default:
		return ""
	}
	reason := job.WaitReason
	if name, ok := mlJobWaitKind(reason, "dependency:"); ok {
		return "Waiting for " + strings.ToLower(name)
	}
	for _, prefix := range []string{"cancelled:", "missing_file:", "coverage_low:"} {
		if strings.HasPrefix(reason, prefix) {
			return mlJobWaitLabel(job.Kind, reason, "")
		}
	}
	return mlJobWaitLabel(job.Kind, reason, job.ParkedByRuntime)
}

func workflowBusy(job *db.MlJob) bool {
	return job != nil && (job.Status == "queued" || job.Status == "processing")
}

func mediaAssetState(video VideoDetail, scope string) string {
	if scope == "" {
		return ""
	}
	if video.ActiveRegenScopes[scope] || video.ActiveRegenScopes[""] {
		return "Queued"
	}
	switch video.AssetStates[scope] {
	case "source":
		return "Source only"
	case "ready":
		return "Ready"
	case "partial":
		return "Partial"
	case "unverified":
		return "Unverified"
	}
	return "Missing"
}

func mlKindLabel(kind string) string {
	if workflow, ok := plugin.LookupMLWorkflow(kind); ok {
		if workflow.DetailLabel != "" {
			return workflow.DetailLabel
		}
		return workflow.Label
	}
	if kind == "" {
		return "ML job"
	}
	return kind
}

func mlJobStatusLabel(status string, attempts int32, lastError string) string {
	switch status {
	case "succeeded":
		return "succeeded"
	case "processing":
		return "running"
	case "failed":
		return "failed"
	case "paused":
		return "paused"
	case "cancelled":
		return "cancelled"
	case "superseded":
		return "superseded"
	case "waiting_model":
		return "waiting for model"
	case "waiting_assets":
		return "waiting for video file"
	case "retry_wait":
		return "retry cooldown"
	case "queued":
		if mlJobLooksUnhealthy(status, attempts, lastError) {
			return "waiting after retries"
		}
		return "queued"
	default:
		if status == "" {
			return "unknown"
		}
		return status
	}
}

func mlJobRetryState(retryAt pgtype.Timestamptz) string {
	if !retryAt.Valid {
		return "Waiting for a worker to retry"
	}
	if retryAt.Time.After(time.Now()) {
		return "Retry cooldown until " + retryAt.Time.UTC().Format("Jan 2 15:04:05 UTC")
	}
	return "Cooldown ended · waiting for a worker"
}

func mlJobHeadline(kind, status string, attempts int32, lastError string) string {
	return mlKindLabel(kind) + " · " + mlJobStatusLabel(status, attempts, lastError)
}

func mlDurationLane(seconds *int32) string {
	return plugin.DurationLane(seconds)
}

func mlJobLengthLine(seconds *int32) string {
	label := "Short lane · up to 90m"
	switch plugin.DurationLane(seconds) {
	case "medium":
		label = "Medium lane · up to 4h"
	case "long":
		label = "Long lane · over 4h"
	}
	if seconds == nil || *seconds <= 0 {
		return "Length unknown · " + label
	}
	return format.Duration(float64(*seconds)) + " · " + label
}

func mlJobParkedLine(priority int32, status string) string {
	if priority < plugin.PriorityBackground {
		return ""
	}
	switch status {
	case "queued", "retry_wait", "waiting_model", "waiting_assets":
		return "Parked sweep work. It waits while archive catchup is off. Release this kind to run it."
	default:
		return ""
	}
}

func mlJobProgress(raw []byte) string {
	if len(raw) == 0 || string(raw) == "{}" || string(raw) == "null" {
		return ""
	}
	var p struct {
		Message string `json:"message"`
		Chunk   int    `json:"chunk"`
		Chunks  int    `json:"chunks"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return ""
	}
	if strings.TrimSpace(p.Message) != "" {
		return p.Message
	}
	if p.Chunks > 0 {
		return fmt.Sprintf("Chunk %d/%d", p.Chunk, p.Chunks)
	}
	return ""
}

func mlTranscribeProgress(raw []byte, failures int32) string {
	if len(raw) == 0 {
		return ""
	}
	var p struct {
		SlicesDone  int     `json:"slices_done"`
		SlicesTotal int     `json:"slices_total"`
		Percent     float64 `json:"percent"`
		Device      string  `json:"device"`
		RTF         float64 `json:"rtf"`
	}
	if json.Unmarshal(raw, &p) != nil || p.SlicesTotal <= 0 {
		return ""
	}
	line := fmt.Sprintf("Slices %d/%d · %.0f%%", p.SlicesDone, p.SlicesTotal, p.Percent)
	if p.Device != "" {
		line += " · " + p.Device
	}
	if p.RTF > 0 {
		line += fmt.Sprintf(" · %.1fx real time", p.RTF)
	}
	line += fmt.Sprintf(" · %d failures", failures)
	return line
}

func mlJobAttemptLine(attempts, _ int32, status, lastError string) string {
	if status == "queued" && mlJobLooksUnhealthy(status, attempts, lastError) {
		return fmt.Sprintf("Queued after a prior error · claimed %d times", attempts)
	}
	if status == "queued" && attempts > 1 {
		return fmt.Sprintf("Queue claims: %d", attempts)
	}
	if attempts > 0 {
		return fmt.Sprintf("Attempts: %d", attempts)
	}
	return ""
}

func mlJobAttemptLineForKind(kind string, attempts int32, status, lastError string) string {
	if kind == "transcribe" {
		if attempts > 0 {
			return fmt.Sprintf("Queue claims: %d", attempts)
		}
		return ""
	}
	return mlJobAttemptLine(attempts, 0, status, lastError)
}

func mlJobNotice(kind, status string, attempts int32, lastError string) mlCopy {
	copy := mlErrorCopy(lastError)
	if copy.Headline != "" {
		return copy
	}
	if status == "waiting_model" {
		if kind == "transcribe" {
			return mlCopy{Headline: "Waiting for the Whisper model or transcription runtime."}
		}
		return mlCopy{Headline: "Waiting for the local context model."}
	}
	if status == "waiting_assets" {
		return mlCopy{Headline: "Waiting for the video file to finish downloading."}
	}
	return mlCopy{}
}

func mlRuntimeHeadline(kind string) string {
	switch kind {
	case "transcribe":
		return "Transcription runtime"
	case "context_windows":
		return "Context model runtime"
	default:
		return mlKindLabel(kind) + " runtime"
	}
}

func mlHealthReason(h *db.MlRuntimeHealth) string {
	if h == nil {
		return ""
	}
	if reason := mlErrorCopy(h.LastError).Headline; reason != "" {
		if cooldown := mlHealthCooldown(h); cooldown != "" {
			return reason + " · " + cooldown
		}
		return reason
	}
	return mlHealthCooldown(h)
}

func mlHealthCooldown(h *db.MlRuntimeHealth) string {
	return ""
}

func mlErrorCopy(raw string) mlCopy {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return mlCopy{}
	}
	extracted := extractJSONError(raw)
	stripped := collapseSpace(stripJSONBlob(raw))
	haystack := strings.ToLower(raw + " " + extracted + " " + stripped)
	detail := extracted
	if detail == "" {
		detail = stripped
	}
	var headline string
	switch {
	case strings.Contains(haystack, "libcuda") || strings.Contains(haystack, "cuda_error") || strings.Contains(haystack, "needs a cuda"):
		headline = "Whisper needs a CUDA runtime that isn't available."
	case strings.Contains(haystack, "timed out waiting for llama-server") || strings.Contains(haystack, "no smaller context model"):
		headline = "The context model failed to start."
	case strings.Contains(haystack, "llama-server") || strings.Contains(haystack, "llama runner") || strings.Contains(haystack, "out of memory") || strings.Contains(haystack, "cuda oom"):
		headline = "The context model crashed, often from running out of GPU memory."
	case strings.Contains(haystack, "waiting_capacity"):
		headline = "Waiting for GPU capacity."
	case strings.Contains(haystack, "not installed") || strings.Contains(haystack, "no such file") || strings.Contains(haystack, "missing weight"):
		if strings.Contains(haystack, "whisper") {
			headline = "The Whisper model is not installed."
		} else if strings.Contains(haystack, "ollama") || strings.Contains(haystack, "tag") {
			headline = "The context model is not installed."
		} else {
			headline = "A required local model is not installed."
		}
	case strings.Contains(haystack, "connection refused") || strings.Contains(haystack, "unreachable"):
		headline = "The model process is still starting."
	case strings.Contains(haystack, "free vram is below"):
		headline = "Waiting for free GPU memory."
	case strings.Contains(haystack, "waiting_model"):
		headline = "Waiting for the model."
	case strings.Contains(haystack, "waiting_assets"):
		headline = "Waiting for the video file."
	case strings.Contains(haystack, "ollama unreachable") || strings.Contains(haystack, "inference runtime unavailable"):
		headline = "The local inference runtime is unavailable."
	default:
		headline = firstSentence(stripped, 160)
		if headline == "" {
			headline = firstSentence(extracted, 160)
		}
		if headline == "" {
			headline = "The job reported an error."
		}
	}
	detail = firstSentence(detail, 240)
	if strings.EqualFold(strings.TrimRight(detail, "."), strings.TrimRight(headline, ".")) {
		detail = ""
	}
	if looksLikeJSON(detail) {
		if extracted != "" && !looksLikeJSON(extracted) {
			detail = firstSentence(extracted, 240)
		} else {
			detail = ""
		}
	}
	return mlCopy{Headline: headline, Detail: detail}
}

func extractJSONError(raw string) string {
	for i := strings.Index(raw, "{"); i >= 0; {
		var payload map[string]any
		dec := json.NewDecoder(strings.NewReader(raw[i:]))
		if dec.Decode(&payload) == nil {
			for _, key := range []string{"error", "message", "msg"} {
				s, _ := payload[key].(string)
				if strings.TrimSpace(s) != "" {
					return strings.TrimSpace(s)
				}
			}
		}
		next := strings.Index(raw[i+1:], "{")
		if next < 0 {
			break
		}
		i += 1 + next
	}
	return ""
}

func stripJSONBlob(s string) string {
	out := s
	for {
		i := strings.Index(out, "{")
		j := strings.LastIndex(out, "}")
		if i < 0 || j <= i {
			break
		}
		out = strings.TrimSpace(out[:i] + " " + out[j+1:])
	}
	return strings.Trim(out, ": ")
}

func looksLikeJSON(s string) bool {
	s = strings.TrimSpace(s)
	return strings.HasPrefix(s, "{") || strings.HasPrefix(s, "[")
}

func firstSentence(s string, max int) string {
	s = collapseSpace(s)
	if s == "" {
		return ""
	}
	if idx := strings.IndexAny(s, "\n"); idx > 0 {
		s = strings.TrimSpace(s[:idx])
	}
	if max > 0 && len(s) > max {
		s = strings.TrimSpace(s[:max]) + "…"
	}
	return s
}

func collapseSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func mediaAssetActionLabel(scope, state, label string) string {
	if scope == "" {
		return label
	}
	if state == "Ready" {
		return "Rebuild " + strings.ToLower(label)
	}
	return "Generate " + strings.ToLower(label)
}

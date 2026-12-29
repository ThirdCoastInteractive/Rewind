package ingest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"thirdcoast.systems/rewind/internal/livedvr"
	"thirdcoast.systems/rewind/internal/masterguard"
	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

// moveVideoToPermanentStorage moves video files from spool to DOWNLOADS_DIR/{videoID}/
// Returns: videoPath, thumbnailPath, fileHash, fileSize, error.
// onPlaced runs once the file is in the archive and again if normalization
// changes its path, before the full-file hash. Playback does not wait on that hash.
func moveVideoToPermanentStorage(ctx context.Context, videoID, spoolDir string, onPlaced func(string) error) (*string, *string, *string, *int64, error) {
	return moveVideoToPermanentStorageWithComparer(ctx, videoID, spoolDir, candidateMayReplaceArchive, onPlaced)
}

type archiveComparer func(context.Context, string, string) (bool, error)

func moveVideoToPermanentStorageWithComparer(ctx context.Context, videoID, spoolDir string, compare archiveComparer, onPlaced func(string) error) (*string, *string, *string, *int64, error) {
	permanentDir := filepath.Join(downloadsDir(), videoID)
	if err := os.MkdirAll(permanentDir, 0755); err != nil {
		return nil, nil, nil, nil, fmt.Errorf("create permanent directory: %w", err)
	}

	// Find all files in spool directory
	files, err := filepath.Glob(filepath.Join(spoolDir, "*"))
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("glob spool files: %w", err)
	}
	// A closed recording can share its spool with an interrupted replay.
	// Leave downloader state there, including on metadata-only retries.
	files = slices.DeleteFunc(files, func(path string) bool {
		ext := strings.ToLower(filepath.Ext(path))
		return ext == ".part" || ext == ".ytdl" || strings.HasPrefix(ext, ".part-frag")
	})

	preferredVideoSrcPath := pickPreferredVideoPath(ctx, files)
	preferredImageSrcPath := pickPreferredImagePath(files)

	var videoPath *string
	var thumbnailPath *string
	var captureReceipt string
	var keptMaster bool

	// A DVR may be MPEG-TS even when yt-dlp named it .mp4. Never publish
	// that transport stream over a working, seekable master before remux.
	if preferredVideoSrcPath != "" {
		master := filepath.Join(permanentDir, videoID+".video.mp4")
		// A live playlist can be the only media, without an older MP4.
		jobDir := filepath.Clean(spoolDir)
		if filepath.Base(jobDir) == "recording" {
			jobDir = filepath.Dir(jobDir)
		}
		_, previewErr := os.Stat(filepath.Join(permanentDir, livedvr.Name(videoID, filepath.Base(jobDir))))
		handled, replaced, err := stageReplacementMaster(ctx, preferredVideoSrcPath, master, compare, previewErr == nil)
		if err != nil {
			return nil, nil, nil, nil, fmt.Errorf("prepare replacement master: %w", err)
		}
		if handled {
			videoPath = &master
			keptMaster = !replaced
		}
	}

	// Move each file to permanent storage
	for _, srcPath := range files {
		filename := filepath.Base(srcPath)
		ext := strings.ToLower(filepath.Ext(filename))
		if filename == "rewind-segment-capture.receipt" {
			// The receipt belongs to the candidate. Decide which master won
			// before replacing the published recovery record.
			captureReceipt = srcPath
			continue
		}

		isVideo := isVideoExt(ext)
		if isVideo && videoPath != nil && srcPath == preferredVideoSrcPath {
			continue // Already staged or retained by the replacement gate.
		}
		if isVideo && preferredVideoSrcPath != "" && srcPath != preferredVideoSrcPath {
			// Keep alternate source downloads in the spool for recovery.
			slog.Info("retaining alternate source video", "path", srcPath)
			continue
		}
		isImage := ext == ".jpg" || ext == ".jpeg" || ext == ".png" || ext == ".webp"
		if isImage && preferredImageSrcPath != "" && srcPath != preferredImageSrcPath {
			// Keep only one "source thumbnail" file from yt-dlp to avoid duplicating artwork.
			if err := os.Remove(srcPath); err != nil {
				slog.Warn("failed to remove extra image file", "path", srcPath, "error", err)
			}
			continue
		}

		destFilename := destFilenameForIngestAsset(videoID, filename)
		if strings.TrimSpace(destFilename) == "" {
			suffix := suffixFromFirstDot(filename)
			if suffix == "" {
				suffix = ext
			}
			destFilename = videoID + suffix
		}
		destPath := filepath.Join(permanentDir, destFilename)
		var unlockMaster func()
		if isVideo && destFilename == videoID+".video.mp4" {
			unlockMaster = masterguard.Lock(destPath)
			if _, statErr := os.Stat(destPath); statErr == nil {
				canReplace, probeErr := compare(ctx, destPath, srcPath)
				if probeErr != nil {
					// A current master whose duration cannot be established is
					// authoritative until a replacement can be verified.
					slog.Warn("keeping existing master; replacement comparison failed", "existing", destPath, "candidate", srcPath, "error", probeErr)
					canReplace = false
				}
				if !canReplace {
					keptMaster = true
					slog.Warn("keeping existing master; incoming capture is shorter or unverifiable", "existing", destPath, "candidate", srcPath)
					if videoPath == nil {
						videoPath = &destPath
					}
					unlockMaster()
					continue
				}
			} else if !os.IsNotExist(statErr) {
				unlockMaster()
				return nil, nil, nil, nil, fmt.Errorf("inspect existing master %s: %w", destPath, statErr)
			}
		}

		// Move file (rename is fastest)
		if err := os.Rename(srcPath, destPath); err != nil {
			// If rename fails (cross-device), copy and delete
			if err := copyFile(srcPath, destPath); err != nil {
				if unlockMaster != nil {
					unlockMaster()
				}
				return nil, nil, nil, nil, fmt.Errorf("move %s to %s: %w", srcPath, destPath, err)
			}
			_ = os.Remove(srcPath)
		}
		if unlockMaster != nil {
			unlockMaster()
		}

		// Track video and thumbnail paths
		if videoPath == nil && isVideo {
			videoPath = &destPath
		} else if thumbnailPath == nil && strings.Contains(strings.ToLower(destFilename), ".thumbnail") {
			thumbnailPath = &destPath
		}
	}

	// The file is in the archive. Publish it before faststart, remux, and the
	// SHA256 scan so a large upload can play while those finish.
	publishPlaced := func(path string) error {
		if onPlaced == nil || strings.TrimSpace(path) == "" {
			return nil
		}
		return onPlaced(path)
	}
	if videoPath != nil {
		if err := publishPlaced(*videoPath); err != nil {
			return nil, nil, nil, nil, fmt.Errorf("publish stored media: %w", err)
		}
	}

	// Normalize to a single browser-playable, faststart MP4. yt-dlp already remuxes
	// to mp4 in the common case, so this is usually just a faststart. When it fell
	// back to mkv (incompatible audio/subtitles) or this is a raw upload, the source
	// is converted in one pass — video copied unless legacy, audio transcoded to AAC
	// only when unplayable — and the verified-redundant source is removed.
	if videoPath != nil {
		before := *videoPath
		if normalized, err := ensureStreamableMP4(ctx, *videoPath); err != nil {
			slog.Warn("normalize to streamable mp4 failed (keeping original)", "path", *videoPath, "error", err)
		} else {
			videoPath = &normalized
			if normalized != before {
				// A rejected remux retains the original input beside the master.
				_, statErr := os.Stat(before)
				keptMaster = !os.IsNotExist(statErr)
				if err := publishPlaced(normalized); err != nil {
					return nil, nil, nil, nil, fmt.Errorf("publish stored media: %w", err)
				}
			}
		}
	}

	if captureReceipt != "" && !keptMaster {
		destPath := filepath.Join(permanentDir, videoID+".segment-capture.json")
		if err := moveOrCopyFile(captureReceipt, destPath); err != nil {
			return nil, nil, nil, nil, fmt.Errorf("move segment capture receipt: %w", err)
		}
	}
	_ = os.Remove(spoolDir) // Only remove an empty directory; retain rejected captures and receipts.

	// Compute SHA256 hash and size of video file if present
	var fileHash *string
	var fileSize *int64
	if videoPath != nil {
		if h, s, err := computeFileHashAndSize(*videoPath); err == nil {
			fileHash = &h
			fileSize = &s
		} else {
			slog.Warn("failed to compute file hash", "path", *videoPath, "error", err)
		}
	}

	if err := persistDirToBlob(ctx, videoID, permanentDir); err != nil {
		return nil, nil, nil, nil, fmt.Errorf("persist to blob: %w", err)
	}

	return videoPath, thumbnailPath, fileHash, fileSize, nil
}

// stageReplacementMaster remuxes non-streamable candidates beside the current
// master, so any failure leaves both the spool and the published file intact.
// Already streamable MP4s use the regular guarded rename/copy path.
func stageReplacementMaster(ctx context.Context, src, master string, compare archiveComparer, hasPreview bool) (handled, replaced bool, err error) {
	if _, err := os.Stat(master); os.IsNotExist(err) {
		if !hasPreview {
			return false, false, nil
		}
	} else if err != nil {
		return false, false, err
	}
	probe, err := ffmpeg.Probe(ctx, src)
	if err != nil {
		// The normal MP4 comparer rejects an unreadable candidate. Other
		// extensions would bypass that guard and publish an alternate path.
		if !hasPreview && strings.EqualFold(filepath.Ext(src), ".mp4") {
			return false, false, nil
		}
		return false, false, err
	}
	if strings.EqualFold(filepath.Ext(src), ".mp4") && ffmpeg.IsStreamableMP4(probe) && mp4HasFaststart(src) {
		return false, false, nil
	}
	if probe.VideoStreams == 0 || !(probe.Duration > 0) {
		return false, false, fmt.Errorf("replacement has no measurable video")
	}
	replaced, err = normalizeReplacementMaster(ctx, src, master, probe, compare)
	if replaced {
		_ = os.Remove(src)
	}
	return true, replaced, err
}

func normalizeReplacementMaster(ctx context.Context, src, master string, probe *ffmpeg.ProbeResult, compare archiveComparer) (bool, error) {
	// A native remux can finish on the archive drive while a Docker worker
	// is processing the same closed DVR. Accept only its atomic ready name
	// and apply the same stream, duration and replacement checks as below.
	if ready := stagedDVRMaster(src, master); ready != "" {
		out, err := ffmpeg.Probe(ctx, ready)
		if err == nil && out.Width == probe.Width && out.Height == probe.Height &&
			out.VideoCodec == probe.VideoCodec && out.AudioCodec == probe.AudioCodec &&
			math.Abs(out.Duration-probe.Duration) <= 1 && validReplacement(ready, out, probe) {
			slog.Info("using verified local DVR remux", "video", filepath.Base(master))
			return replaceVerifiedMaster(ctx, ready, master, compare)
		}
		slog.Warn("ignoring invalid DVR remux", "video", filepath.Base(master))
	}
	tmp, err := os.CreateTemp(filepath.Dir(master), ".replacement-*.tmp.mp4")
	if err != nil {
		return false, err
	}
	staged := tmp.Name()
	defer os.Remove(staged)
	if err := tmp.Close(); err != nil {
		return false, err
	}
	if err := ffmpeg.NormalizeToStreamableMP4(ctx, src, staged); err != nil {
		return false, err
	}
	out, err := ffmpeg.Probe(ctx, staged)
	if err != nil {
		return false, err
	}
	// A truncated remux might still exceed the shorter prefix. Check the
	// whole recording as well as the currently published duration.
	if !validReplacement(staged, out, probe) {
		return false, fmt.Errorf("incomplete replacement MP4 (%.2fs of %.2fs)", out.Duration, probe.Duration)
	}
	return replaceVerifiedMaster(ctx, staged, master, compare)
}

func validReplacement(path string, out, source *ffmpeg.ProbeResult) bool {
	return ffmpeg.IsStreamableMP4(out) && out.VideoStreams > 0 && out.AudioStreams >= source.AudioStreams &&
		out.Duration > 0 && out.Duration+1 >= source.Duration && mp4HasFaststart(path)
}

// The marker is derived locally, never from a path supplied by a receipt.
// Sample the beginning, middle and end of the completed source. This key
// only locates the remux. The canonical file still gets its full digest.
func stagedDVRMaster(src, master string) string {
	dir := filepath.Dir(src)
	if filepath.Base(dir) != "recording" {
		return ""
	}
	job := filepath.Base(filepath.Dir(dir))
	video := filepath.Base(filepath.Dir(master))
	preview, err := os.Lstat(filepath.Join(filepath.Dir(master), livedvr.Name(video, job)))
	if err != nil || !preview.Mode().IsRegular() || preview.Size() < 3<<20 {
		return ""
	}
	f, err := os.Open(src)
	if err != nil {
		return ""
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != preview.Size() {
		return ""
	}
	h := sha256.New()
	b := make([]byte, 1<<20)
	for _, offset := range []int64{0, info.Size() / 2, info.Size() - int64(len(b))} {
		if _, err := f.ReadAt(b, offset); err != nil {
			return ""
		}
		h.Write(b)
	}
	name := fmt.Sprintf(".dvr-%s-%d-%x.ready.mp4", job, info.Size(), h.Sum(nil))
	path := filepath.Join(filepath.Dir(master), name)
	if st, err := os.Lstat(path); err == nil && st.Mode().IsRegular() && st.Size() > 0 {
		return path
	}
	return ""
}

// candidateMayReplaceArchive only permits replacement when both files have
// readable durations and the incoming capture is at least as long as the
// published master. Unknown duration fails closed.
func candidateMayReplaceArchive(ctx context.Context, existingPath, candidatePath string) (bool, error) {
	probeDuration := func(path string) (float64, error) {
		probeCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		probe, err := ffmpeg.Probe(probeCtx, path)
		if err != nil {
			return 0, err
		}
		if probe == nil || probe.Duration <= 0 || math.IsNaN(probe.Duration) || math.IsInf(probe.Duration, 0) {
			return 0, fmt.Errorf("unknown media duration for %s", path)
		}
		return probe.Duration, nil
	}
	existing, err := probeDuration(existingPath)
	if err != nil {
		return false, fmt.Errorf("probe existing master: %w", err)
	}
	candidate, err := probeDuration(candidatePath)
	if err != nil {
		return false, fmt.Errorf("probe incoming capture: %w", err)
	}
	return archiveDurationAllowsReplacement(existing, candidate), nil
}

func archiveDurationAllowsReplacement(existing, candidate float64) bool {
	return existing > 0 && candidate > 0 && !math.IsNaN(existing) && !math.IsNaN(candidate) && !math.IsInf(existing, 0) && !math.IsInf(candidate, 0) && candidate >= existing
}

func destFilenameForIngestAsset(videoID string, srcFilename string) string {
	srcFilename = strings.TrimSpace(srcFilename)
	if srcFilename == "" {
		return ""
	}
	lower := strings.ToLower(srcFilename)

	// ytdlp metadata
	if strings.HasSuffix(lower, ".info.json") {
		return videoID + ".info.json"
	}

	// Captions/subtitles
	if strings.HasSuffix(lower, ".vtt") {
		lang := captions.LangFromFilename(srcFilename)
		return videoID + ".captions." + lang + ".vtt"
	}

	// Video file
	ext := strings.ToLower(filepath.Ext(srcFilename))
	if isVideoExt(ext) {
		return videoID + ".video" + ext
	}

	// Source thumbnail (downloaded artwork) - keep original extension
	if ext == ".jpg" || ext == ".jpeg" || ext == ".png" || ext == ".webp" {
		return videoID + ".src_thumbnail" + ext
	}

	return ""
}

func pickPreferredImagePath(paths []string) string {
	bestPath := ""
	var bestSize int64 = -1
	for _, p := range paths {
		ext := strings.ToLower(filepath.Ext(p))
		if ext != ".jpg" && ext != ".jpeg" && ext != ".png" && ext != ".webp" {
			continue
		}
		sz := int64(-1)
		if fi, err := os.Stat(p); err == nil {
			sz = fi.Size()
		}
		if bestPath == "" || sz > bestSize {
			bestPath = p
			bestSize = sz
		}
	}
	return bestPath
}

func moveOrCopyFile(srcPath, destPath string) error {
	if err := os.Rename(srcPath, destPath); err == nil {
		return nil
	}
	if err := copyFile(srcPath, destPath); err != nil {
		return err
	}
	_ = os.Remove(srcPath)
	return nil
}

func migrateVideoDirAssets(ctx context.Context, videoID string, videoPath string, thumbnailPath *string) (string, *string, error) {
	videoID = strings.TrimSpace(videoID)
	videoPath = strings.TrimSpace(videoPath)
	if videoID == "" || videoPath == "" {
		return videoPath, thumbnailPath, nil
	}
	dir := filepath.Dir(videoPath)
	files, err := filepath.Glob(filepath.Join(dir, "*"))
	if err != nil {
		return videoPath, thumbnailPath, nil
	}

	// VIDEO: rename the preferred (validated, readable) video to <uuid>.video.<ext>,
	// then normalize it to a streamable MP4.
	preferredVideo := pickPreferredVideoPath(ctx, files)
	if preferredVideo != "" {
		ext := strings.ToLower(filepath.Ext(preferredVideo))
		desired := filepath.Join(dir, videoID+".video"+ext)
		if filepath.Clean(preferredVideo) != filepath.Clean(desired) {
			if err := moveOrCopyFile(preferredVideo, desired); err != nil {
				return videoPath, thumbnailPath, err
			}
		}
		videoPath = desired

		// Prune other video containers ONLY when the kept video is a readable,
		// valid video. Never delete a container in favour of an unreadable one —
		// that was the cause of a real archive-deletion bug (a broken .mp4 stub
		// displacing the real .mkv).
		if isReadableVideoFile(ctx, videoPath) {
			for _, p := range files {
				if !isVideoExt(strings.ToLower(filepath.Ext(p))) {
					continue
				}
				if filepath.Clean(p) == filepath.Clean(videoPath) {
					continue
				}
				// Never prune derived assets — only source containers. The hover
				// preview (<uuid>.preview.mp4) is an .mp4 but not a source video.
				base := strings.ToLower(filepath.Base(p))
				if strings.HasPrefix(base, ".replacement-") || strings.HasSuffix(base, ".normalize.tmp.mp4") || base == "preview.mp4" || strings.Contains(base, ".preview.") {
					continue
				}
				if err := os.Remove(p); err == nil {
					slog.Info("pruned redundant video container", "video_id", videoID, "path", p)
				}
			}
		} else {
			slog.Warn("skip pruning extra video containers: preferred video is not readable",
				"video_id", videoID, "preferred", videoPath)
		}

		// Ensure the canonical video is a browser-playable, faststart MP4.
		if normalized, err := ensureStreamableMP4(ctx, videoPath); err != nil {
			slog.Warn("migrate: normalize to streamable mp4 failed (keeping original)", "path", videoPath, "error", err)
		} else {
			videoPath = normalized
		}
	}

	// INFO: rename any *.info.json to <uuid>.info.json
	for _, p := range files {
		lower := strings.ToLower(filepath.Base(p))
		if strings.HasSuffix(lower, ".info.json") {
			desired := filepath.Join(dir, videoID+".info.json")
			if filepath.Clean(p) != filepath.Clean(desired) {
				_ = moveOrCopyFile(p, desired)
			}
			break
		}
	}

	// CAPTIONS: rename *.vtt to <uuid>.captions.<lang>.vtt
	for _, p := range files {
		lower := strings.ToLower(filepath.Base(p))
		if !strings.HasSuffix(lower, ".vtt") {
			continue
		}
		if strings.HasPrefix(lower, strings.ToLower(videoID)+".captions.") {
			continue
		}
		if strings.HasSuffix(lower, ".src.vtt") {
			continue
		}
		lang := captions.LangFromFilename(p)
		desired := filepath.Join(dir, videoID+".captions."+lang+".vtt")
		if _, err := os.Stat(desired); err == nil {
			continue
		}
		_ = moveOrCopyFile(p, desired)
	}

	// SRC THUMBNAIL: keep the largest image as <uuid>.src_thumbnail.<ext>
	preferredImage := pickPreferredImagePath(files)
	if preferredImage != "" {
		ext := strings.ToLower(filepath.Ext(preferredImage))
		desired := filepath.Join(dir, videoID+".src_thumbnail"+ext)
		if filepath.Clean(preferredImage) != filepath.Clean(desired) {
			_ = moveOrCopyFile(preferredImage, desired)
		}
		for _, p := range files {
			e := strings.ToLower(filepath.Ext(p))
			isImage := e == ".jpg" || e == ".jpeg" || e == ".png" || e == ".webp"
			if !isImage {
				continue
			}
			base := strings.ToLower(filepath.Base(p))
			if strings.HasPrefix(base, strings.ToLower(videoID)+".thumbnail") {
				continue
			}
			if strings.HasPrefix(base, strings.ToLower(videoID)+".src_thumbnail") {
				continue
			}
			// Old ytdlp thumbnail filenames
			if filepath.Clean(p) != filepath.Clean(desired) {
				_ = os.Remove(p)
			}
		}
	}

	// PREVIEW: rename legacy preview.mp4 to <uuid>.preview.mp4
	oldPreview := filepath.Join(dir, "preview.mp4")
	newPreview := filepath.Join(dir, videoID+".preview.mp4")
	if _, err := os.Stat(oldPreview); err == nil {
		if _, err2 := os.Stat(newPreview); err2 != nil {
			_ = moveOrCopyFile(oldPreview, newPreview)
		}
	}

	// THUMBNAIL: rename legacy thumbnail.jpg (or DB thumb path) to <uuid>.thumbnail.jpg
	newThumb := filepath.Join(dir, videoID+".thumbnail.jpg")
	if _, err := os.Stat(newThumb); err == nil {
		thumbnailPath = &newThumb
		return videoPath, thumbnailPath, nil
	}
	if thumbnailPath != nil {
		p := strings.TrimSpace(*thumbnailPath)
		if p != "" {
			if _, err := os.Stat(p); err == nil {
				if filepath.Clean(p) != filepath.Clean(newThumb) {
					_ = moveOrCopyFile(p, newThumb)
				}
				thumbnailPath = &newThumb
				return videoPath, thumbnailPath, nil
			}
		}
	}
	oldThumb := filepath.Join(dir, "thumbnail.jpg")
	if _, err := os.Stat(oldThumb); err == nil {
		_ = moveOrCopyFile(oldThumb, newThumb)
		thumbnailPath = &newThumb
	}

	return videoPath, thumbnailPath, nil
}

func isCanonicalVideoDir(dir string, videoID string) bool {
	dir = filepath.Clean(strings.TrimSpace(dir))
	videoID = strings.TrimSpace(videoID)
	if dir == "" || videoID == "" {
		return false
	}
	if filepath.Clean(dir) == filepath.Clean(filepath.Join(downloadsDir(), videoID)) {
		return true
	}
	if filepath.Base(dir) != videoID {
		return false
	}
	parent := strings.ToLower(strings.TrimSpace(filepath.Base(filepath.Dir(dir))))
	return parent == "downloads" || parent == "download"
}

// migrateVideoAssetsToCanonicalDir moves assets from whatever directory videos.video_path points at
// into the canonical /downloads/<uuid>/ directory, then renames into uuid.<kind>.*.
func migrateVideoAssetsToCanonicalDir(ctx context.Context, videoID string, videoPath string, thumbnailPath *string) (string, *string, error) {
	videoID = strings.TrimSpace(videoID)
	videoPath = strings.TrimSpace(videoPath)
	if videoID == "" || videoPath == "" {
		return videoPath, thumbnailPath, nil
	}
	// A blob key or a path that is not on this disk must stay as written.
	// Inventing /downloads/<id>/<basename> replaces the only pointer to the master.
	if st, err := os.Stat(videoPath); err != nil || !st.Mode().IsRegular() {
		return videoPath, thumbnailPath, nil
	}

	oldDir := filepath.Dir(videoPath)
	if isCanonicalVideoDir(oldDir, videoID) {
		return migrateVideoDirAssets(ctx, videoID, videoPath, thumbnailPath)
	}

	newDir := filepath.Join(downloadsDir(), videoID)
	if err := os.MkdirAll(newDir, 0o755); err != nil {
		return videoPath, thumbnailPath, err
	}

	// Move all files in the old directory into the canonical directory.
	entries, err := filepath.Glob(filepath.Join(oldDir, "*"))
	if err == nil {
		for _, src := range entries {
			base := filepath.Base(src)
			dst := filepath.Join(newDir, base)
			if filepath.Clean(src) == filepath.Clean(dst) {
				continue
			}
			if _, err := os.Stat(dst); err == nil {
				// Destination already exists; drop the source to avoid duplicates.
				_ = os.Remove(src)
				continue
			}
			_ = moveOrCopyFile(src, dst)
		}
	}

	// Best-effort: remove old dir if empty.
	if leftovers, _ := filepath.Glob(filepath.Join(oldDir, "*")); len(leftovers) == 0 {
		_ = os.Remove(oldDir)
	}

	// Provide a "videoPath" inside the newDir so migrateVideoDirAssets scans the right directory.
	stub := filepath.Join(newDir, filepath.Base(videoPath))
	return migrateVideoDirAssets(ctx, videoID, stub, thumbnailPath)
}

func suffixFromFirstDot(filename string) string {
	// Convert youtube_abc123.en.vtt -> .en.vtt (so we can rename to <uuid>.en.vtt)
	// Convert youtube_abc123.info.json -> .info.json
	idx := strings.IndexByte(filename, '.')
	if idx < 0 {
		return ""
	}
	return filename[idx:]
}

// minValidVideoBytes is the smallest size we consider a plausibly-valid video
// container. Anything smaller is treated as a broken/truncated stub and ignored
// by preferred-video selection so it can never displace a real archive file.
const minValidVideoBytes = 1024

// pickPreferredVideoPath chooses the canonical video from a set of files. It
// prefers MP4 (browser-native) then other containers, and within a priority the
// largest file. Candidates are validated with ffprobe: a readable video always
// beats an unreadable/broken one regardless of extension, so a corrupt ".mp4"
// stub can never outrank a real ".mkv" (the cause of a real archive-deletion bug).
// Only if NO candidate is readable does it fall back to the size/extension pick,
// so a transiently-unprobeable file is still returned rather than dropped.
func pickPreferredVideoPath(ctx context.Context, paths []string) string {
	priorities := map[string]int{
		".mp4":  0,
		".webm": 1,
		".mkv":  2,
		".mov":  3,
		".avi":  4,
		".flv":  5,
		".wmv":  5,
		".mpg":  5,
		".mpeg": 5,
		".m4v":  1,
		".ts":   5,
		".mts":  5,
		".m2ts": 5,
		".vob":  5,
		".3gp":  5,
		".ogv":  5,
		".divx": 5,
		".asf":  5,
		".f4v":  5,
		".rm":   6,
		".rmvb": 6,
	}

	pick := func(requireReadable bool) string {
		bestPath := ""
		bestPri := int(^uint(0) >> 1) // max int
		var bestSize int64 = -1

		for _, p := range paths {
			base := strings.ToLower(filepath.Base(p))
			// Never treat previews as the canonical video.
			if base == "preview.mp4" || strings.Contains(base, ".preview.") || strings.HasSuffix(base, ".preview.mp4") {
				continue
			}

			ext := strings.ToLower(filepath.Ext(p))
			pri, ok := priorities[ext]
			if !ok {
				continue
			}

			sz := int64(-1)
			if fi, err := os.Stat(p); err == nil {
				sz = fi.Size()
			}

			// Skip obviously-broken/truncated outputs (e.g. a failed conversion
			// that left an empty ftyp+mdat stub).
			if sz >= 0 && sz < minValidVideoBytes {
				continue
			}

			if requireReadable && !isReadableVideoFile(ctx, p) {
				continue
			}

			if bestPath == "" || pri < bestPri || (pri == bestPri && sz > bestSize) {
				bestPath = p
				bestPri = pri
				bestSize = sz
			}
		}

		return bestPath
	}

	if p := pick(true); p != "" {
		return p
	}
	return pick(false)
}

func isVideoExt(ext string) bool {
	switch ext {
	case ".mp4", ".mkv", ".webm", ".avi", ".mov",
		".flv", ".wmv", ".mpg", ".mpeg", ".m4v",
		".ts", ".mts", ".m2ts", ".vob", ".3gp",
		".ogv", ".divx", ".asf", ".f4v", ".rm", ".rmvb":
		return true
	}
	return false
}

// computeFileHashAndSize computes SHA256 hash and file size
func computeFileHashAndSize(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return "", 0, err
	}

	h := sha256.New()
	// Avoid tens of thousands of tiny reads through Docker Desktop mounts.
	buf := make([]byte, min(info.Size()+1, 4<<20))
	if n, err := io.CopyBuffer(h, struct{ io.Reader }{f}, buf); err != nil {
		return "", 0, err
	} else if n != info.Size() {
		return "", 0, fmt.Errorf("file size changed during hash")
	}

	return hex.EncodeToString(h.Sum(nil)), info.Size(), nil
}

// copyFile copies a file from src to dst
func copyFile(src, dst string) error {
	sourceFile, err := os.Open(src)
	if err != nil {
		return err
	}
	defer sourceFile.Close()

	srcInfo, err := sourceFile.Stat()
	if err != nil {
		return err
	}
	return stageFileCopy(sourceFile, dst, srcInfo.Mode(), srcInfo.Size())
}

// stageFileCopy keeps a published master readable if a cross-volume copy
// fails or ingest is interrupted. Rename only a complete, closed sibling.
func stageFileCopy(src io.Reader, dst string, mode os.FileMode, size int64) error {
	staged, err := os.CreateTemp(filepath.Dir(dst), ".ingest-copy-*.tmp")
	if err != nil {
		return err
	}
	name := staged.Name()
	defer os.Remove(name)
	n, err := io.Copy(staged, src)
	if err == nil && n != size {
		err = fmt.Errorf("copied %d of %d bytes: %w", n, size, io.ErrUnexpectedEOF)
	}
	if err == nil {
		err = staged.Chmod(mode.Perm())
	}
	if err == nil {
		err = staged.Sync()
	}
	closeErr := staged.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(name, dst)
}

// isReadableVideoFile reports whether ffprobe can read the file and finds at
// least one video stream. Used to validate candidates before treating one as
// the canonical video (and before deleting any "redundant" sibling), so a
// broken/empty stub can never displace a real archive file.
func isReadableVideoFile(ctx context.Context, path string) bool {
	probeCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	probe, err := ffmpeg.Probe(probeCtx, path)
	if err != nil {
		return false
	}
	return probe.VideoStreams >= 1 && strings.TrimSpace(probe.VideoCodec) != ""
}

// verifyPlayableMP4 reports whether path is a non-trivial MP4 with a decodable
// video stream and browser-playable codecs. This is the gate that must pass
// before a normalized output is allowed to replace (and trigger deletion of)
// its source.
func verifyPlayableMP4(ctx context.Context, path string) bool {
	fi, err := os.Stat(path)
	if err != nil || fi.Size() < minValidVideoBytes {
		slog.Warn("normalized mp4 failed verification", "path", path, "error", err)
		return false
	}
	// A 60s probe of a multi-gigabyte file times out on a busy disk and used
	// to delete a finished remux. Large files get a longer probe.
	timeout := 60 * time.Second
	if fi.Size() > 1<<30 {
		timeout = 10 * time.Minute
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	probe, err := ffmpeg.Probe(probeCtx, path)
	if err != nil {
		slog.Warn("normalized mp4 failed verification", "path", path, "error", err, "timeout", timeout.String())
		return false
	}
	if probe.VideoStreams < 1 || strings.TrimSpace(probe.VideoCodec) == "" {
		slog.Warn("normalized mp4 failed verification", "path", path, "video_streams", probe.VideoStreams, "video_codec", probe.VideoCodec)
		return false
	}
	if ffmpeg.NeedsVideoTranscode(probe) || ffmpeg.NeedsAudioTranscode(probe) {
		slog.Warn("normalized mp4 failed verification", "path", path, "video_codec", probe.VideoCodec, "audio_codec", probe.AudioCodec)
		return false
	}
	return true
}

// ensureStreamableMP4 makes videoPath a browser-playable, faststart MP4 in place.
//
//   - An already-streamable .mp4 just gets faststart applied and is returned as-is.
//   - Otherwise it is normalized in one pass to <base>.mp4 (video copied unless the
//     codec is legacy/unplayable, audio transcoded to AAC only when unplayable,
//     subtitles dropped). The output is ffprobe-verified BEFORE the now-redundant
//     source is deleted, so a failed conversion can never destroy the original.
//
// Returns the path to the streamable video (the new .mp4 on success, the original
// on any failure).
func ensureStreamableMP4(ctx context.Context, videoPath string) (string, error) {
	return ensureStreamableMP4Pass(ctx, videoPath, 0)
}

func ensureStreamableMP4Pass(ctx context.Context, videoPath string, pass int) (string, error) {
	if strings.TrimSpace(videoPath) == "" {
		return videoPath, nil
	}
	if pass > 2 {
		return videoPath, fmt.Errorf("ensure streamable: normalize still in progress for %s", videoPath)
	}
	probe, err := ffmpeg.Probe(ctx, videoPath)
	if err != nil {
		return videoPath, fmt.Errorf("ensure streamable: probe %s: %w", videoPath, err)
	}

	ext := strings.ToLower(filepath.Ext(videoPath))
	if ext == ".mp4" && ffmpeg.IsStreamableMP4(probe) {
		if !mp4HasFaststart(videoPath) {
			unlockMaster := masterguard.Lock(videoPath)
			if err := ffmpeg.ApplyFaststart(ctx, videoPath); err != nil {
				slog.Warn("faststart failed (video still usable)", "path", videoPath, "error", err)
			} else {
				slog.Info("applied faststart to streamable mp4", "path", videoPath)
			}
			unlockMaster()
		}
		return videoPath, nil
	}

	mp4Path := strings.TrimSuffix(videoPath, filepath.Ext(videoPath)) + ".mp4"
	tmpPath := mp4Path + ".normalize.tmp.mp4"
	lockPath := mp4Path + ".normalize.lock"
	held, lockErr := acquireNormalizeLock(ctx, lockPath, tmpPath, 2*time.Minute, 2*time.Second)
	if lockErr != nil {
		return videoPath, fmt.Errorf("ensure streamable: lock %s: %w", videoPath, lockErr)
	}
	if !held {
		// The other remux finished. Probe once more instead of starting a second one.
		return ensureStreamableMP4Pass(ctx, videoPath, pass+1)
	}
	stopHeartbeat := heartbeatNormalizeLock(lockPath)
	defer func() {
		stopHeartbeat()
		_ = os.Remove(lockPath)
	}()
	_ = os.Remove(tmpPath)

	slog.Info("normalizing to streamable mp4",
		"src", videoPath, "video_codec", probe.VideoCodec, "audio_codec", probe.AudioCodec,
		"reencode_video", ffmpeg.NeedsVideoTranscode(probe), "transcode_audio", ffmpeg.NeedsAudioTranscode(probe))

	if err := ffmpeg.NormalizeToStreamableMP4(ctx, videoPath, tmpPath); err != nil {
		_ = os.Remove(tmpPath)
		return videoPath, fmt.Errorf("ensure streamable: normalize %s: %w", videoPath, err)
	}
	if !verifyPlayableMP4(ctx, tmpPath) {
		_ = os.Remove(tmpPath)
		return videoPath, fmt.Errorf("ensure streamable: normalized output failed verification: %s", tmpPath)
	}
	published, err := publishNormalizedCandidate(ctx, videoPath, tmpPath, mp4Path, candidateMayReplaceArchive)
	if err != nil {
		return videoPath, err
	}
	if !published {
		return mp4Path, nil
	}
	slog.Info("normalized to streamable mp4", "path", mp4Path)
	return mp4Path, nil
}

func publishNormalizedCandidate(ctx context.Context, sourcePath, candidatePath, masterPath string, compare archiveComparer) (bool, error) {
	published, err := replaceVerifiedMaster(ctx, candidatePath, masterPath, compare)
	if err != nil || !published {
		return published, err
	}
	if filepath.Clean(sourcePath) != filepath.Clean(masterPath) {
		if err := os.Remove(sourcePath); err != nil && !os.IsNotExist(err) {
			slog.Warn("failed to remove source after normalization", "path", sourcePath, "error", err)
		}
	}
	return true, nil
}

func replaceVerifiedMaster(ctx context.Context, candidatePath, masterPath string, compare archiveComparer) (bool, error) {
	unlockMaster := masterguard.Lock(masterPath)
	defer unlockMaster()
	if _, statErr := os.Stat(masterPath); statErr == nil {
		canReplace, compareErr := compare(ctx, masterPath, candidatePath)
		if compareErr != nil || !canReplace {
			_ = os.Remove(candidatePath)
			if compareErr != nil {
				slog.Warn("keeping existing master after failed duration comparison", "existing", masterPath, "candidate", candidatePath, "error", compareErr)
				return false, nil
			}
			slog.Warn("keeping existing master; normalized capture is shorter", "existing", masterPath, "candidate", candidatePath)
			return false, nil
		}
	} else if !os.IsNotExist(statErr) {
		_ = os.Remove(candidatePath)
		return false, fmt.Errorf("inspect existing master %s: %w", masterPath, statErr)
	}
	if runtime.GOOS == "windows" {
		if _, err := os.Stat(masterPath); err == nil {
			backupFile, err := os.CreateTemp(filepath.Dir(masterPath), ".master-replacing-*")
			if err != nil {
				return false, err
			}
			backupPath := backupFile.Name()
			if err := backupFile.Close(); err != nil {
				_ = os.Remove(backupPath)
				return false, err
			}
			_ = os.Remove(backupPath)
			if err := os.Rename(masterPath, backupPath); err != nil {
				return false, err
			}
			if err := os.Rename(candidatePath, masterPath); err != nil {
				_ = os.Rename(backupPath, masterPath)
				return false, err
			}
			_ = os.Remove(backupPath)
		} else if !os.IsNotExist(err) {
			return false, err
		} else if err := os.Rename(candidatePath, masterPath); err != nil {
			return false, fmt.Errorf("publish normalized master %s: %w", masterPath, err)
		}
	} else if err := os.Rename(candidatePath, masterPath); err != nil {
		return false, fmt.Errorf("publish normalized master %s: %w", masterPath, err)
	}
	return true, nil
}

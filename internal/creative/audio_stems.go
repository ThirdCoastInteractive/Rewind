package creative

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// Demucs is opt-in and local. Never let a project select a command, a model
// location, or an output path. Require a local repository to avoid downloads.
func demucsStems(ctx context.Context, s Service, w audioWindow, path string) (Result, error) {
	repo := os.Getenv("REWIND_DEMUCS_REPO")
	if !filepath.IsAbs(repo) {
		return Result{}, errors.New("set REWIND_DEMUCS_REPO to an installed local htdemucs model directory")
	}
	info, err := os.Stat(repo)
	if err != nil || !info.IsDir() {
		return Result{}, errors.New("local Demucs model directory unavailable")
	}
	binary, err := exec.LookPath("demucs")
	if err != nil {
		return Result{}, errors.New("install Demucs on the web worker to separate stems")
	}
	dir, err := os.MkdirTemp("", "creative-stems-*")
	if err != nil {
		return Result{}, err
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	source := filepath.Join(dir, "selection.wav")
	args := append([]string{"-v", "error", "-nostdin"}, audioInput(path, w.Start, w.Duration)...)
	args = append(args, "-map", "0:a:0", "-ar", "44100", "-ac", "2", "-t", audioSeconds(w.Duration), source)
	if err := exec.CommandContext(ctx, "ffmpeg", args...).Run(); err != nil {
		return Result{}, errors.New("unable to extract the selected audio")
	}
	cmd := exec.CommandContext(ctx, binary, "--repo", repo, "-n", "htdemucs", "--shifts", "0", "-o", dir, source)
	cmd.Dir = dir
	if err := cmd.Run(); err != nil {
		return Result{}, errors.New("local htdemucs separation failed. Check the model repository and available memory")
	}
	var stems []map[string]any
	for _, name := range []string{"vocals", "drums", "bass", "other"} {
		f, err := os.Open(filepath.Join(dir, "htdemucs", "selection", name+".wav"))
		if err != nil {
			return Result{}, errors.New("incomplete separation output")
		}
		blob, mime, err := s.StoreMedia(ctx, f, "audio/wav")
		f.Close()
		if err != nil {
			return Result{}, err
		}
		stems = append(stems, map[string]any{"name": name, "take_type": name, "source": w.Source, "start_us": w.Start, "duration_us": w.Duration, "model": "htdemucs", "blob": blob, "mime": mime})
	}
	return Result{Value: stems}, nil
}

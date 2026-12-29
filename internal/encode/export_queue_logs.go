package encode

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

const exportLogTailLines = 200
const exportLogLineBytes = 64 * 1024

var activeExportLogs sync.Map // map[string]*exportLogRing

type exportLogRing struct {
	mu             sync.Mutex
	lines          []string
	carry          []byte
	carryTruncated bool
}

func (r *exportLogRing) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.carry = append(r.carry, p...)
	for {
		i := bytes.IndexByte(r.carry, '\n')
		if i < 0 {
			break
		}
		line := r.carry[:i]
		truncated := r.carryTruncated
		if len(line) > exportLogLineBytes {
			line = line[len(line)-exportLogLineBytes:]
			truncated = true
		}
		value := strings.TrimRight(string(line), "\r")
		if truncated {
			value = "[line truncated] " + value
		}
		r.add(value)
		r.carry = r.carry[i+1:]
		r.carryTruncated = false
	}
	if len(r.carry) > exportLogLineBytes {
		r.carry = append([]byte(nil), r.carry[len(r.carry)-exportLogLineBytes:]...)
		r.carryTruncated = true
	}
	return len(p), nil
}

func (r *exportLogRing) add(line string) {
	r.lines = append(r.lines, line)
	if len(r.lines) > exportLogTailLines {
		copy(r.lines, r.lines[len(r.lines)-exportLogTailLines:])
		r.lines = r.lines[:exportLogTailLines]
	}
}

func (r *exportLogRing) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	lines := append([]string(nil), r.lines...)
	if len(r.carry) > 0 {
		value := string(r.carry)
		if r.carryTruncated {
			value = "[line truncated] " + value
		}
		lines = append(lines, value)
	}
	if len(lines) > exportLogTailLines {
		lines = lines[len(lines)-exportLogTailLines:]
	}
	return lines
}

// ExportLogTail returns the live stderr tail for an active export, capped at 200 lines.
func ExportLogTail(jobID string) []string {
	value, ok := activeExportLogs.Load(jobID)
	if !ok {
		return nil
	}
	return value.(*exportLogRing).snapshot()
}

// LatestExportLogPath finds the newest per-attempt log for a canonical UUID.
func LatestExportLogPath(exportsDir, jobID string) (string, error) {
	var id pgtype.UUID
	if err := id.Scan(jobID); err != nil || !id.Valid || uuidString(id) != jobID {
		return "", fmt.Errorf("invalid export job id")
	}
	paths, err := filepath.Glob(filepath.Join(exportsDir, "stitch", jobID+".attempt-*.log"))
	if err != nil {
		return "", err
	}
	if len(paths) == 0 {
		return "", os.ErrNotExist
	}
	sort.Strings(paths)
	return paths[len(paths)-1], nil
}

// ReadLatestExportLog reads the complete latest attempt log from disk.
func ReadLatestExportLog(exportsDir, jobID string) ([]byte, error) {
	path, err := LatestExportLogPath(exportsDir, jobID)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}

// ReadLatestExportLogTail reads at most limit trailing lines from the latest attempt log.
func ReadLatestExportLogTail(exportsDir, jobID string, limit int) ([]string, error) {
	if limit < 1 || limit > exportLogTailLines {
		return nil, fmt.Errorf("log tail limit must be 1..%d", exportLogTailLines)
	}
	path, err := LatestExportLogPath(exportsDir, jobID)
	if err != nil {
		return nil, err
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	const maxTailBytes = exportLogTailLines * exportLogLineBytes
	const chunkSize = 32 * 1024
	size := info.Size()
	offset := size
	var content []byte
	for offset > 0 && len(content) < maxTailBytes {
		n := int64(chunkSize)
		if n > offset {
			n = offset
		}
		if remaining := maxTailBytes - len(content); n > int64(remaining) {
			n = int64(remaining)
		}
		offset -= n
		chunk := make([]byte, n)
		read, readErr := file.ReadAt(chunk, offset)
		if readErr != nil && readErr != io.EOF {
			return nil, readErr
		}
		content = append(chunk[:read], content...)
		if offset > 0 && bytes.Count(content, []byte{'\n'}) > limit {
			break
		}
	}
	if offset > 0 {
		if newline := bytes.IndexByte(content, '\n'); newline >= 0 {
			content = content[newline+1:]
		} else if len(content) > exportLogLineBytes {
			content = content[len(content)-exportLogLineBytes:]
		}
	}
	lines := strings.Split(strings.TrimRight(string(content), "\r\n"), "\n")
	if len(lines) > limit {
		lines = lines[len(lines)-limit:]
	}
	for i := range lines {
		if len(lines[i]) > exportLogLineBytes {
			lines[i] = "[line truncated] " + lines[i][len(lines[i])-exportLogLineBytes:]
		}
	}
	return lines, nil
}

// beginExportAttemptLog opens the complete stderr log beside the export file.
func beginExportAttemptLog(exportsDir, jobID string) (*os.File, *exportLogRing, error) {
	dir := filepath.Join(exportsDir, "stitch")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, nil, err
	}
	path := filepath.Join(dir, fmt.Sprintf("%s.attempt-%d.log", jobID, time.Now().UnixNano()))
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, nil, err
	}
	return file, &exportLogRing{}, nil
}

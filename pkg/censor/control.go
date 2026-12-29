package censor

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"os/exec"
	"strconv"
)

// WriteToneControl writes a lossless control track: left is the source gain
// (negative unity outside the spans, zero inside), right is the replacement tone.
// Its timestamps are segment-local and match ToneFilter's millisecond boundaries.
func WriteToneControl(ctx context.Context, path string, spans []Span, duration, hz float64) error {
	if duration <= 0 || math.IsNaN(duration) || math.IsInf(duration, 0) {
		return fmt.Errorf("invalid censor control duration")
	}
	if hz < 200 || hz > 4000 || math.IsNaN(hz) {
		hz = 1000
	}
	spans = ForAudio(spans)
	cmd := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-y", "-f", "s16le", "-ar", "48000", "-ac", "2", "-i", "pipe:0", "-c:a", "flac", "-compression_level", "0", path)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	writeErr := writeToneControl(in, spans, duration, hz)
	closeErr := in.Close()
	waitErr := cmd.Wait()
	if writeErr != nil {
		return fmt.Errorf("write censor control: %w: %s", writeErr, stderr.String())
	}
	if closeErr != nil {
		return closeErr
	}
	if waitErr != nil {
		return fmt.Errorf("encode censor control: %w: %s", waitErr, stderr.String())
	}
	return nil
}

func writeToneControl(w io.Writer, spans []Span, duration, hz float64) error {
	const rate = 48000
	count := int64(math.Ceil(duration*rate)) + 2048 // cover quantized output edges
	buf := make([]byte, 4096*4)
	span := 0
	starts, ends := make([]int64, len(spans)), make([]int64, len(spans))
	for i, s := range spans {
		// Match the decimal formatting used by EnableExpr, including ties.
		start, _ := strconv.ParseFloat(fmt.Sprintf("%.3f", s.Start), 64)
		end, _ := strconv.ParseFloat(fmt.Sprintf("%.3f", s.End), 64)
		starts[i] = int64(math.Round(start*1000)) * 48
		ends[i] = int64(math.Round(end*1000)) * 48
	}
	for pos := int64(0); pos < count; {
		n := int64(4096)
		if count-pos < n {
			n = count - pos
		}
		for i := int64(0); i < n; i++ {
			sample := pos + i
			for span < len(spans) && sample > ends[span] {
				span++
			}
			active := span < len(spans) && sample >= starts[span]
			gain, tone := int16(-32768), int16(0)
			if active {
				gain = 0
				tone = int16(math.Round(32767 * 0.075 * math.Sin(2*math.Pi*hz*float64(sample)/rate)))
			}
			binary.LittleEndian.PutUint16(buf[i*4:], uint16(gain))
			binary.LittleEndian.PutUint16(buf[i*4+2:], uint16(tone))
		}
		if _, err := w.Write(buf[:n*4]); err != nil {
			return err
		}
		pos += n
	}
	return nil
}

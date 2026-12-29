package ffmpeg

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"go.opentelemetry.io/otel/attribute"

	"thirdcoast.systems/rewind/internal/observability"
)

// Process represents a running ffmpeg process with lifecycle management.
type Process struct {
	cmd      *exec.Cmd
	pid      int
	done     chan struct{}
	err      error
	stderr   bytes.Buffer
	progress chan<- Progress
}

type stderrWriterKey struct{}

// WithStderrLogWriter duplicates ffmpeg stderr to writer while retaining the
// process's complete stderr capture for error reporting.
func WithStderrLogWriter(ctx context.Context, writer io.Writer) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if writer == nil {
		return ctx
	}
	return context.WithValue(ctx, stderrWriterKey{}, writer)
}

func stderrLogWriter(ctx context.Context) io.Writer {
	if ctx == nil {
		return nil
	}
	writer, _ := ctx.Value(stderrWriterKey{}).(io.Writer)
	return writer
}

// PID returns the process ID, or 0 if not started.
func (p *Process) PID() int {
	return p.pid
}

// Wait blocks until the process completes and returns any error.
func (p *Process) Wait() error {
	<-p.done
	return p.err
}

// Kill stops the process and any children it spawned.
func (p *Process) Kill() error {
	if p.cmd == nil || p.cmd.Process == nil {
		return nil
	}
	err := killProcessTree(p.cmd)
	if errors.Is(err, os.ErrProcessDone) {
		return nil
	}
	return err
}

// armProcessTree isolates cmd and kills that tree when its context is canceled.
// CommandContext's default Cancel stops only the direct process.
func armProcessTree(cmd *exec.Cmd) {
	configureProcessTree(cmd)
	cmd.Cancel = func() error {
		return killProcessTree(cmd)
	}
}

// Signal sends a signal to the process.
func (p *Process) Signal(sig os.Signal) error {
	if p.cmd == nil || p.cmd.Process == nil {
		return nil
	}
	return p.cmd.Process.Signal(sig)
}

// Done returns a channel that closes when the process exits.
func (p *Process) Done() <-chan struct{} {
	return p.done
}

// Stderr returns the captured stderr output (available after Wait).
func (p *Process) Stderr() string {
	return p.stderr.String()
}

// Start starts an ffmpeg process and returns a Process handle for lifecycle management.
// The caller is responsible for calling Wait() or Kill() to clean up.
func Start(ctx context.Context, args []string, progress chan<- Progress) (*Process, error) {
	return StartWithPath(ctx, "ffmpeg", args, progress)
}

// StartWithPath starts the selected ffmpeg executable and returns a Process handle.
func StartWithPath(ctx context.Context, executable string, args []string, progress chan<- Progress) (*Process, error) {
	args = prepareArgs(ctx, args)
	ctx, end := observability.Start(ctx, "ffmpeg",
		attribute.String("ffmpeg.op", ffmpegOp(args)),
		attribute.Int("ffmpeg.inputs", countInputs(args)),
	)
	release, err := acquireHostShare(ctx)
	if err != nil {
		end(err)
		return nil, err
	}

	args, removeGraphs, err := fileBackedGraphs(args)
	if err != nil {
		release()
		end(err)
		return nil, err
	}
	cmd := exec.CommandContext(ctx, executable, args...)
	armProcessTree(cmd)

	p := &Process{
		cmd:      cmd,
		done:     make(chan struct{}),
		progress: progress,
	}

	if writer := stderrLogWriter(ctx); writer != nil {
		cmd.Stderr = io.MultiWriter(&p.stderr, writer)
	} else {
		cmd.Stderr = &p.stderr
	}

	finish := func() {
		end(p.err)
	}
	fail := func(err error) (*Process, error) {
		removeGraphs()
		release()
		end(err)
		return nil, err
	}

	if progress != nil {
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			return fail(fmt.Errorf("ffmpeg: failed to create stdout pipe: %w", err))
		}

		if err := cmd.Start(); err != nil {
			return fail(fmt.Errorf("ffmpeg: failed to start: %w", err))
		}

		p.pid = cmd.Process.Pid

		// Parse progress in background
		go func() {
			defer finish()
			defer close(p.done)
			defer removeGraphs()
			defer release()

			// Read progress
			scanner := bufio.NewScanner(stdout)
			ParseProgressOutput(scanner, progress)

			// Wait for process to exit
			p.err = cmd.Wait()
			if p.err != nil {
				p.err = &Error{
					Args:   args,
					Stderr: p.stderr.String(),
					Err:    p.err,
				}
			}
			close(progress)
		}()
	} else {
		if err := cmd.Start(); err != nil {
			return fail(fmt.Errorf("ffmpeg: failed to start: %w", err))
		}

		p.pid = cmd.Process.Pid

		// Wait in background
		go func() {
			defer finish()
			defer close(p.done)
			defer removeGraphs()
			defer release()
			p.err = cmd.Wait()
			if p.err != nil {
				p.err = &Error{
					Args:   args,
					Stderr: p.stderr.String(),
					Err:    p.err,
				}
			}
		}()
	}

	return p, nil
}

// ffmpegOp is a short label for the command. It never includes paths or graphs.
func ffmpegOp(args []string) string {
	for i, arg := range args {
		switch arg {
		case "-filter_complex", "-lavfi", "-vf", "-af":
			return "filter"
		case "-f":
			if i+1 < len(args) {
				format := args[i+1]
				if format != "" && len(format) <= 16 && !strings.ContainsAny(format, "/\\ ") {
					return format
				}
			}
		}
	}
	if n := len(args); n > 0 {
		ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(args[n-1]), "."))
		if ext != "" && len(ext) <= 4 && !strings.Contains(args[n-1], "://") {
			return ext
		}
	}
	return "run"
}

// run executes ffmpeg and waits for completion.
// This is the simple "fire and wait" path.
func run(ctx context.Context, args []string, progress chan<- Progress) error {
	args, progress, owned := bindProgress(ctx, args, progress)
	proc, err := Start(ctx, args, progress)
	if err != nil {
		if owned {
			close(progress)
		}
		return err
	}
	return proc.Wait()
}

// RunResult contains the outcome of an ffmpeg invocation, including captured stderr.
type RunResult struct {
	// Logs contains the full ffmpeg stderr output (codec info, encoding stats, warnings, etc.).
	// Available regardless of success or failure.
	Logs string
	// Err is non-nil when ffmpeg exited with a non-zero status.
	Err error
}

// runCapture executes ffmpeg, waits for completion, and returns stderr output.
func runCapture(ctx context.Context, args []string) RunResult {
	args, progress, owned := bindProgress(ctx, args, nil)
	proc, err := Start(ctx, args, progress)
	if err != nil {
		if owned {
			close(progress)
		}
		return RunResult{Err: err}
	}
	waitErr := proc.Wait()
	return RunResult{
		Logs: proc.Stderr(),
		Err:  waitErr,
	}
}

// Error represents an ffmpeg execution error with context.
type Error struct {
	Args   []string
	Stderr string
	Err    error
}

// Error implements error.
func (e *Error) Error() string {
	// Extract just the last few lines of stderr for the error message
	lines := strings.Split(strings.TrimSpace(e.Stderr), "\n")
	var lastLines string
	if len(lines) > 3 {
		lastLines = strings.Join(lines[len(lines)-3:], "\n")
	} else {
		lastLines = strings.Join(lines, "\n")
	}

	if lastLines != "" {
		return fmt.Sprintf("ffmpeg: %v: %s", e.Err, lastLines)
	}
	return fmt.Sprintf("ffmpeg: %v", e.Err)
}

// Unwrap returns the underlying error.
func (e *Error) Unwrap() error {
	return e.Err
}

// FullStderr returns the complete stderr output.
func (e *Error) FullStderr() string {
	return e.Stderr
}

// Command returns the command that was executed.
func (e *Error) Command() string {
	return "ffmpeg " + strings.Join(e.Args, " ")
}

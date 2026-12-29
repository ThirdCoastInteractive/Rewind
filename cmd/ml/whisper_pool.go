package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"thirdcoast.systems/rewind/cmd/ml/internal/mlcore"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/pkg/archive"
)

const (
	whisperPoolDefaultMax       = 2
	whisperPoolDefaultPercent   = 70
	whisperPoolDefaultReserveMB = 4096
	captionSliceMin             = 60
	captionSliceMax             = 1200
	captionSliceCUDA            = 900
	captionSliceCPU             = 300
	whisperPoolPortBase         = 8171
	whisperServerReadyWait      = 5 * time.Minute
)

// errWhisperPoolDown means no persistent server can take the slice.
// The caller returns the error. An HTTP error from a live server is not
// this error: that request was handled and must not be retried as success.
var errWhisperPoolDown = fmt.Errorf("%w: whisper pool is down", mlcore.ErrWaitingModel)

// whisperRunStats is filled when a slice finishes. The caller keeps the pointer.
type whisperRunStats struct {
	Device string
	RTF    float64
}

type whisperProc struct {
	url     string
	port    int
	cmd     *exec.Cmd
	exited  chan struct{}
	started time.Time
	busy    bool
	ready   bool
	drain   bool
	dead    bool
}

type whisperPoolState struct {
	mu         sync.Mutex
	waiters    []chan struct{}
	procs      []*whisperProc
	supervisor bool
	booting    bool
	measuredMB int
	freeMB     int
	freeAt     time.Time
	reserveMB  int
	loggedMiss bool
}

var (
	whisperPool  = newWhisperPool()
	readFreeVRAM = freeVRAMMB
	poolWake     = make(chan struct{}, 1)
)

func newWhisperPool() *whisperPoolState {
	return &whisperPoolState{reserveMB: whisperPoolDefaultReserveMB}
}

// whisperPoolTarget is the number of persistent servers to keep.
// usableMB = min(free*percent/100, free-reserve) - attributedMB.
// With attributedMB 0, target = min(maxPool, floor(usable/measured)).
// A positive poolSize replaces the auto target and still cannot exceed
// maxPool or the instances usableMB can hold. workstationBusy caps at 1.
// freeMB must include VRAM this pool already holds. attributedMB is that
// weight: it is removed from usable, then the servers it represents are
// counted again so a running pool is not shrunk by its own footprint.
// Other models stay out of freeMB and are not added back.
func whisperPoolTarget(freeMB, reserveMB, percent, measuredMB, maxPool int, poolSize string, workstationBusy bool) int {
	return whisperPoolTargetAttributed(freeMB, reserveMB, percent, measuredMB, maxPool, poolSize, workstationBusy, 0)
}

func whisperPoolTargetAttributed(freeMB, reserveMB, percent, measuredMB, maxPool int, poolSize string, workstationBusy bool, attributedMB int) int {
	if measuredMB <= 0 || maxPool <= 0 {
		return 0
	}
	if percent < 0 {
		percent = 0
	}
	if attributedMB < 0 {
		attributedMB = 0
	}
	usable := freeMB * percent / 100
	if room := freeMB - reserveMB; room < usable {
		usable = room
	}
	usable -= attributedMB
	held := 0
	if attributedMB > 0 {
		held = attributedMB / measuredMB
	}
	total := held
	if usable >= 0 {
		total += usable / measuredMB
	} else {
		over := -usable
		drop := (over + measuredMB - 1) / measuredMB
		total -= drop
	}
	if total < 0 {
		total = 0
	}
	hold := total
	if hold > maxPool {
		hold = maxPool
	}
	target := hold
	if n, ok := explicitPoolSize(poolSize); ok {
		target = n
		if target > maxPool {
			target = maxPool
		}
		if target > hold {
			target = hold
		}
	}
	if workstationBusy && target > 1 {
		target = 1
	}
	return target
}

func explicitPoolSize(raw string) (int, bool) {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" || s == "auto" || s == "<nil>" {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		f, ferr := strconv.ParseFloat(s, 64)
		if ferr != nil || f <= 0 {
			return 0, false
		}
		n = int(f)
		if n <= 0 {
			return 0, false
		}
	}
	return n, true
}

func whisperHeadroomMB(freeMB, reserveMB int) int {
	h := freeMB - reserveMB
	if h < 0 {
		return 0
	}
	return h
}

// captionSliceSeconds is transcription.slice_seconds, clamped to 60..1200.
// An empty setting is 900 on cuda and 300 on cpu. A positive setting wins
// on either device. Anything other than cuda uses the cpu default.
func captionSliceSeconds(ctx context.Context, device string) float64 {
	n := transcriptionSliceSetting(ctx)
	if n > 0 {
		if n < captionSliceMin {
			n = captionSliceMin
		}
		if n > captionSliceMax {
			n = captionSliceMax
		}
		return float64(n)
	}
	if whisperGPUDevice(device) {
		return captionSliceCUDA
	}
	return captionSliceCPU
}

func whisperGPUDevice(device string) bool {
	return strings.EqualFold(strings.TrimSpace(device), "cuda")
}

func transcriptionSliceSetting(ctx context.Context) int {
	return settingIntZero(runtimecfg.Value(ctx, "transcription.slice_seconds"))
}

func settingIntZero(v any) int {
	if v == nil {
		return 0
	}
	switch t := v.(type) {
	case int:
		return t
	case int32:
		return int(t)
	case int64:
		return int(t)
	case float64:
		return int(t)
	case float32:
		return int(t)
	case json.Number:
		i, err := t.Int64()
		if err != nil {
			f, ferr := t.Float64()
			if ferr != nil {
				return 0
			}
			return int(f)
		}
		return int(i)
	case string:
		s := strings.TrimSpace(t)
		if s == "" || s == "<nil>" {
			return 0
		}
		n, err := strconv.Atoi(s)
		if err != nil {
			f, ferr := strconv.ParseFloat(s, 64)
			if ferr != nil {
				return 0
			}
			return int(f)
		}
		return n
	default:
		return 0
	}
}

type whisperPoolSettings struct {
	PoolSize string
	Percent  int
	Reserve  int
	MaxPool  int
	Busy     bool
	Device   string
}

func loadWhisperPoolSettings(ctx context.Context) whisperPoolSettings {
	percent := settingIntDefault(ctx, "gpu.max_use_percent", whisperPoolDefaultPercent)
	if percent < 0 {
		percent = 0
	}
	reserve := settingIntDefault(ctx, "gpu.reserve_mb", whisperPoolDefaultReserveMB)
	if reserve < 0 {
		reserve = 0
	}
	maxPool := settingIntDefault(ctx, "whisper.max_pool", whisperPoolDefaultMax)
	if maxPool <= 0 {
		maxPool = whisperPoolDefaultMax
	}
	return whisperPoolSettings{
		PoolSize: settingString(ctx, "whisper.pool_size", "auto"),
		Percent:  percent,
		Reserve:  reserve,
		MaxPool:  maxPool,
		Busy:     settingBool(ctx, "whisper.workstation_busy"),
		Device:   strings.TrimSpace(runtimecfg.Env(ctx, "WHISPER_DEVICE")),
	}
}

func whisperThreads(ctx context.Context) int {
	if n := settingIntZero(runtimecfg.Value(ctx, "whisper.threads")); n > 0 {
		return n
	}
	n := runtime.NumCPU() - 2
	if n < 1 {
		return 1
	}
	return n
}

func whisperServerHelp(ctx context.Context) string {
	bin := envOr("WHISPER_SERVER", "whisper-server")
	path, err := exec.LookPath(bin)
	if err != nil {
		return ""
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, path, "--help")
	cmd.Env = whisperLibraryEnv()
	out, _ := cmd.CombinedOutput()
	return string(out)
}

func whisperServerArgs(model string, port int, cfg whisperConfig, help string) []string {
	threads := cfg.Threads
	if threads <= 0 {
		threads = whisperThreads(nil)
	}
	// Persistent GPU servers do inference on CUDA; cap default CPU threads so
	// multiple whisper-server instances do not oversubscribe host cores.
	if whisperGPUDevice(cfg.Device) && threads > 4 {
		threads = 4
	}
	args := []string{"-m", model, "--host", "127.0.0.1", "--port", strconv.Itoa(port)}
	if whisperHelpHasFlag(help, "-t") {
		args = append(args, "-t", strconv.Itoa(threads))
	}
	if cfg.Language != "" && !strings.EqualFold(cfg.Language, "auto") {
		args = append(args, "-l", cfg.Language)
	}
	if cfg.Translate {
		args = append(args, "-tr")
	}
	if cfg.DTWModel != "" && whisperHelpHasFlag(help, "-dtw") && !slices.Contains(strings.Fields(cfg.ServerArgs), "-dtw") {
		args = append(args, "-dtw", cfg.DTWModel)
	}
	fields := strings.Fields(cfg.ServerArgs)
	for i := 0; i < len(fields); i++ {
		flag := fields[i]
		if !strings.HasPrefix(flag, "-") || !whisperHelpHasFlag(help, flag) || slices.Contains(args, flag) {
			continue
		}
		args = append(args, flag)
		if i+1 < len(fields) && !strings.HasPrefix(fields[i+1], "-") {
			i++
			args = append(args, fields[i])
		}
	}
	return args
}

func whisperHelpHasFlag(help, flag string) bool {
	for _, token := range strings.Fields(help) {
		if strings.Trim(token, ",:;()[]") == flag {
			return true
		}
	}
	return false
}

func settingString(ctx context.Context, key, def string) string {
	v := runtimecfg.Value(ctx, key)
	if v == nil {
		return def
	}
	switch t := v.(type) {
	case string:
		s := strings.TrimSpace(t)
		if s == "" || s == "<nil>" {
			return def
		}
		return s
	case json.Number:
		return t.String()
	case float64:
		if t == float64(int64(t)) {
			return strconv.FormatInt(int64(t), 10)
		}
		return strconv.FormatFloat(t, 'f', -1, 64)
	case int:
		return strconv.Itoa(t)
	case int64:
		return strconv.FormatInt(t, 10)
	default:
		s := strings.TrimSpace(fmt.Sprint(v))
		if s == "" || s == "<nil>" {
			return def
		}
		return s
	}
}

func settingIntDefault(ctx context.Context, key string, def int) int {
	if runtimecfg.Value(ctx, key) == nil {
		return def
	}
	return settingIntZero(runtimecfg.Value(ctx, key))
}

func settingBool(ctx context.Context, key string) bool {
	v := runtimecfg.Value(ctx, key)
	switch t := v.(type) {
	case bool:
		return t
	case string:
		b, err := strconv.ParseBool(strings.TrimSpace(t))
		return err == nil && b
	default:
		return false
	}
}

func startWhisperPool(ctx context.Context) {
	device := runtimecfg.Env(ctx, "WHISPER_DEVICE")
	slog.Info("whisper pool boot decision", "device", device, "source", runtimecfg.EnvSource(ctx, "WHISPER_DEVICE"))
	if whisperGPUDevice(device) {
		whisperPool.beginBoot()
	}
	go superviseWhisperPool(ctx)
}

func stopWhisperPool() {
	whisperPool.stopAll()
}

func (p *whisperPoolState) beginBoot() {
	p.mu.Lock()
	p.supervisor = true
	p.booting = true
	p.mu.Unlock()
}

func superviseWhisperPool(ctx context.Context) {
	whisperPool.noteSupervisor()
	whisperPool.reconcile(ctx)
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			whisperPool.stopAll()
			return
		case <-tick.C:
			whisperPool.reconcile(ctx)
		case <-poolWake:
			whisperPool.reconcile(ctx)
		}
	}
}

func pokeWhisperPool() {
	select {
	case poolWake <- struct{}{}:
	default:
	}
}

func (p *whisperPoolState) noteSupervisor() {
	p.mu.Lock()
	p.supervisor = true
	p.mu.Unlock()
}

func (p *whisperPoolState) reconcile(ctx context.Context) {
	defer p.finishBoot()
	if ctx.Err() != nil {
		return
	}
	settings := loadWhisperPoolSettings(ctx)
	p.mu.Lock()
	p.reserveMB = settings.Reserve
	p.mu.Unlock()
	if !whisperGPUDevice(settings.Device) {
		p.mu.Lock()
		p.booting = false
		p.shrinkToLocked(0)
		p.wakeAllLocked()
		p.mu.Unlock()
		return
	}
	p.mu.Lock()
	p.booting = true
	p.supervisor = true
	p.mu.Unlock()
	if !p.ensureMeasured(ctx) {
		return
	}
	free, ok := readFreeVRAM(ctx)
	if !ok {
		slog.Warn("whisper pool free VRAM probe failed")
		return
	}
	p.rememberFree(free, settings.Reserve)
	p.mu.Lock()
	measured := p.measuredMB
	attr := p.attributedLocked()
	running := p.liveCountLocked()
	p.mu.Unlock()
	target := whisperPoolTargetAttributed(free+attr, settings.Reserve, settings.Percent, measured, settings.MaxPool, settings.PoolSize, settings.Busy, attr)
	slog.Info("whisper pool",
		"target", target,
		"running", running,
		"measured_mb", measured,
		"free_mb", free,
		"headroom_mb", whisperHeadroomMB(free, settings.Reserve),
		"attributed_mb", attr,
	)
	if target > running {
		for i := running; i < target; i++ {
			if err := p.startServer(ctx); err != nil {
				slog.Warn("whisper pool start", "error", err)
				break
			}
		}
		return
	}
	if target < running {
		p.mu.Lock()
		p.shrinkToLocked(target)
		p.wakeAllLocked()
		p.mu.Unlock()
	}
}

func (p *whisperPoolState) ensureMeasured(ctx context.Context) bool {
	p.mu.Lock()
	if p.measuredMB > 0 {
		p.mu.Unlock()
		return true
	}
	p.mu.Unlock()
	before, okBefore := readFreeVRAM(ctx)
	if p.liveCount() == 0 {
		if err := p.startServer(ctx); err != nil {
			slog.Warn("whisper pool start", "error", err)
			return false
		}
	}
	after, okAfter := readFreeVRAM(ctx)
	if okBefore && okAfter && after >= before {
		// The load can show up a moment after /health.
		time.Sleep(time.Second)
		if again, ok := readFreeVRAM(ctx); ok {
			after, okAfter = again, true
		}
	}
	measured := before - after
	if !okBefore || !okAfter || measured <= 0 {
		slog.Warn("whisper pool instance measurement failed", "ok_before", okBefore, "ok_after", okAfter, "measured_mb", measured)
		return false
	}
	slog.Info("whisper pool measured instance", "measured_mb", measured)
	p.mu.Lock()
	if p.measuredMB == 0 {
		p.measuredMB = measured
	}
	p.mu.Unlock()
	return true
}

func (p *whisperPoolState) finishBoot() {
	p.mu.Lock()
	// Boot wait ends with the pass. A ready server is taken from the idle list.
	p.booting = false
	p.wakeAllLocked()
	p.mu.Unlock()
}

func (p *whisperPoolState) rememberFree(free, reserve int) {
	p.mu.Lock()
	p.freeMB = free
	p.freeAt = time.Now()
	if reserve >= 0 {
		p.reserveMB = reserve
	}
	p.mu.Unlock()
}

func (p *whisperPoolState) startServer(ctx context.Context) error {
	bin := envOr("WHISPER_SERVER", "whisper-server")
	path, err := exec.LookPath(bin)
	if err != nil {
		p.mu.Lock()
		logMiss := !p.loggedMiss
		p.loggedMiss = true
		p.mu.Unlock()
		if logMiss {
			slog.Warn("whisper-server not on PATH; transcribe will use whisper-cli", "cmd", bin, "error", err)
		}
		return err
	}
	cfg := loadWhisperConfig(ctx)
	if err := validateWhisperDTWFlags(cfg); err != nil {
		return err
	}
	modelPath, err := requireWhisperModel(cfg)
	if err != nil {
		return err
	}
	port := p.nextPort()
	if port == 0 {
		return fmt.Errorf("whisper pool: no free port")
	}
	args := whisperServerArgs(modelPath, port, cfg, whisperServerHelp(ctx))
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = whisperLibraryEnv()
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	pr := &whisperProc{
		url:     "http://127.0.0.1:" + strconv.Itoa(port),
		port:    port,
		cmd:     cmd,
		exited:  make(chan struct{}),
		started: time.Now(),
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go p.waitProc(pr)
	p.mu.Lock()
	p.procs = append(p.procs, pr)
	p.mu.Unlock()
	if err := waitWhisperReady(ctx, pr); err != nil {
		p.retire(pr)
		return err
	}
	p.mu.Lock()
	if pr.dead {
		p.wakeAllLocked()
		p.mu.Unlock()
		return fmt.Errorf("whisper-server exited before the model was ready")
	}
	pr.ready = true
	p.wakeAllLocked()
	p.mu.Unlock()
	slog.Info("whisper server ready", "url", pr.url, "model", modelPath, "device", runtimecfg.Env(ctx, "WHISPER_DEVICE"))
	return nil
}

func (p *whisperPoolState) waitProc(pr *whisperProc) {
	err := pr.cmd.Wait()
	p.mu.Lock()
	select {
	case <-pr.exited:
	default:
		close(pr.exited)
	}
	wasReady := pr.ready
	lived := time.Since(pr.started)
	pr.ready = false
	pr.dead = true
	p.wakeAllLocked()
	p.mu.Unlock()
	if err != nil && wasReady && lived > 10*time.Second {
		slog.Warn("whisper server exited", "url", pr.url, "error", err)
		pokeWhisperPool()
	}
}

func waitWhisperReady(ctx context.Context, pr *whisperProc) error {
	client := &http.Client{Timeout: 2 * time.Second}
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	deadline := time.NewTimer(whisperServerReadyWait)
	defer deadline.Stop()
	for {
		if whisperHealthOK(client, pr.url) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-pr.exited:
			return fmt.Errorf("whisper-server exited before the model was ready")
		case <-deadline.C:
			return fmt.Errorf("whisper-server did not become ready")
		case <-tick.C:
		}
	}
}

func whisperHealthOK(client *http.Client, base string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+"/health", nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
	return resp.StatusCode >= 200 && resp.StatusCode < 300
}

func (p *whisperPoolState) nextPort() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	used := map[int]bool{}
	for _, pr := range p.procs {
		if pr != nil && !pr.dead {
			used[pr.port] = true
		}
	}
	base := whisperPoolBasePort()
	for port := base; port < base+64 && port < 65535; port++ {
		if !used[port] {
			return port
		}
	}
	return 0
}

func whisperPoolBasePort() int {
	n, err := strconv.Atoi(strings.TrimSpace(os.Getenv("WHISPER_SERVER_PORT")))
	if err != nil || n <= 0 || n >= 65535 {
		return whisperPoolPortBase
	}
	return n
}

func (p *whisperPoolState) available() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.readyCountLocked() > 0 || p.booting
}

func whisperPoolServing() bool {
	return whisperPool.readyCount() > 0
}

func (p *whisperPoolState) readyCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.readyCountLocked()
}

func (p *whisperPoolState) readyCountLocked() int {
	n := 0
	for _, pr := range p.procs {
		if pr != nil && pr.ready && !pr.dead {
			n++
		}
	}
	return n
}

func (p *whisperPoolState) liveCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.liveCountLocked()
}

func (p *whisperPoolState) liveCountLocked() int {
	n := 0
	for _, pr := range p.procs {
		if pr != nil && !pr.dead {
			n++
		}
	}
	return n
}

func (p *whisperPoolState) attributedLocked() int {
	if p.measuredMB <= 0 {
		return 0
	}
	return p.liveCountLocked() * p.measuredMB
}

// infer posts the slice WAV to one idle server.
// The semaphore size is the number of live servers: acquire waits while
// every non-draining server is busy, and does not hand out a draining one.
func (p *whisperPoolState) infer(ctx context.Context, wavPath string, cfg whisperConfig) (string, error) {
	var last error
	for tries := 0; tries < whisperPoolDefaultMax+1; tries++ {
		pr, err := p.acquire(ctx)
		if err != nil {
			if last != nil {
				return "", fmt.Errorf("%w: %v", errWhisperPoolDown, last)
			}
			return "", err
		}
		output, err := postWhisperInference(ctx, pr.url, wavPath, cfg)
		p.release(pr)
		if err == nil {
			return output, nil
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if !whisperTransportError(err) {
			return "", err
		}
		p.retire(pr)
		last = err
	}
	if last == nil {
		last = errWhisperPoolDown
	}
	return "", fmt.Errorf("%w: %v", errWhisperPoolDown, last)
}

func (p *whisperPoolState) acquire(ctx context.Context) (*whisperProc, error) {
	p.mu.Lock()
	for {
		if err := ctx.Err(); err != nil {
			p.mu.Unlock()
			return nil, err
		}
		if pr := p.takeIdleLocked(); pr != nil {
			p.mu.Unlock()
			return pr, nil
		}
		if !p.booting && p.idleWaitLocked() == 0 {
			p.mu.Unlock()
			return nil, errWhisperPoolDown
		}
		ch := make(chan struct{})
		p.waiters = append(p.waiters, ch)
		p.mu.Unlock()
		select {
		case <-ctx.Done():
			p.mu.Lock()
			p.removeWaiterLocked(ch)
			p.mu.Unlock()
			return nil, ctx.Err()
		case <-ch:
			p.mu.Lock()
		}
	}
}

// idleWaitLocked is servers that can still accept this process's work,
// including ones whose current request has not returned.
func (p *whisperPoolState) idleWaitLocked() int {
	n := 0
	for _, pr := range p.procs {
		if pr != nil && pr.ready && !pr.dead && !pr.drain {
			n++
		}
	}
	return n
}

func (p *whisperPoolState) takeIdleLocked() *whisperProc {
	for _, pr := range p.procs {
		if pr != nil && pr.ready && !pr.dead && !pr.busy && !pr.drain {
			pr.busy = true
			return pr
		}
	}
	return nil
}

func (p *whisperPoolState) release(pr *whisperProc) {
	if pr == nil {
		return
	}
	p.mu.Lock()
	pr.busy = false
	var cmd *exec.Cmd
	if pr.drain || pr.dead {
		cmd = pr.cmd
		pr.ready = false
		pr.dead = true
	}
	p.wakeAllLocked()
	p.mu.Unlock()
	if cmd != nil {
		killProcess(cmd)
	}
}

func (p *whisperPoolState) retire(pr *whisperProc) {
	if pr == nil {
		return
	}
	p.mu.Lock()
	pr.ready = false
	pr.dead = true
	pr.drain = true
	cmd := pr.cmd
	p.wakeAllLocked()
	p.mu.Unlock()
	killProcess(cmd)
}

func (p *whisperPoolState) shrinkToLocked(target int) {
	if target < 0 {
		target = 0
	}
	live := make([]*whisperProc, 0, len(p.procs))
	for _, pr := range p.procs {
		if pr != nil && !pr.dead {
			live = append(live, pr)
		}
	}
	if len(live) <= target {
		for _, pr := range live {
			pr.drain = false
		}
		return
	}
	excess := len(live) - target
	for _, pr := range live {
		if excess == 0 {
			break
		}
		if !pr.busy {
			pr.ready = false
			pr.dead = true
			pr.drain = true
			killProcess(pr.cmd)
			excess--
		}
	}
	for _, pr := range live {
		if pr.dead {
			continue
		}
		if excess == 0 {
			pr.drain = false
			continue
		}
		pr.drain = true
		excess--
	}
}

func (p *whisperPoolState) stopAll() {
	p.mu.Lock()
	p.supervisor = false
	p.booting = false
	for _, pr := range p.procs {
		if pr == nil || pr.dead {
			continue
		}
		pr.ready = false
		pr.dead = true
		pr.drain = true
		killProcess(pr.cmd)
	}
	p.wakeAllLocked()
	p.mu.Unlock()
}

func killProcess(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
}

func (p *whisperPoolState) wakeAllLocked() {
	for _, ch := range p.waiters {
		close(ch)
	}
	p.waiters = nil
}

func (p *whisperPoolState) removeWaiterLocked(ch chan struct{}) {
	for i, w := range p.waiters {
		if w == ch {
			p.waiters = append(p.waiters[:i], p.waiters[i+1:]...)
			return
		}
	}
}

func postWhisperInference(ctx context.Context, baseURL, wavPath string, cfg whisperConfig) (string, error) {
	f, err := os.Open(wavPath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	part, err := w.CreateFormFile("file", "slice.wav")
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(part, f); err != nil {
		return "", err
	}
	if err := w.WriteField("response_format", "verbose_json"); err != nil {
		return "", err
	}
	if cfg.ResetTextContext {
		if err := w.WriteField("no_context", "true"); err != nil {
			return "", err
		}
		if err := w.WriteField("max_context", "0"); err != nil {
			return "", err
		}
	}
	if cfg.Language != "" {
		lang := cfg.Language
		if strings.EqualFold(lang, "auto") {
			lang = "auto"
		}
		if err := w.WriteField("language", lang); err != nil {
			return "", err
		}
	}
	translate := "false"
	if cfg.Translate {
		translate = "true"
	}
	if err := w.WriteField("translate", translate); err != nil {
		return "", err
	}
	if cfg.Prompt != "" {
		if err := w.WriteField("prompt", cfg.Prompt); err != nil {
			return "", err
		}
	}
	if err := w.Close(); err != nil {
		return "", err
	}
	endpoint := strings.TrimRight(baseURL, "/") + "/inference"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &buf)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode == http.StatusServiceUnavailable {
		return "", fmt.Errorf("%w: whisper-server HTTP %d", errWhisperPoolDown, resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(body))
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return "", fmt.Errorf("whisper-server HTTP %d: %s", resp.StatusCode, msg)
	}
	vtt := string(body)
	if strings.TrimSpace(vtt) == "" {
		return "", fmt.Errorf("whisper-server returned an empty transcript")
	}
	return vtt, nil
}

func whisperTransportError(err error) bool {
	if err == nil || errors.Is(err, errWhisperPoolDown) {
		return errors.Is(err, errWhisperPoolDown)
	}
	var urlErr *url.Error
	return errors.As(err, &urlErr)
}

type whisperPoolSnap struct {
	Running    int
	MeasuredMB int
	FreeMB     int
	ReserveMB  int
}

func (p *whisperPoolState) snapshot() whisperPoolSnap {
	p.mu.Lock()
	defer p.mu.Unlock()
	return whisperPoolSnap{
		Running:    p.readyCountLocked(),
		MeasuredMB: p.measuredMB,
		FreeMB:     p.freeMB,
		ReserveMB:  p.reserveMB,
	}
}

func whisperRuntimeDetail() string {
	snap := whisperPool.snapshot()
	reserve := snap.ReserveMB
	if reserve <= 0 {
		reserve = settingIntDefault(context.Background(), "gpu.reserve_mb", whisperPoolDefaultReserveMB)
		if reserve < 0 {
			reserve = whisperPoolDefaultReserveMB
		}
	}
	free := snap.FreeMB
	if whisperPool.freeStale() {
		if n, ok := readFreeVRAM(context.Background()); ok {
			whisperPool.rememberFree(n, reserve)
			free = n
		}
	}
	inUse := 0
	if snap.MeasuredMB > 0 {
		inUse = snap.Running * snap.MeasuredMB
	}
	return fmt.Sprintf("pool=%d measured_mb=%d free_mb=%d headroom_mb=%d vram_in_use_mb=%d",
		snap.Running, snap.MeasuredMB, free, whisperHeadroomMB(free, reserve), inUse)
}

func (p *whisperPoolState) freeStale() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.freeAt.IsZero() || time.Since(p.freeAt) > 15*time.Second
}

func annotateWhisperHealth(view *archive.RuntimeHealthView) {
	if view == nil || len(view.Runtimes) == 0 {
		return
	}
	detail := whisperRuntimeDetail()
	if detail == "" {
		return
	}
	cp := make([]archive.RuntimeView, len(view.Runtimes))
	copy(cp, view.Runtimes)
	view.Runtimes = cp
	for i := range cp {
		if cp[i].Name == "whisper" && cp[i].Status == "up" {
			cp[i].LastError = detail
		}
	}
}

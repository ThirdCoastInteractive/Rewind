package content

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/exportq"
)

// exportsStreamHeartbeat keeps the SSE connection open. It does not read the queue.
const exportsStreamHeartbeat = 20 * time.Second

// exportsNotifyDebounce coalesces stitch_jobs bursts. A tab rebuilds at most once per window.
const exportsNotifyDebounce = 250 * time.Millisecond

// errExportsStreamClosed is a client disconnect after the response is committed.
var errExportsStreamClosed = errors.New("exports stream closed")

// streamExportsLive reads the queue once on connect. Later reads wait for wake,
// coalesced by exportsNotifyDebounce. heartbeat never reads the queue.
func streamExportsLive(ctx context.Context, wake <-chan struct{}, heartbeat <-chan time.Time, snapshot func() error, beat func() error) error {
	if ctx.Err() != nil {
		return nil
	}
	if err := snapshot(); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	var (
		timer  *time.Timer
		timerC <-chan time.Time
	)
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	arm := func() {
		if timerC != nil {
			return
		}
		if timer == nil {
			timer = time.NewTimer(exportsNotifyDebounce)
		} else {
			timer.Reset(exportsNotifyDebounce)
		}
		timerC = timer.C
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-wake:
			if ctx.Err() != nil {
				return nil
			}
			arm()
		case <-timerC:
			timerC = nil
			if ctx.Err() != nil {
				return nil
			}
			if err := snapshot(); err != nil {
				if ctx.Err() != nil {
					return nil
				}
				return err
			}
		case <-heartbeat:
			if ctx.Err() != nil {
				return nil
			}
			if beat == nil {
				continue
			}
			if err := beat(); err != nil {
				if ctx.Err() != nil {
					return nil
				}
				return err
			}
		}
	}
}

// exportsLivePatchState is the last page the stream told the browser about.
type exportsLivePatchState struct {
	signals      exportsSignals
	haveBaseline bool
	readFailed   bool
	prevWorker   string
	prevTotals   string
	prevCursors  string
	prevEvent    int64
	prevCounts   map[string]int64
}

// exportsAwaitingShell is the first read for a document that has not painted jobs yet.
func exportsAwaitingShell(st *exportsLivePatchState) bool {
	return st != nil && !st.haveBaseline && len(st.signals.RenderedState) == 0 && len(st.signals.RenderedOrder) == 0
}

// applyExportsLivePatch diffs one live read against the rendered page.
// A job that left its section is removed and appended under the new status.
// Section order, worker chrome, and counters update only when those values change.
func applyExportsLivePatch(sse *datastar.ServerSentEventGenerator, st *exportsLivePatchState, view templates.ExportsQueueView, live exportq.LiveSnapshot, recent []exportq.Event, patchRecent bool) error {
	if st == nil {
		return nil
	}
	if exportsAwaitingShell(st) {
		return applyExportsShellPatch(sse, st, view, live, recent, patchRecent)
	}
	view.Result = exportq.ListResult{Jobs: live.Jobs, Totals: live.Totals}
	view.Queue = exportsLiveWorker(live)

	if live.Cursors != nil {
		view.ProcessingCursor = live.Cursors["processing"]
		view.QueuedCursor = live.Cursors["queued"]
		view.DoneCursor = live.Cursors["ready"]
		view.FailedCursor = live.Cursors["error"]
		view.CancelledCursor = live.Cursors["cancelled"]
	}
	signals := st.signals
	nextHashes := make(map[string]string, len(live.Jobs))
	nextStatuses := make(map[string]string, len(live.Jobs))
	nextOrders := map[string][]string{"processing": {}, "queued": {}, "ready": {}, "error": {}, "cancelled": {}}
	for _, job := range live.Jobs {
		if _, ok := nextOrders[job.Status]; ok {
			nextOrders[job.Status] = append(nextOrders[job.Status], job.ID)
		}
	}
	ordersChanged := map[string]bool{}
	for status, ids := range nextOrders {
		var prev []string
		if signals.RenderedOrder != nil {
			prev = signals.RenderedOrder[status]
		}
		if !exportsSameIDs(ids, prev) {
			ordersChanged[status] = true
		}
	}
	domChanged := false
	for _, job := range live.Jobs {
		oldHash, oldStatus, known := exportsRendered(signals, job.ID)
		upload := view.Uploads[job.ID]
		replaced := exportsSectionReplaced(job.Status, oldStatus, known, ordersChanged)
		if exportsUnchanged(job, upload, oldHash, oldStatus, known) && !replaced {
			nextHashes[job.ID] = exportsNextHash(job, upload, oldHash, known)
			nextStatuses[job.ID] = job.Status
			continue
		}
		nextHashes[job.ID] = exportsProgressUploadKey(job, upload)
		nextStatuses[job.ID] = job.Status
		if known && oldStatus != "" && oldStatus != job.Status {
			if err := sse.PatchElementTempl(templates.ExportsRemoveJob(job.ID), datastar.WithSelectorID("job-"+job.ID), datastar.WithModeRemove()); err != nil {
				return err
			}
			domChanged = true
		}
		if replaced {
			continue
		}
		domChanged = true
		if !exportsSectionMounted(view, job.Status) {
			continue
		}
		if known && oldStatus != job.Status {
			if err := sse.PatchElementTempl(templates.ExportsJobItem(job, upload), datastar.WithSelectorID(exportsSectionID(job.Status)), datastar.WithModeAppend()); err != nil {
				return err
			}
		} else if !known {
			if err := sse.PatchElementTempl(templates.ExportsJobItem(job, upload), datastar.WithSelectorID(exportsSectionID(job.Status)), datastar.WithModeAppend()); err != nil {
				return err
			}
		} else if err := sse.PatchElementTempl(templates.ExportsJobItem(job, upload), datastar.WithSelectorID("job-"+job.ID)); err != nil {
			return err
		}
	}
	if signals.RenderedState != nil {
		for id := range signals.RenderedState {
			if _, ok := nextHashes[id]; ok {
				continue
			}
			if err := sse.PatchElementTempl(templates.ExportsRemoveJob(id), datastar.WithSelectorID("job-"+id), datastar.WithModeRemove()); err != nil {
				return err
			}
			domChanged = true
		}
	}
	rows := templates.ExportsQueueView{Result: view.Result, Uploads: view.Uploads}
	if ordersChanged["processing"] {
		if err := sse.PatchElementTempl(templates.ExportsProcessingRows(rows), datastar.WithSelectorID("exports-processing")); err != nil {
			return err
		}
	}
	if ordersChanged["queued"] {
		if err := sse.PatchElementTempl(templates.ExportsQueueRows(rows), datastar.WithSelectorID("exports-queued")); err != nil {
			return err
		}
	}
	if ordersChanged["ready"] && exportsSectionMounted(view, "ready") {
		if err := sse.PatchElementTempl(templates.ExportsDoneRows(rows), datastar.WithSelectorID("exports-done")); err != nil {
			return err
		}
	}
	if (ordersChanged["error"] || ordersChanged["cancelled"]) && exportsSectionMounted(view, "error") {
		if err := sse.PatchElementTempl(templates.ExportsFailedRows(rows), datastar.WithSelectorID("exports-failed")); err != nil {
			return err
		}
	}
	workerFP := exportsWorkerFingerprint(view.Queue)
	totalsFP := exportsJSON(live.Totals)
	cursorsFP := exportsJSON(live.Cursors)
	workerDirty := st.haveBaseline && workerFP != st.prevWorker
	if !st.haveBaseline {
		for _, job := range live.Processing {
			oldHash, oldStatus, known := exportsRendered(signals, job.ID)
			if known && !exportsUnchanged(job, view.Uploads[job.ID], oldHash, oldStatus, true) {
				workerDirty = true
				break
			}
		}
	}
	totalsDirty := st.haveBaseline && (totalsFP != st.prevTotals || cursorsFP != st.prevCursors)
	if !st.haveBaseline {
		for status, ids := range nextOrders {
			var prev []string
			if signals.RenderedOrder != nil {
				prev = signals.RenderedOrder[status]
			}
			if !exportsSameIDs(ids, prev) {
				totalsDirty = true
				break
			}
		}
	}
	if domChanged {
		encodedSignals, _ := json.Marshal(map[string]any{"exportsRenderedState": nextHashes, "exportsRenderedStatuses": nextStatuses, "exportsRenderedOrder": nextOrders})
		if err := sse.PatchSignals(encodedSignals); err != nil {
			return err
		}
	}
	counts := exportsLiveCounters(view.Lane, live.Totals, len(live.Processing))
	if st.haveBaseline || totalsDirty {
		patches := counts
		if st.haveBaseline {
			patches = exportsCounterPatches(st.prevCounts, counts)
		}
		for id, n := range patches {
			if err := sse.PatchElementTempl(templates.ExportsCounter(id, n), datastar.WithSelectorID(id)); err != nil {
				return err
			}
		}
	}
	if totalsDirty {
		for _, status := range []string{"processing", "queued", "ready", "error", "cancelled"} {
			if !exportsSectionMounted(view, status) {
				continue
			}
			if err := sse.PatchElementTempl(templates.ExportsPagination(view, status, exportsCursorForStatus(view, status)), datastar.WithSelectorID("exports-pagination-"+status)); err != nil {
				return err
			}
		}
	}
	if workerDirty && view.Board != "history" {
		if err := sse.PatchElementTempl(templates.ExportsWorkerStatus(view.Queue), datastar.WithSelectorID("exports-worker-status")); err != nil {
			return err
		}
		if err := sse.PatchElementTempl(templates.ExportsWorkerToggle(view.Queue.Paused), datastar.WithSelectorID("exports-worker-toggle")); err != nil {
			return err
		}
		if err := sse.PatchElementTempl(templates.ExportsConcurrencyValue(view.Queue.Concurrency), datastar.WithSelectorID("exports-concurrency-value")); err != nil {
			return err
		}
		if view.Lane == "frames" {
			if err := sse.PatchElementTempl(templates.ExportsFrameStatus(view.Queue), datastar.WithSelectorID("exports-frame-status")); err != nil {
				return err
			}
		}
	}
	if patchRecent && view.Board == "history" {
		if err := sse.PatchElementTempl(templates.ExportsRecentActions(recent), datastar.WithSelectorID("exports-recent-actions")); err != nil {
			return err
		}
	}
	st.signals.RenderedState = nextHashes
	st.signals.RenderedStatuses = nextStatuses
	st.signals.RenderedOrder = nextOrders
	st.prevWorker, st.prevTotals, st.prevCursors, st.prevEvent = workerFP, totalsFP, cursorsFP, live.MaxEventID
	st.prevCounts = counts
	st.haveBaseline = true
	return nil
}

// applyExportsShellPatch paints each queue region onto the empty document.
// A later tick diffs against the signals this patch stores.
func applyExportsShellPatch(sse *datastar.ServerSentEventGenerator, st *exportsLivePatchState, view templates.ExportsQueueView, live exportq.LiveSnapshot, recent []exportq.Event, patchRecent bool) error {
	view.Result = exportq.ListResult{Jobs: live.Jobs, Totals: live.Totals}
	view.Queue = exportsLiveWorker(live)

	if live.Cursors != nil {
		view.ProcessingCursor = live.Cursors["processing"]
		view.QueuedCursor = live.Cursors["queued"]
		view.DoneCursor = live.Cursors["ready"]
		view.FailedCursor = live.Cursors["error"]
		view.CancelledCursor = live.Cursors["cancelled"]
	}
	if err := sse.PatchElementTempl(templates.ExportsError(""), datastar.WithSelectorID("exports-errors")); err != nil {
		return err
	}
	if exportsSectionMounted(view, "processing") {
		if err := sse.PatchElementTempl(templates.ExportsProcessingFragment(view), datastar.WithSelectorID("exports-processing"), datastar.WithModeReplace()); err != nil {
			return err
		}
		if err := sse.PatchElementTempl(templates.ExportsQueuedFragment(view), datastar.WithSelectorID("exports-queued"), datastar.WithModeReplace()); err != nil {
			return err
		}
	}
	if exportsSectionMounted(view, "ready") {
		if err := sse.PatchElementTempl(templates.ExportsDoneFragment(view), datastar.WithSelectorID("exports-done"), datastar.WithModeReplace()); err != nil {
			return err
		}
	}
	if exportsSectionMounted(view, "error") {
		if err := sse.PatchElementTempl(templates.ExportsFailedFragment(view), datastar.WithSelectorID("exports-failed"), datastar.WithModeReplace()); err != nil {
			return err
		}
	}
	for _, status := range []string{"processing", "queued", "ready", "error", "cancelled"} {
		if !exportsSectionMounted(view, status) {
			continue
		}
		if err := sse.PatchElementTempl(templates.ExportsPagination(view, status, exportsCursorForStatus(view, status)), datastar.WithSelectorID("exports-pagination-"+status), datastar.WithModeReplace()); err != nil {
			return err
		}
	}
	if view.Board == "history" {
		if patchRecent {
			if err := sse.PatchElementTempl(templates.ExportsRecentActions(recent), datastar.WithSelectorID("exports-recent-actions"), datastar.WithModeReplace()); err != nil {
				return err
			}
		}
		nextHashes := make(map[string]string, len(live.Jobs))
		nextStatuses := make(map[string]string, len(live.Jobs))
		nextOrders := map[string][]string{"processing": {}, "queued": {}, "ready": {}, "error": {}, "cancelled": {}}
		for _, job := range live.Jobs {
			upload := view.Uploads[job.ID]
			nextHashes[job.ID] = exportsProgressUploadKey(job, upload)
			nextStatuses[job.ID] = job.Status
			if _, ok := nextOrders[job.Status]; ok {
				nextOrders[job.Status] = append(nextOrders[job.Status], job.ID)
			}
		}
		encodedSignals, _ := json.Marshal(map[string]any{"exportsRenderedState": nextHashes, "exportsRenderedStatuses": nextStatuses, "exportsRenderedOrder": nextOrders})
		if err := sse.PatchSignals(encodedSignals); err != nil {
			return err
		}
		st.signals.RenderedState = nextHashes
		st.signals.RenderedStatuses = nextStatuses
		st.signals.RenderedOrder = nextOrders
		st.haveBaseline = true
		return nil
	}
	if err := sse.PatchElementTempl(templates.ExportsWorkerStatus(view.Queue), datastar.WithSelectorID("exports-worker-status"), datastar.WithModeReplace()); err != nil {
		return err
	}
	if err := sse.PatchElementTempl(templates.ExportsWorkerToggle(view.Queue.Paused), datastar.WithSelectorID("exports-worker-toggle"), datastar.WithModeReplace()); err != nil {
		return err
	}
	if err := sse.PatchElementTempl(templates.ExportsConcurrencyValue(view.Queue.Concurrency), datastar.WithSelectorID("exports-concurrency-value"), datastar.WithModeReplace()); err != nil {
		return err
	}
	if view.Lane == "frames" {
		if err := sse.PatchElementTempl(templates.ExportsFrameStatus(view.Queue), datastar.WithSelectorID("exports-frame-status"), datastar.WithModeReplace()); err != nil {
			return err
		}
	}
	nextHashes := make(map[string]string, len(live.Jobs))
	nextStatuses := make(map[string]string, len(live.Jobs))
	nextOrders := map[string][]string{"processing": {}, "queued": {}, "ready": {}, "error": {}, "cancelled": {}}
	for _, job := range live.Jobs {
		upload := view.Uploads[job.ID]
		nextHashes[job.ID] = exportsProgressUploadKey(job, upload)
		nextStatuses[job.ID] = job.Status
		if _, ok := nextOrders[job.Status]; ok {
			nextOrders[job.Status] = append(nextOrders[job.Status], job.ID)
		}
	}
	encodedSignals, _ := json.Marshal(map[string]any{"exportsRenderedState": nextHashes, "exportsRenderedStatuses": nextStatuses, "exportsRenderedOrder": nextOrders})
	if err := sse.PatchSignals(encodedSignals); err != nil {
		return err
	}
	counts := exportsLiveCounters(view.Lane, live.Totals, len(live.Processing))
	for id, n := range counts {
		if err := sse.PatchElementTempl(templates.ExportsCounter(id, n), datastar.WithSelectorID(id)); err != nil {
			return err
		}
	}
	st.signals.RenderedState = nextHashes
	st.signals.RenderedStatuses = nextStatuses
	st.signals.RenderedOrder = nextOrders
	st.prevWorker = exportsWorkerFingerprint(view.Queue)
	st.prevTotals = exportsJSON(live.Totals)
	st.prevCursors = exportsJSON(live.Cursors)
	st.prevEvent = live.MaxEventID
	st.prevCounts = counts
	st.haveBaseline = true
	st.readFailed = false
	return nil
}

func exportsLiveWorker(live exportq.LiveSnapshot) exportq.QueueState {
	return exportq.QueueState{
		Paused:           live.Paused,
		Concurrency:      live.Concurrency,
		MemoryLimitBytes: live.MemoryLimitBytes,
		Lanes: map[string]exportq.LaneCounts{
			"exports": {Queued: exportsCount(live.Totals, "exports", "queued"), Processing: exportsCount(live.Totals, "exports", "processing")},
			"frames":  {Queued: exportsCount(live.Totals, "frames", "queued"), Processing: exportsCount(live.Totals, "frames", "processing")},
		},
		ProcessingIDs: append([]string(nil), live.ProcessingIDs...),
	}
}

func exportsCount(t exportq.Totals, lane, status string) int64 {
	if t == nil || t[lane] == nil {
		return 0
	}
	return t[lane][status]
}

// exportsLiveCounters are the only numbers an exports stream snapshot may replace.
func exportsLiveCounters(lane string, totals exportq.Totals, active int) map[string]int64 {
	return map[string]int64{
		"exports-count-lane-exports":       totals.QueueCount("exports"),
		"exports-count-lane-frames":        totals.QueueCount("frames"),
		"exports-count-tab-processing":     totals.QueueCount(lane),
		"exports-count-tab-ready":          totals.HistoryCount(lane),
		"exports-count-section-processing": exportsCount(totals, lane, "processing"),
		"exports-count-section-queued":     exportsCount(totals, lane, "queued"),
		"exports-count-section-ready":      exportsCount(totals, lane, "ready"),
		"exports-count-section-error":      exportsCount(totals, lane, "error"),
		"exports-count-section-cancelled":  exportsCount(totals, lane, "cancelled"),
		"exports-count-active":             int64(active),
		"exports-count-frames":             exportsCount(totals, "frames", "queued"),
	}
}

func exportsCounterPatches(prev, next map[string]int64) map[string]int64 {
	out := map[string]int64{}
	for id, n := range next {
		if prev[id] == n {
			continue
		}
		out[id] = n
	}
	return out
}

func exportsProgressKey(job exportq.Job, now time.Time) string {
	elapsed := ""
	if job.StartedAt != nil {
		elapsed = now.Sub(*job.StartedAt).Round(time.Second).String()
	}
	eta := ""
	if job.ETASecs != nil {
		eta = fmt.Sprintf("%.0f", *job.ETASecs)
	}
	return fmt.Sprintf("%s|%.0f|%s|%s", job.Stage, job.Progress, elapsed, eta)
}

package encode

import "context"

// Source-face coverage depends on the frozen layout, not on the encoded file.
// Run it alongside encoding, but join it before publishing readiness. All
// samples and both panes still get checked; cancellation joins the worker too.
type exportVisualCheck struct {
	cancel context.CancelFunc
	done   chan struct{}
	result map[string]any
}

func startExportVisualCheck(ctx context.Context, check func(context.Context) map[string]any) *exportVisualCheck {
	ctx, cancel := context.WithCancel(ctx)
	v := &exportVisualCheck{cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(v.done)
		v.result = check(ctx)
	}()
	return v
}

func (v *exportVisualCheck) wait() map[string]any {
	<-v.done
	return v.result
}

func (v *exportVisualCheck) close() {
	v.cancel()
	<-v.done
}

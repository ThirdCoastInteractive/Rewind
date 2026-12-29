package encode

// workerWakeups broadcasts a coalesced wake to every slot. A shared channel
// lets a frame-only or concurrency-gated worker consume the only notification
// for an export, leaving eligible workers asleep until their fallback poll.
func workerWakeups(count int) ([]<-chan struct{}, func()) {
	channels := make([]chan struct{}, count)
	readers := make([]<-chan struct{}, count)
	for i := range channels {
		channels[i] = make(chan struct{}, 1)
		readers[i] = channels[i]
	}
	return readers, func() {
		for _, channel := range channels {
			select {
			case channel <- struct{}{}:
			default:
			}
		}
	}
}

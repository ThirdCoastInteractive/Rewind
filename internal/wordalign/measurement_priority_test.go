package wordalign

import "testing"

func TestQueuedExportMeasurementPriority(t *testing.T) {
	var queues [4]chan measureTask
	for i, name := range []string{"editor", "stopped", "queued", "library"} {
		queues[i] = make(chan measureTask, 1)
		queues[i] <- measureTask{key: name}
	}
	for _, want := range []string{"editor", "stopped", "queued", "library"} {
		got := nextMeasurement(queues[0], queues[1], queues[2], queues[3])
		if got.key != want {
			t.Fatalf("got %s before %s", got.key, want)
		}
	}
}

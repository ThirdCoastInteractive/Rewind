package encode

import "testing"

func TestWorkerWakeCannotBeConsumedByWrongSlot(t *testing.T) {
	wakes, signal := workerWakeups(4)
	signal()
	// Model a frame-only or concurrency-gated slot waking before the export
	// slot. Its receive must not steal the export's notification.
	<-wakes[3]
	for i := 0; i < 3; i++ {
		select {
		case <-wakes[i]:
		default:
			t.Fatalf("worker %d lost its wake to another worker", i)
		}
	}
}

func TestWorkerWakeCoalescesAndRearms(t *testing.T) {
	wakes, signal := workerWakeups(2)
	for i := 0; i < 1000; i++ {
		signal()
	}
	for _, wake := range wakes {
		<-wake
		select {
		case <-wake:
			t.Fatal("wake backlog was not bounded to one")
		default:
		}
	}
	signal()
	for _, wake := range wakes {
		select {
		case <-wake:
		default:
			t.Fatal("worker was not rearmed")
		}
	}
}

package mlcore

import "testing"

func TestWindowsCoveredExceptLeadingSkip(t *testing.T) {
	windows := []Window{{Start: 32, End: 100}}
	if err := WindowsCovered(windows, 100); err == nil {
		t.Fatal("expected a leading gap without a skip")
	}
	if err := WindowsCoveredExcept(windows, 100, [][2]float64{{0, 32}}); err != nil {
		t.Fatal(err)
	}
	if err := WindowsCoveredExcept(nil, 100, [][2]float64{{0, 100}}); err != nil {
		t.Fatal(err)
	}
	if err := WindowsCoveredExcept(nil, 100, nil); err == nil {
		t.Fatal("empty windows without a skip should fail")
	}
}

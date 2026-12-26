package registry

import (
	"encoding/json"
	"testing"
	"time"
)

// A halt stored before its last press was kept reads its first hour as its last.
func TestAHaltFromBeforeItsLastPressWasKept(t *testing.T) {
	var h Halt
	if err := json.Unmarshal([]byte(`{"on":true,"at":"2030-01-02T03:04:05Z"}`), &h); err != nil {
		t.Fatal(err)
	}
	if !h.Pressed().Equal(h.At) || h.LiftedBy(h.At) || !h.LiftedBy(h.At.Add(time.Second)) || !h.LiftedBy(time.Time{}) {
		t.Errorf("%+v: pressed %v", h, h.Pressed())
	}
}

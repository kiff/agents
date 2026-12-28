package kiff_test

import (
	"testing"

	"github.com/kiff/agents/tool/kiff"
)

func TestAClientWithNoAddressIsntMade(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("a client was made that has nowhere to send a call")
		}
	}()
	kiff.New("", "agent-key", nil)
}

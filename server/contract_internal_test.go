package server

import (
	"runtime/debug"
	"testing"
)

// The health answer's contract is the contract module's version as the binary was built with it: its go.mod pin, a
// replacement's when the build replaced it, and none when the build lists no such module (a test binary lists none).
func TestTheContractVersionIsTheBuiltPin(t *testing.T) {
	const pin = "v0.0.0-20261130072128-2341937a2a56"
	other := &debug.Module{Path: "github.com/example/other", Version: "v1.2.3"}
	for name, c := range map[string]struct {
		deps []*debug.Module
		want string
	}{
		"pinned":   {[]*debug.Module{other, {Path: contractPath, Version: pin}}, pin},
		"replaced": {[]*debug.Module{{Path: contractPath, Version: pin, Replace: &debug.Module{Path: contractPath, Version: "v0.0.0-20261201000000-aaaaaaaaaaaa"}}}, "v0.0.0-20261201000000-aaaaaaaaaaaa"},
		"none":     {[]*debug.Module{other}, ""},
	} {
		if got := contractVersionIn(&debug.BuildInfo{Deps: c.deps}); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

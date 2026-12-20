package main

import "testing"

// A parallel group runs on a copy of the fake at /i/<n>, and the fake serves its call record only at its root: the
// planted rows read it there, whichever copy the leg was told.
func TestTheFakesCallRecordIsReadAtItsRoot(t *testing.T) {
	for in, want := range map[string]string{
		"https://fake.example/mcp":      "https://fake.example",
		"https://fake.example/mcp/":     "https://fake.example",
		"https://fake.example/i/2/mcp":  "https://fake.example",
		"https://fake.example/i/3/mcp/": "https://fake.example",
		"https://fake.example/i/3":      "https://fake.example",
		"https://fake.example/i/x/mcp":  "https://fake.example/i/x",
		"https://fake.example":          "https://fake.example",
	} {
		if got := fakeRoot(in); got != want {
			t.Errorf("fakeRoot(%q) = %q, want %q", in, got, want)
		}
	}
}

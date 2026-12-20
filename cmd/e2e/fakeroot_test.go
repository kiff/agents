package main

import "testing"

// A parallel group runs on a copy of the fake at /i/<n>, and the fake serves its call record only at its root, one
// store for every copy: the planted rows read it there, for the copy the leg was told, so a leg never reads another
// leg's calls.
func TestTheFakesCallRecordIsReadAtItsRootForItsCopy(t *testing.T) {
	for in, want := range map[string][2]string{
		"https://fake.example/mcp":      {"https://fake.example", ""},
		"https://fake.example/mcp/":     {"https://fake.example", ""},
		"https://fake.example/i/2/mcp":  {"https://fake.example", "2"},
		"https://fake.example/i/3/mcp/": {"https://fake.example", "3"},
		"https://fake.example/i/3":      {"https://fake.example", "3"},
		"https://fake.example/i/x/mcp":  {"https://fake.example/i/x", ""},
		"https://fake.example":          {"https://fake.example", ""},
	} {
		if root, copy := fakeRoot(in); root != want[0] || copy != want[1] {
			t.Errorf("fakeRoot(%q) = %q, %q; want %q, %q", in, root, copy, want[0], want[1])
		}
	}
}

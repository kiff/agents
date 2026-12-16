package scrub_test

import (
	"strings"
	"testing"

	"github.com/kiff/agents/scrub"
)

// One Scrubber swaps the same value for the same fixture, so a record still reads as one; a fixture address stays.
func TestTheSameValueGetsTheSameFixture(t *testing.T) {
	s := scrub.New()
	a := s.Text("write ana@customer.example, then ana@customer.example again; or bo@example.com")
	if strings.Contains(a, "customer.example") || strings.Count(a, "person1@example.com") != 2 || !strings.Contains(a, "bo@example.com") {
		t.Fatalf("got %q", a)
	}
	raw, err := s.Raw([]byte(`{"to":"ana@customer.example","call":"+33 6 12 34 56 78"}`))
	if err != nil || strings.Contains(string(raw), "customer.example") || strings.Contains(string(raw), "12 34") || !strings.Contains(string(raw), "person1@example.com") {
		t.Fatalf("got %s, %v", raw, err)
	}
}

// A number sent as a JSON number is masked as the same digits in a string are, and read whole, never rounded.
func TestANumberIsMaskedAsItsDigitsAreAsText(t *testing.T) {
	raw, err := scrub.New().Raw([]byte(`{"card":4111111111111111,"count":3,"big":12345678901234567890}`))
	if err != nil || strings.Contains(string(raw), "4111111111111111") || strings.Contains(string(raw), "12345678901234567890") || !strings.Contains(string(raw), `"count":3`) {
		t.Fatalf("got %s, %v", raw, err)
	}
}

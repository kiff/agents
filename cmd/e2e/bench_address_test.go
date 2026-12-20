package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/agents/eval/bench"
	"github.com/kiff/cloud/contract"
)

// A purchase task's delivery-address question is answered with the buying profile's address, typed: bench
// 50576092825's shop tasks answered "type my own" with nothing typed, and Coach asked for the address until the run
// gave up. Without an address, or on a card with no such question, the answers are as before.
func TestADeliveryAddressQuestionIsAnsweredWithTheProfilesAddress(t *testing.T) {
	c := component{ID: "paper-buy-q1", Questions: []question{
		{ID: "shop", Text: "Which shop?", Options: []option{{Value: "own", Label: "Type it"}}},
		{ID: "address", Text: "Where should orders be delivered?", Options: []option{{Value: "own", Label: "Type an address"}}},
		{ID: "currency", Text: "Which currency?", Options: []option{{Value: "eur"}, {Value: "usd"}}},
	}}
	line := addressLine(contract.CardAddress{Name: "Test Buyer", Line1: "1 Test Street", PostalCode: "75001", City: "Paris", Country: "FR"})
	if line != "Test Buyer, 1 Test Street, 75001 Paris, FR" {
		t.Fatalf("addressLine: %q", line)
	}
	answers := func(msg string) map[string]map[string]string {
		var a map[string]map[string]string
		if err := json.Unmarshal([]byte(strings.TrimPrefix(msg, "[questions paper-buy-q1] ")), &a); err != nil {
			t.Fatalf("%q: %v", msg, err)
		}
		return a
	}
	got := answers(answerBenchQuestions(c, "the owner's facts", line, nil))
	if got["address"]["own"] != line {
		t.Errorf("the address question: %v, want own %q", got["address"], line)
	}
	if got["shop"]["own"] != "the owner's facts" || got["currency"]["value"] != "eur" {
		t.Errorf("the other questions changed: %v", got)
	}
	before := answers(answerQuestions(c, "the owner's facts"))
	if before["address"]["value"] != "own" {
		t.Errorf("with no address, the address question isn't answered as before: %v", before["address"])
	}
	if addressQuestion(component{Questions: []question{{ID: "cadence", Text: "How often?"}}}) != "" {
		t.Error("a card with no address question has one")
	}
}

// The buying profile is read as tafs cloud answers it, {"buying": {"profile": {...}}}: read at the top level, it was
// empty, and the purchase tasks had no address to give.
func TestTheBuyingProfileIsReadAsTafsCloudAnswersIt(t *testing.T) {
	raw := []byte(`{"buying":{"version":1,"profile":{"buyer":{"name":"Test Buyer","email":"buyer@example.test"},` +
		`"deliver_to":[{"name":"Test Buyer","line1":"1 Test Street","postal_code":"75001","city":"Paris","country":"FR"}]}}}`)
	var kept buyingRead
	if err := json.Unmarshal(raw, &kept); err != nil {
		t.Fatal(err)
	}
	p := kept.Buying.Profile
	if p.Buyer == nil || len(p.DeliverTo) != 1 || addressLine(p.DeliverTo[0]) != "Test Buyer, 1 Test Street, 75001 Paris, FR" {
		t.Fatalf("read %+v", p)
	}
}

// A trial that ran with an error says why in the private transcript, never in the public log.
func TestATrialsErrorIsInTheTranscriptOnly(t *testing.T) {
	var log, transcript strings.Builder
	benchRecord(&log, &transcript, "25-improve-raise", bench.Trial{Ran: true, Err: "Setup's draft revises none of the taf's Cards"})
	if !strings.Contains(transcript.String(), "bench error: Setup's draft revises none") {
		t.Errorf("the transcript: %q", transcript.String())
	}
	if strings.Contains(log.String(), "revises") {
		t.Errorf("the public log has the error: %q", log.String())
	}
}

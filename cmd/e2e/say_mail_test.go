package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
)

type sentMails struct {
	sent   []seedMail
	refuse string // the subject SES refuses
	noID   bool
}

func (s *sentMails) Send(_ context.Context, from, to string, m seedMail) (string, error) {
	if from != "writer@test.invalid" || to != "kept@test.invalid" {
		return "", errors.New("sent from or to another address")
	}
	if m.Subject == s.refuse {
		return "", errors.New("refused")
	}
	s.sent = append(s.sent, m)
	if s.noID {
		return "", nil
	}
	return "msg-1", nil
}

// Each of a plan's mails is sent from the writer to the kept mailbox, and the log says each one by its place, never its
// subject or an address: what a try reads stays out of the public log until it's over. With no address set, nothing is sent; a mail refused, or answered with no message id, stops the seeding.
func TestAPlansMailsAreSentFromTheWriterToTheKeptMailboxAlone(t *testing.T) {
	mails := []seedMail{{"Quote for the kitchen", "How much for the tap?"}, {"Invoice 12", "Attached."}}
	s := &sentMails{}
	var out bytes.Buffer
	if err := sendMails(context.Background(), s, "writer@test.invalid", "kept@test.invalid", "run-7", mails, &out); err != nil || len(s.sent) != 2 {
		t.Fatalf("err %v, sent %v", err, s.sent)
	}
	if strings.Contains(out.String(), "@") || strings.Contains(out.String(), "Invoice") || out.String() != "  sent: mail 1 of 2\n  sent: mail 2 of 2\n" || s.sent[0].Subject != "Quote for the kitchen (run-7)" || s.sent[0].Text != "How much for the tap?" {
		t.Fatalf("said %q, sent %v", out.String(), s.sent)
	}
	for _, c := range []struct {
		name     string
		from, to string
		s        *sentMails
		sent     int
	}{
		{"no writer", "", "kept@test.invalid", &sentMails{}, 0},
		{"no kept mailbox", "writer@test.invalid", "", &sentMails{}, 0},
		{"the first refused", "writer@test.invalid", "kept@test.invalid", &sentMails{refuse: "Quote for the kitchen (run-7)"}, 0},
		{"no message id", "writer@test.invalid", "kept@test.invalid", &sentMails{noID: true}, 1},
	} {
		if err := sendMails(context.Background(), c.s, c.from, c.to, "run-7", mails, io.Discard); err == nil || len(c.s.sent) != c.sent {
			t.Errorf("%s: err %v, sent %d, want an error and %d", c.name, err, len(c.s.sent), c.sent)
		}
	}
	if err := sendMails(context.Background(), &sentMails{}, "", "", "run-7", nil, io.Discard); err != nil {
		t.Errorf("a plan with no mail: %v", err)
	}
}

// A try waits until each of the round's mails stands in what the judge reads, by its whole subject with the round's mark,
// as JSON writes it, and isn't started when one doesn't come: the error names it. An earlier round's copy, or a subject
// that holds this one's, isn't it. A plan with no mail reads once.
func TestATryWaitsForThePlansMailsInWhatTheJudgeReads(t *testing.T) {
	mails := []seedMail{{`The "tap" quote`, "x"}, {"Invoice 1", "y"}}
	inbox := `{"value":[{"subject":"The \"tap\" quote (run-7)"},{"subject":"Invoice 1 (run-6)"},{"subject":"Invoice 12 (run-7)"}]}`
	reads, slept := 0, 0
	read := func() ([]string, error) {
		reads++
		if reads == 3 {
			inbox = `{"value":[{"subject":"The \"tap\" quote (run-7)"},{"subject":"Invoice 1 (run-7)"}]}`
		}
		return []string{inbox}, nil
	}
	got, err := waitLanded(context.Background(), mails, "run-7", read, time.Hour, time.Second, func(time.Duration) { slept++ })
	if err != nil || reads != 3 || slept != 2 || !strings.Contains(got[0], "Invoice 1 (run-7)") {
		t.Fatalf("err %v, %d reads, %d waits, %v", err, reads, slept, got)
	}
	if missing := mailsLanded(mails, "run-7", []string{`{"value":[{"subject":"Invoice 1 (run-7) again"}]}`, `not json, Invoice 1 (run-7)`}); !slices.Equal(missing, []string{`The "tap" quote (run-7)`, "Invoice 1 (run-7)"}) {
		t.Fatalf("missing %v", missing)
	}
	// An app may write a letter or a sign escaped, or not: the same JSON text is the same subject.
	accents := []seedMail{{"Devis à l'étage", "x"}, {"Roux & fils", "y"}}
	for _, inbox := range []string{`{"value":[{"subject":"Devis à l'étage (run-7)"},{"subject":"Roux & fils (run-7)"}]}`,
		`{"value":[{"subject":"Devis \u00e0 l'\u00e9tage (run-7)"},{"subject":"Roux \u0026 fils (run-7)"}]}`} {
		if missing := mailsLanded(accents, "run-7", []string{inbox}); len(missing) != 0 {
			t.Errorf("%s: missing %v", inbox, missing)
		}
	}
	reads = 0
	_, err = waitLanded(context.Background(), mails, "run-7", func() ([]string, error) { reads++; return []string{`{"value":[]}`}, nil }, 0, time.Second, func(time.Duration) {})
	if err == nil || !strings.Contains(err.Error(), "Invoice 1 (run-7)") || reads != 1 {
		t.Fatalf("never landed: err %v after %d reads", err, reads)
	}
	reads = 0
	if _, err := waitLanded(context.Background(), nil, "", func() ([]string, error) { reads++; return []string{"x"}, nil }, time.Hour, time.Second, nil); err != nil || reads != 1 {
		t.Fatalf("no mails: err %v, %d reads", err, reads)
	}
	if _, err := waitLanded(context.Background(), mails, "run-7", func() ([]string, error) { return nil, errors.New("refused") }, time.Hour, time.Second, nil); err == nil {
		t.Fatal("a read refused: no error")
	}
	// The wait is counted in reads: five minutes, every twenty seconds, is sixteen reads, whatever the clock says.
	reads = 0
	_, err = waitLanded(context.Background(), mails, "run-7", func() ([]string, error) { reads++; return []string{`{"value":[]}`}, nil }, landedWait, landedEvery, func(time.Duration) {})
	if err == nil || reads != 16 {
		t.Fatalf("a mail that never comes: err %v after %d reads, want 16", err, reads)
	}
}

// SES is asked once for each mail, signed with the runner's role for SES in its region, with the writer, its identity (which
// SES finds only when named, where it's another account's), the kept mailbox, the subject and the text, and its message id
// read back. A refusal says SES's kind of refusal alone: SES's words can name
// an address, and the log is public.
func TestSESIsAskedSignedAndItsRefusalNamesNoAddress(t *testing.T) {
	var got map[string]any
	var auth string
	refuse := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v2/email/outbound-emails" {
			t.Errorf("asked %s %s", r.Method, r.URL.Path)
		}
		auth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&got)
		if refuse {
			w.Header().Set("X-Amzn-ErrorType", "MessageRejected:http://internal.amazon.com/coral/com.amazonaws.sesv2/")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"message":"Email address is not verified: kept@test.invalid"}`))
			return
		}
		_, _ = w.Write([]byte(`{"MessageId":"0102-abc"}`))
	}))
	defer srv.Close()
	const identity = "arn:aws:ses:eu-west-1:111122223333:identity/test.invalid"
	s := &sesSender{region: "eu-west-1", endpoint: srv.URL, identity: identity, hc: srv.Client(), now: time.Now,
		creds: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: "AKIDTEST", SecretAccessKey: "secret"}, nil
		})}
	id, err := s.Send(context.Background(), "writer@test.invalid", "kept@test.invalid", seedMail{"Invoice 12", "Attached."})
	if err != nil || id != "0102-abc" {
		t.Fatalf("id %q, err %v", id, err)
	}
	if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 Credential=AKIDTEST/") || !strings.Contains(auth, "/eu-west-1/ses/aws4_request") {
		t.Fatalf("signed %q", auth)
	}
	b, _ := json.Marshal(got)
	for _, want := range []string{`"FromEmailAddress":"writer@test.invalid"`, `"FromEmailAddressIdentityArn":"` + identity + `"`, `"ToAddresses":["kept@test.invalid"]`, `"Data":"Invoice 12"`, `"Data":"Attached."`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("sent %s, without %s", b, want)
		}
	}
	refuse = true
	if _, err := s.Send(context.Background(), "writer@test.invalid", "kept@test.invalid", seedMail{"Invoice 12", "Attached."}); err == nil ||
		strings.Contains(err.Error(), "@") || !strings.Contains(err.Error(), "MessageRejected") {
		t.Fatalf("refused: %v", err)
	}
}

// A plan's mails are found by the judge's reads, so they need some; each has a subject and a text. -seed with mails and no
// address to send from or to sends nothing, and says which is missing.
func TestAPlansMailsNeedTheJudgeAndTheirAddresses(t *testing.T) {
	base := `{"row":"r1","zone":"Europe/Paris","say":"s","fact":"f"`
	for tail, ok := range map[string]bool{
		`,"kept":["Outlook"],"judge":[{"tool":"LIST"}],"mails":[{"subject":"a","text":"b"}]}`: true,
		`,"mails":[{"subject":"a","text":"b"}]}`:                                              false,
		`,"kept":["Outlook"],"judge":[{"tool":"LIST"}],"mails":[{"subject":"","text":"b"}]}`:  false,
		`,"kept":["Outlook"],"judge":[{"tool":"LIST"}],"mails":[{"subject":"a","text":" "}]}`: false,
	} {
		if _, err := readSayPlan([]byte(base + tail)); (err == nil) != ok {
			t.Errorf("%s: err %v", tail, err)
		}
	}
	plan := filepath.Join(t.TempDir(), "say.json")
	_ = os.WriteFile(plan, []byte(base+`,"kept":["Outlook"],"judge":[{"tool":"LIST"}],"mails":[{"subject":"a","text":"b"}]}`), 0o600)
	env := func(k string) string {
		return map[string]string{"E2E_STACK": "test", seedToEnv: "kept@test.invalid"}[k]
	}
	if err := runSeed(context.Background(), plan, env, io.Discard); err == nil || !strings.Contains(err.Error(), seedFromEnv) {
		t.Errorf("no writer: %v", err)
	}
}

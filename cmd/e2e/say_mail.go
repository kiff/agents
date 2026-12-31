package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
)

// A plan's mails are what its tries read in a mailbox: sent once before the tries (-seed) from our own test writer to the
// kept mailbox, by SES, as any sender's mail arrives, and never by a taf or the seeder. Neither address is in a plan: both
// are secrets of the test environment. Each try's judge then finds each one, by its subject, in what it reads before
// Coach hears a word, or the try isn't started: a mail in junk, or not arrived, would make a try that reads nothing.
// Each round's mails carry the round's mark in their subject (E2E_SEED_ROUND, the workflow's run), so a copy from an
// earlier round, which stays in the mailbox, is never taken for this one's.

const (
	seedFromEnv  = "E2E_SEED_FROM"
	seedToEnv    = "E2E_SEED_TO"
	seedRoundEnv = "E2E_SEED_ROUND"
)

// seedMail is one mail a plan's tries read.
type seedMail struct {
	Subject string `json:"subject"`
	Text    string `json:"text"`
}

// in is the mail as a round sends it: its subject with the round's mark, where there is one.
func (m seedMail) in(round string) seedMail {
	if round != "" {
		m.Subject += " (" + round + ")"
	}
	return m
}

// mailSender sends one plain mail and gives back its message id.
type mailSender interface {
	Send(ctx context.Context, from, to string, m seedMail) (string, error)
}

// sendMails sends each of the plan's mails, from the writer to the kept mailbox, and says each one's subject and that it
// went. Any not sent is an error: a plan whose mails didn't go isn't tried.
func sendMails(ctx context.Context, s mailSender, from, to, round string, mails []seedMail, out io.Writer) error {
	if len(mails) == 0 {
		return nil
	}
	if from == "" || to == "" {
		return errors.New("the plan names mails, and the seeder's sending needs " + seedFromEnv + " and " + seedToEnv)
	}
	for _, m := range mails {
		m = m.in(round)
		id, err := s.Send(ctx, from, to, m)
		if err != nil {
			return fmt.Errorf("the mail %q wasn't sent: %w", m.Subject, err)
		}
		if id == "" {
			return fmt.Errorf("the mail %q: SES answered with no message id", m.Subject)
		}
		fmt.Fprintf(out, "  sent: %q\n", m.Subject)
	}
	return nil
}

// mailsLanded are the round's mails whose subject no read's answer holds whole, as a JSON string of its own: an empty list
// when each one stands in what the judge read. A subject that's only a part of another's isn't it.
func mailsLanded(mails []seedMail, round string, read []string) []string {
	var missing []string
	for _, m := range mails {
		m = m.in(round)
		b, _ := json.Marshal(m.Subject)
		if !slices.ContainsFunc(read, func(r string) bool { return strings.Contains(r, string(b)) }) {
			missing = append(missing, m.Subject)
		}
	}
	return missing
}

// landedWait is how long a try waits for the plan's mails to stand in what the judge reads, and landedEvery how often it
// reads again meanwhile.
const landedWait, landedEvery = 5 * time.Minute, 20 * time.Second

// waitLanded reads until each of the plan's mails stands in what the judge reads, and gives back the last reads; past
// landedWait it's an error naming the ones missing, and the try isn't started.
func waitLanded(ctx context.Context, mails []seedMail, round string, read func() ([]string, error), wait, every time.Duration, sleep func(time.Duration)) ([]string, error) {
	deadline := time.Now().Add(wait)
	for {
		got, err := read()
		if err != nil {
			return nil, err
		}
		missing := mailsLanded(mails, round, got)
		if len(missing) == 0 {
			return got, nil
		}
		if !time.Now().Before(deadline) || ctx.Err() != nil {
			return nil, fmt.Errorf("the seeded mails %q aren't in what the judge reads (in junk, or not arrived), so the try wasn't started", missing)
		}
		sleep(every)
	}
}

// sesSender sends by SES's own API, signed with the runner's AWS role: the one role allowed to send from the writer, and
// to the kept mailbox alone.
type sesSender struct {
	region   string
	endpoint string // SES's own, for the region
	creds    aws.CredentialsProvider
	hc       *http.Client
	now      func() time.Time
}

func newSESSender(ctx context.Context, hc *http.Client) (*sesSender, error) {
	cfg, err := awsconfig.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("the runner's AWS role: %w", err)
	}
	region := cmp.Or(cfg.Region, "eu-west-1")
	return &sesSender{region: region, endpoint: "https://email." + region + ".amazonaws.com", creds: cfg.Credentials, hc: hc, now: time.Now}, nil
}

func (s *sesSender) Send(ctx context.Context, from, to string, m seedMail) (string, error) {
	text := func(v string) map[string]string { return map[string]string{"Data": v, "Charset": "UTF-8"} }
	body, err := json.Marshal(map[string]any{
		"FromEmailAddress": from,
		"Destination":      map[string]any{"ToAddresses": []string{to}},
		"Content":          map[string]any{"Simple": map[string]any{"Subject": text(m.Subject), "Body": map[string]any{"Text": text(m.Text)}}},
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoint+"/v2/email/outbound-emails", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	creds, err := s.creds.Retrieve(ctx)
	if err != nil {
		return "", fmt.Errorf("the runner's AWS role: %w", err)
	}
	sum := sha256.Sum256(body)
	if err := v4.NewSigner().SignHTTP(ctx, creds, req, hex.EncodeToString(sum[:]), "ses", s.region, s.now()); err != nil {
		return "", err
	}
	res, err := s.hc.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<16))
	if res.StatusCode != http.StatusOK {
		// SES's kind of refusal alone, never its words: they can name an address, and this log is public.
		kind, _, _ := strings.Cut(res.Header.Get("X-Amzn-ErrorType"), ":")
		return "", fmt.Errorf("SES answered %d: %s", res.StatusCode, cmp.Or(kind, "no kind given"))
	}
	var ok struct {
		MessageID string `json:"MessageId"`
	}
	if err := json.Unmarshal(b, &ok); err != nil {
		return "", fmt.Errorf("SES's answer: %w", err)
	}
	return ok.MessageID, nil
}

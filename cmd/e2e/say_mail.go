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
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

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

// anAddress is a mail address's shape: something, an at sign, and a name with a dot in it.
var anAddress = regexp.MustCompile(`[^\s@"<>()]+@[^\s@"<>()]+\.[^\s@"<>()]+`)

// namesAddress says whether a plan holds an address anywhere: the person's words, which the log prints, a seed's or a
// judge's arguments, a mail, or a field's name. Each value is read as JSON reads it, so an escaped letter is the letter it
// stands for.
func namesAddress(plan []byte) bool {
	var v any
	if json.Unmarshal(plan, &v) != nil {
		return false
	}
	var in func(v any) bool
	in = func(v any) bool {
		switch v := v.(type) {
		case string:
			return anAddress.MatchString(v)
		case []any:
			return slices.ContainsFunc(v, in)
		case map[string]any:
			for k, x := range v {
				if in(k) || in(x) {
					return true
				}
			}
		}
		return false
	}
	return in(v)
}

// minHidden is the shortest line of a person's words that's hidden in the log: a shorter one, such as "yes", says nothing of
// the job, and hidden it would take that word out of every line of the log.
const minHidden = 8

// theirWords are each line of what the plan has the person say, and of the mails their apps are given, as the log would
// print them, the longest first, so a line that stands inside another is never put in its place first. The log is public,
// and a try's words stay unread by whoever builds Coach until the try is over: they're in the transcript, which is private.
func (p sayPlan) theirWords() []string {
	all := slices.Concat([]string{p.Say, p.Fact, p.No, p.Change, p.ChangeFact, p.Quick}, p.Then, p.Coach, p.Stops, p.After)
	if p.Keeps != nil {
		all = append(all, p.Keeps.Subject, p.Keeps.Text)
	}
	for _, m := range p.Mails {
		all = append(all, m.Subject, m.Text)
	}
	var out []string
	for _, w := range all {
		for _, l := range strings.Split(w, "\n") {
			if l = strings.TrimSpace(l); utf8.RuneCountInString(l) >= minHidden && !slices.Contains(out, l) {
				out = append(out, l)
			}
		}
	}
	slices.SortStableFunc(out, func(a, b string) int { return len(b) - len(a) })
	return out
}

// seedToWord stands for the kept mailbox in a seed's arguments: the seeder puts in E2E_SEED_TO, so no plan holds its address.
const seedToWord = "{seed-to}"

// seedTo is each seeding call with the kept mailbox's address in the place of its word. A seed that names it, with no
// address given, is an error before anything is sent.
func seedTo(calls []appCall, to string) ([]appCall, error) {
	out := slices.Clone(calls)
	for i, c := range out {
		if !bytes.Contains(c.Arguments, []byte(seedToWord)) {
			continue
		}
		if to == "" {
			return nil, errors.New("-seed: the plan's seed writes to " + seedToWord + ", and " + seedToEnv + " names no mailbox")
		}
		q, err := json.Marshal(to)
		if err != nil {
			return nil, err
		}
		out[i].Arguments = bytes.ReplaceAll(c.Arguments, []byte(seedToWord), q[1:len(q)-1])
	}
	return out, nil
}

const (
	seedFromEnv     = "E2E_SEED_FROM"
	seedToEnv       = "E2E_SEED_TO"
	seedRoundEnv    = "E2E_SEED_ROUND"
	seedIdentityEnv = "E2E_SEED_IDENTITY"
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
	for i, m := range mails {
		m = m.in(round)
		id, err := s.Send(ctx, from, to, m)
		if err != nil {
			return fmt.Errorf("the mail %q wasn't sent: %w", m.Subject, err)
		}
		if id == "" {
			return fmt.Errorf("the mail %q: SES answered with no message id", m.Subject)
		}
		fmt.Fprintf(out, "  sent: mail %d of %d\n", i+1, len(mails))
	}
	return nil
}

// mailsLanded are the round's mails whose subject no read's answer holds whole, as one of its strings: an empty list when
// each one stands in what the judge read. Each answer is read as JSON, so a letter or a sign the app writes escaped is the
// same; a subject that's only a part of another's isn't it, and an answer that isn't JSON holds none.
func mailsLanded(mails []seedMail, round string, read []string) []string {
	held := map[string]bool{}
	for _, r := range read {
		var v any
		if json.Unmarshal([]byte(r), &v) == nil {
			stringsOf(v, held, 0)
		}
	}
	var missing []string
	for _, m := range mails {
		if m = m.in(round); !held[m.Subject] {
			missing = append(missing, m.Subject)
		}
	}
	return missing
}

// stringsOf puts each string value of v in held, eight levels down at most: a mailbox's answer holds its subjects there.
func stringsOf(v any, held map[string]bool, depth int) {
	if depth > 8 {
		return
	}
	switch x := v.(type) {
	case string:
		held[x] = true
	case map[string]any:
		for _, e := range x {
			stringsOf(e, held, depth+1)
		}
	case []any:
		for _, e := range x {
			stringsOf(e, held, depth+1)
		}
	}
}

// landedWait is how long a try waits for the plan's mails to stand in what the judge reads, and landedEvery how often it
// reads again meanwhile.
const landedWait, landedEvery = 5 * time.Minute, 20 * time.Second

// waitLanded reads until each of the plan's mails stands in what the judge reads, and gives back the last reads; after
// as many reads as wait holds of every, it's an error naming the ones missing, and the try isn't started. The reads are
// counted, not timed, so the wait ends whatever the clock says.
func waitLanded(ctx context.Context, mails []seedMail, round string, read func() ([]string, error), wait, every time.Duration, sleep func(time.Duration)) ([]string, error) {
	reads := 1
	if every > 0 {
		reads += int(wait / every)
	}
	for i := 1; ; i++ {
		got, err := read()
		if err != nil {
			return nil, err
		}
		missing := mailsLanded(mails, round, got)
		if len(missing) == 0 {
			return got, nil
		}
		if i >= reads || ctx.Err() != nil {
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
	// identity is the writer's SES identity, by its ARN: named in each request, since the writer may be another account's,
	// whose identity SES finds only when it's named.
	identity string
	creds    aws.CredentialsProvider
	hc       *http.Client
	now      func() time.Time
}

func newSESSender(ctx context.Context, identity string, hc *http.Client) (*sesSender, error) {
	cfg, err := awsconfig.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("the runner's AWS role: %w", err)
	}
	region := cmp.Or(cfg.Region, "eu-west-1")
	return &sesSender{region: region, endpoint: "https://email." + region + ".amazonaws.com", identity: identity, creds: cfg.Credentials, hc: hc, now: time.Now}, nil
}

func (s *sesSender) Send(ctx context.Context, from, to string, m seedMail) (string, error) {
	text := func(v string) map[string]string { return map[string]string{"Data": v, "Charset": "UTF-8"} }
	req := map[string]any{
		"FromEmailAddress": from,
		"Destination":      map[string]any{"ToAddresses": []string{to}},
		"Content":          map[string]any{"Simple": map[string]any{"Subject": text(m.Subject), "Body": map[string]any{"Text": text(m.Text)}}},
	}
	if s.identity != "" {
		req["FromEmailAddressIdentityArn"] = s.identity
	}
	body, err := json.Marshal(req)
	if err != nil {
		return "", err
	}
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoint+"/v2/email/outbound-emails", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	hr.Header.Set("Content-Type", "application/json")
	creds, err := s.creds.Retrieve(ctx)
	if err != nil {
		return "", fmt.Errorf("the runner's AWS role: %w", err)
	}
	sum := sha256.Sum256(body)
	if err := v4.NewSigner().SignHTTP(ctx, creds, hr, hex.EncodeToString(sum[:]), "ses", s.region, s.now()); err != nil {
		return "", err
	}
	res, err := s.hc.Do(hr)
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

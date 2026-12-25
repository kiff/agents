package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// jobSheet is the photo a second line may carry: a made-up job sheet, with nobody's name and no figure on it.
//
//go:embed job-sheet.jpg
var jobSheet []byte

// quickLine is a second line, written while Coach is at work on the first. One Coach reads both: tafs cloud says which run
// the line went into, and any run but the first's is a second Coach in one chat. A line with a photo is the exception (write).
type quickLine struct {
	text  string
	after time.Duration
	photo bool
	out   io.Writer
}

// quickMost is the longest a second line is held back: past it Coach may be done, and the line is an ordinary answer.
const quickMost = 120

func (p sayPlan) quickOK() error {
	switch {
	case p.Quick == "" && (p.QuickAfter != 0 || p.QuickPhoto):
		return errors.New("-say: quick_after and quick_photo are about the line in quick, and there is none")
	case p.QuickAfter < 0 || p.QuickAfter > quickMost:
		return fmt.Errorf("-say: quick_after is 1 to %d seconds, while Coach is still at work", quickMost)
	case p.Quick != "" && p.GoOn:
		return errors.New("-say: a second line follows a request this run makes, and go_on makes none")
	}
	return nil
}

func (p sayPlan) quickLine(out io.Writer) *quickLine {
	if p.Quick == "" {
		return nil
	}
	after := 2 * time.Second
	if p.QuickAfter > 0 {
		after = time.Duration(p.QuickAfter) * time.Second
	}
	return &quickLine{text: p.Quick, after: after, photo: p.QuickPhoto, out: out}
}

// write sends the line in the chat that began with run, and says whether it went to the same Coach.
func (q *quickLine) write(ctx context.Context, c *liveWeeklyChat, session, run string) error {
	body := map[string]any{"text": q.text, "session": session}
	// The seconds are counted from the first line, so a photo that takes a while to go up is in them.
	began, with := time.Now(), ""
	if q.photo {
		id, err := c.attach(ctx, "image/jpeg", "job-sheet.jpg", jobSheet)
		if err != nil {
			return fmt.Errorf("the second line's photo: %w", err)
		}
		body["attachments"], with = []string{id}, " with a photo"
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(q.after - time.Since(began)):
	}
	gap := time.Since(began).Round(100 * time.Millisecond)
	a, err := c.say(ctx, body)
	if err != nil {
		return err
	}
	if err := a.Err(); err != nil {
		return fmt.Errorf("the second line: %w", err)
	}
	into, _ := a.Body["run"].(string)
	in, _ := a.Body["session"].(string)
	joined, _ := a.Body["joined"].(bool)
	fmt.Fprintf(q.out, "  a second line%s, %s after the first: the same chat %t, the same Coach %t, joined %t\n", with, gap, in == session, into != "" && into == run, joined)
	if q.photo {
		// A run at work can't take a file: such a line begins a run of its own, which waits for the first to end.
		if in != session || into == "" || into == run || joined {
			return errors.New("the line with a photo didn't get a run of its own in the same chat")
		}
		fmt.Fprintln(q.out, "  it has a run of its own, as a line with a file does; that it waited for the first isn't read here")
		return nil
	}
	if in != session || into == "" || into != run {
		if in == session && !joined {
			return errors.New("the second line began another run of Coach: the first was over, or two are at work in one chat")
		}
		return errors.New("the second line went to another Coach than the first")
	}
	return nil
}

// attach puts a file up as the app does: declared to tafs cloud, then its bytes straight to storage. The link is a key for
// minutes, so no error says it.
func (c *liveWeeklyChat) attach(ctx context.Context, media, name string, b []byte) (string, error) {
	sum := sha256.Sum256(b)
	a, err := c.cloud().Do(ctx, http.MethodPost, "/v1/tafs/"+url.PathEscape(c.coach)+"/attachments",
		map[string]any{"media_type": media, "name": name, "size": len(b), "sha256": hex.EncodeToString(sum[:])})
	if err != nil {
		return "", err
	}
	if err := a.Err(); err != nil {
		return "", err
	}
	var out struct {
		Attachment struct {
			ID string `json:"id"`
		} `json:"attachment"`
		Upload struct {
			URL     string            `json:"url"`
			Method  string            `json:"method"`
			Headers map[string]string `json:"headers"`
		} `json:"upload"`
	}
	if err := json.Unmarshal([]byte(a.Raw), &out); err != nil || out.Attachment.ID == "" || !strings.HasPrefix(out.Upload.URL, "http") {
		return "", errors.New("tafs cloud named no place for the file")
	}
	req, err := http.NewRequestWithContext(ctx, out.Upload.Method, out.Upload.URL, bytes.NewReader(b))
	if err != nil {
		return "", errors.New("the file's place can't be used")
	}
	for k, v := range out.Upload.Headers {
		req.Header.Set(k, v)
	}
	res, err := c.t.hc.Do(req)
	if err != nil {
		return "", errors.New("the file didn't go up")
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return "", fmt.Errorf("the file didn't go up: %d", res.StatusCode)
	}
	return out.Attachment.ID, nil
}

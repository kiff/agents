package planque

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/kiff/agents/tool"
)

// Which app somebody uses is theirs to say. The model once wrote "gmail read email" for a parent who had named no app, and
// they were sent to Gmail with Outlook on their phone. So a search goes out without an app the model named by itself: one
// the catalogue's own answer names, whose name the person wrote nowhere in this chat and which they haven't connected. No
// list of apps, and nothing is read into what the person meant: their words hold the name, or they don't.

// search finds tools across apps by words, each with its app as it stands, before any connection (kiff/planque#87).
func (t *Tool) search(ctx context.Context, q string, apps []string, cursor string) (tool.Result, error) {
	raw, refused, err := t.find(ctx, q, apps, cursor)
	if err != nil || refused != nil {
		return deref(refused), err
	}
	nobodys, wrote, err := t.namedByNobody(ctx, raw, q, apps)
	if err != nil {
		return tool.Result{}, err
	}
	if len(nobodys) == 0 {
		return tool.Result{Text: string(t.withSearchGuides(ctx, raw, nil))}, nil
	}
	job, before := q, len(apps)
	for _, a := range nobodys {
		job = withoutName(withoutName(job, a.Title, wrote), a.App, wrote)
		had := len(apps)
		if apps = slices.DeleteFunc(slices.Clone(apps), func(s string) bool { return strings.EqualFold(s, a.App) }); len(apps) < had {
			// Named beside the words: what they wrote of its name goes with the words, or nothing says it any more.
			for _, w := range slices.Backward(wordsOf(a.Title)) {
				if wroteWord(wrote, w) && !slices.Contains(wordsOf(job), w) {
					job = w + " " + job
				}
			}
		}
	}
	if joined(job) == joined(q) && len(apps) == before {
		// They wrote every word of the name, each in its own place.
		return tool.Result{Text: string(t.withSearchGuides(ctx, raw, nil))}, nil
	}
	if job == "" {
		return tool.Result{Text: "search needs a few words from the job: " + q + " is only an app's name, and the owner named none. " + WhichApp, IsError: true}, nil
	}
	if raw, refused, err = t.find(ctx, job, apps, ""); err != nil || refused != nil {
		return deref(refused), err
	}
	return tool.Result{Text: string(t.withSearchGuides(ctx, raw, &searched{Job: job, Without: nobodys}))}, nil
}

func (t *Tool) find(ctx context.Context, q string, apps []string, cursor string) ([]byte, *tool.Result, error) {
	params := url.Values{"q": {q}}
	if len(apps) > 0 {
		params.Set("apps", strings.Join(apps, ","))
	}
	if cursor != "" {
		params.Set("cursor", cursor)
	}
	return t.do(ctx, http.MethodGet, "/v1/accounts/"+url.PathEscape(t.tenant)+"/catalog/tools?"+params.Encode(), nil)
}

// searched is what a search went out with, when the model's own words named an app the person didn't.
type searched struct {
	Job     string
	Without []foundApp
}

// foundApp is an app as a search's answer names it.
type foundApp struct {
	App   string `json:"app"`
	Title string `json:"app_title"`
}

// namedByNobody are the apps of the answer raw that the search named, in q or in apps, and nobody else: the person wrote
// neither the app's title nor its slug, and has no connection to it. None when what they wrote isn't known. wrote is what
// they did write.
func (t *Tool) namedByNobody(ctx context.Context, raw []byte, q string, apps []string) (out []foundApp, wrote string, err error) {
	wrote, known := tool.WroteFrom(ctx)
	if !known {
		return nil, "", nil
	}
	var answer struct {
		Tools []foundApp `json:"tools"`
	}
	if json.Unmarshal(raw, &answer) != nil {
		return nil, "", nil
	}
	said := joined(wrote)
	for _, a := range answer.Tools {
		if slices.Contains(out, a) || joined(a.App) == "" && joined(a.Title) == "" {
			continue
		}
		named := withoutName(q, a.Title, "") != q || withoutName(q, a.App, "") != q || slices.ContainsFunc(apps, func(s string) bool { return strings.EqualFold(s, a.App) })
		if named && !holds(said, a.Title) && !holds(said, a.App) {
			out = append(out, a)
		}
	}
	if len(out) == 0 {
		return nil, "", nil
	}
	have, err := t.connected(ctx)
	if err != nil {
		return nil, "", err
	}
	out = slices.DeleteFunc(out, func(a foundApp) bool { return have[joined(a.Title)] || have[joined(a.App)] })
	// The longest name first, so that "Google Calendar" goes before a "Google" would leave half of it.
	slices.SortStableFunc(out, func(a, b foundApp) int { return cmp.Compare(len(b.Title), len(a.Title)) })
	return out, wrote, nil
}

// connected are the apps the agent's connections are to, by name (joined). A list that can't be read is none.
func (t *Tool) connected(ctx context.Context) (map[string]bool, error) {
	raw, refused, err := t.do(ctx, http.MethodGet, "/v1/accounts/"+url.PathEscape(t.tenant)+"/asked-grants", nil)
	if err != nil {
		return nil, err
	}
	var answer struct {
		Grants []struct {
			Vendor string `json:"vendor"`
			Status string `json:"status"`
		} `json:"grants"`
	}
	have := map[string]bool{}
	if refused != nil || json.Unmarshal(raw, &answer) != nil {
		return have, nil
	}
	for _, g := range answer.Grants {
		if g.Status == "connected" && joined(g.Vendor) != "" {
			have[joined(g.Vendor)] = true
		}
	}
	return have, nil
}

// wordsOf are s's words: its runs of letters and digits, folded, so a name is found however it's written.
func wordsOf(s string) []string {
	return strings.FieldsFunc(strings.ToLower(norm.NFKC.String(s)), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r) })
}

// joined is s's words with nothing between them: "Google Calendar" and googlecalendar are one name.
func joined(s string) string { return strings.Join(wordsOf(s), "") }

// holds says whether the joined text said has name in it. A language may write a name with no space around it, so any place counts.
func holds(said, name string) bool {
	n := joined(name)
	return n != "" && strings.Contains(said, n)
}

// withoutName is q without name, wherever q has it as whole words; q as it was when it hasn't. A word of the name that the
// person wrote themself stays (wrote): somebody who says "a file in my Drive" gets "drive upload file" looked for, and not
// "upload file", which finds no app that holds files.
func withoutName(q, name, wrote string) string {
	n := wordsOf(name)
	if len(n) == 0 {
		return q
	}
	has, out := wordsOf(q), []string{}
	cut := false
	for i := 0; i < len(has); {
		if i+len(n) <= len(has) && slices.Equal(has[i:i+len(n)], n) {
			for _, w := range n {
				if wroteWord(wrote, w) {
					out = append(out, w)
				}
			}
			i, cut = i+len(n), true
			continue
		}
		out = append(out, has[i])
		i++
	}
	if !cut {
		return q
	}
	return strings.Join(out, " ")
}

// wroteWord says whether the person wrote word: as a word of theirs, or inside one of a language that puts no space
// around it (Driveに).
func wroteWord(wrote, word string) bool {
	return slices.ContainsFunc(wordsOf(wrote), func(w string) bool {
		return w == word || strings.Contains(w, word) && strings.ContainsFunc(w, func(r rune) bool { return unicode.IsLetter(r) && !unicode.Is(unicode.Latin, r) })
	})
}

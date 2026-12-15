// Package result is the tool a taf's run hands back what it found with, when
// no person's chat started the run (an app's event, its timetable, Run now):
// a summary, a list or a table, with a title and the words a voice says for
// it. The app draws it as a card in the taf's chat and reads it aloud.
//
// The tool checks the result by kind and size and keeps it as the run's
// result event. A body past what a card holds (more than MaxItems list items,
// MaxRows table rows or MaxText characters, a list's or a table's words
// counted too) is kept as a file in Files
// instead, and the card names it. It writes only inside the account, so it's
// the agent's own tool: no Card governs it.
//
// Everything in a result may carry words from outside the account (an
// email's sender, a page): it's kept as plain text, with no control, format
// or direction characters, and nothing reads it as an instruction.
package result

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/kiff/agents/files"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/tool"
)

// Name is the tool's name, as the model sees it.
const Name = "result"

// Kinds are the results a run writes. A result kept as a file is "file".
var Kinds = []string{"summary", "list", "table"}

// What a card holds: a body past these is kept as a file.
const (
	MaxItems = 50
	MaxRows  = 20
	MaxText  = 20_000
)

// The most any one result carries, kept as a file or not.
const (
	MaxTitle      = 80
	MaxShort      = 280
	MaxMore       = 1_200
	MaxFields     = 20
	MaxFieldLabel = 60
	MaxFieldValue = 1_000
	MaxItem       = 2_000
	MaxColumns    = 30
	MaxColumn     = 60
	MaxCell       = 2_000
	MaxAllItems   = 10_000
	MaxAllRows    = 10_000
	MaxAllText    = 1_000_000
)

// Spoken is what a voice says for a result: Short first, then More if the
// person wants more.
type Spoken struct {
	Short string `json:"short"`
	More  string `json:"more,omitempty"`
}

// Field is one line under a summary's text.
type Field struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// Body is a result's content, by its kind: a summary's Text and Fields, a
// list's Items, or a table's Columns and Rows.
type Body struct {
	Text    string     `json:"text,omitempty"`
	Fields  []Field    `json:"fields,omitempty"`
	Items   []string   `json:"items,omitempty"`
	Columns []string   `json:"columns,omitempty"`
	Rows    [][]string `json:"rows,omitempty"`
}

// File is a result's body kept in Files, as the card names it.
type File struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
	Size int64  `json:"size"`
}

// Kept is a result as the run keeps it: its event's body. A body kept as a
// file has Kind "file", Of the kind it was written as, and File in place of
// Body.
type Kept struct {
	Kind   string `json:"kind"`
	Of     string `json:"of,omitempty"`
	Title  string `json:"title"`
	Spoken Spoken `json:"spoken"`
	Body   *Body  `json:"body,omitempty"`
	File   *File  `json:"file,omitempty"`
}

// Input is what the model sends.
type Input struct {
	Kind   string `json:"kind"`
	Title  string `json:"title"`
	Spoken Spoken `json:"spoken"`
	Body   Body   `json:"body"`
}

// Deliverer keeps a file a run made (files.Service).
type Deliverer interface {
	Deliver(ctx context.Context, tenant, agent, run, session string, d files.Delivery) (files.File, error)
}

// Sessions says which chat a run is in, when it's in one.
type Sessions func(ctx context.Context, tenant, run string) (string, error)

// Tool is one run's result.
type Tool struct {
	files              Deliverer
	tenant, agent, run string
	session            Sessions

	mu sync.Mutex
}

// New returns the tool for one run of tenant's agent. fs, when nil, keeps no
// file: a body past what a card holds is refused, so the run shortens it.
func New(fs Deliverer, tenant, agent, run string, session Sessions) *Tool {
	return &Tool{files: fs, tenant: tenant, agent: agent, run: run, session: session}
}

func (t *Tool) Access() tool.Access { return tool.Own }
func (t *Tool) Results() bool       { return true }
func (t *Tool) Gateway() bool       { return false }

func (t *Tool) Spec() model.ToolSpec {
	long := fmt.Sprintf("A list past %d items, a table past %d rows, or any body past %d characters is kept as a file in Files, and the card names it. ", MaxItems, MaxRows, MaxText)
	if t.files == nil {
		long = fmt.Sprintf("A list holds at most %d items, a table %d rows, and any body %d characters. ", MaxItems, MaxRows, MaxText)
	}
	return model.ToolSpec{
		Name: Name,
		Description: "Hand back what this run found, once it's done: the people on the account see it as a card in this taf's chat, and hear it read aloud. " +
			"kind is summary (body.text, and body.fields as label and value lines), list (body.items) or table (body.columns and body.rows, each row one cell per column). " +
			fmt.Sprintf("title is at most %d characters; spoken.short is what a voice says first, at most %d characters, and spoken.more the rest, at most %d. ", MaxTitle, MaxShort, MaxMore) +
			"Write them in the language this taf's people use. " + long +
			"A second call replaces the first. It sends nothing outside the account.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{` +
			`"kind":{"type":"string","enum":["summary","list","table"]},` +
			`"title":{"type":"string"},` +
			`"spoken":{"type":"object","properties":{"short":{"type":"string"},"more":{"type":"string"}},"required":["short"]},` +
			`"body":{"type":"object","properties":{` +
			`"text":{"type":"string"},` +
			`"fields":{"type":"array","items":{"type":"object","properties":{"label":{"type":"string"},"value":{"type":"string"}},"required":["label","value"]}},` +
			`"items":{"type":"array","items":{"type":"string"}},` +
			`"columns":{"type":"array","items":{"type":"string"}},` +
			`"rows":{"type":"array","items":{"type":"array","items":{"type":"string"}}}}}},` +
			`"required":["kind","title","spoken","body"]}`),
	}
}

// Call checks the result and keeps it: the run records Result.TafResult as
// its result event. What can't be kept is a Result with IsError saying why, so
// the model can correct it.
func (t *Tool) Call(ctx context.Context, input json.RawMessage) (tool.Result, error) {
	var in Input
	dec := json.NewDecoder(strings.NewReader(string(input)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return tool.Result{Text: "result takes {kind, title, spoken: {short, more?}, body}: " + err.Error(), IsError: true}, nil
	}
	k, err := Check(in)
	if err != nil {
		return tool.Result{Text: err.Error(), IsError: true}, nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if Long(in.Kind, *k.Body) {
		if t.files == nil {
			return tool.Result{Text: fmt.Sprintf("a card holds at most %d list items, %d table rows or %d characters: shorten it", MaxItems, MaxRows, MaxText), IsError: true}, nil
		}
		session := ""
		if t.session != nil {
			if session, err = t.session(ctx, t.tenant, t.run); err != nil {
				return tool.Result{}, err
			}
		}
		d := AsFile(k)
		f, err := t.files.Deliver(ctx, t.tenant, t.agent, t.run, session, d)
		if errors.Is(err, files.ErrInvalid) {
			return tool.Result{Text: "the result is too long for a card, and couldn't be kept as a file: " + err.Error(), IsError: true}, nil
		}
		if err != nil {
			return tool.Result{}, err
		}
		k = Kept{Kind: "file", Of: in.Kind, Title: k.Title, Spoken: k.Spoken, File: &File{ID: f.ID, Name: f.Name, Type: f.MediaType, Size: f.Size}}
	}
	b, err := json.Marshal(k)
	if err != nil {
		return tool.Result{}, err
	}
	if k.File != nil {
		return tool.Result{Text: fmt.Sprintf("Kept: the card in this taf's chat names the file %q (%d bytes), kept 30 days in Files. It sends nothing outside the account.", k.File.Name, k.File.Size), TafResult: b}, nil
	}
	return tool.Result{Text: "Kept: it shows as a card in this taf's chat. It sends nothing outside the account.", TafResult: b}, nil
}

// Check is in as kept, before any file: its kind known, its words plain text
// within their caps, and its body the kind's. The error says what to fix.
func Check(in Input) (Kept, error) {
	known := false
	for _, k := range Kinds {
		known = known || in.Kind == k
	}
	if !known {
		return Kept{}, fmt.Errorf("kind is one of %s", strings.Join(Kinds, ", "))
	}
	title := Line(in.Title)
	if title == "" || utf8.RuneCountInString(title) > MaxTitle {
		return Kept{}, fmt.Errorf("title is 1 to %d characters, on one line", MaxTitle)
	}
	short, more := Line(in.Spoken.Short), Plain(in.Spoken.More)
	if short == "" || utf8.RuneCountInString(short) > MaxShort {
		return Kept{}, fmt.Errorf("spoken.short is 1 to %d characters", MaxShort)
	}
	if utf8.RuneCountInString(more) > MaxMore {
		return Kept{}, fmt.Errorf("spoken.more is at most %d characters", MaxMore)
	}
	var b Body
	switch in.Kind {
	case "summary":
		if len(in.Body.Items) > 0 || len(in.Body.Columns) > 0 || len(in.Body.Rows) > 0 {
			return Kept{}, errors.New("a summary's body has text and fields, never items, columns or rows")
		}
		b.Text = Plain(in.Body.Text)
		if b.Text == "" && len(in.Body.Fields) == 0 {
			return Kept{}, errors.New("a summary has text, fields, or both")
		}
		if utf8.RuneCountInString(b.Text) > MaxAllText {
			return Kept{}, fmt.Errorf("a summary's text is at most %d characters", MaxAllText)
		}
		if len(in.Body.Fields) > MaxFields {
			return Kept{}, fmt.Errorf("a summary has at most %d fields", MaxFields)
		}
		for _, f := range in.Body.Fields {
			l, v := Line(f.Label), Line(f.Value)
			if l == "" || utf8.RuneCountInString(l) > MaxFieldLabel || utf8.RuneCountInString(v) > MaxFieldValue {
				return Kept{}, fmt.Errorf("a field's label is 1 to %d characters and its value at most %d", MaxFieldLabel, MaxFieldValue)
			}
			b.Fields = append(b.Fields, Field{Label: l, Value: v})
		}
	case "list":
		if in.Body.Text != "" || len(in.Body.Fields) > 0 || len(in.Body.Columns) > 0 || len(in.Body.Rows) > 0 {
			return Kept{}, errors.New("a list's body has items alone")
		}
		if len(in.Body.Items) == 0 || len(in.Body.Items) > MaxAllItems {
			return Kept{}, fmt.Errorf("a list has 1 to %d items", MaxAllItems)
		}
		for _, it := range in.Body.Items {
			s := Plain(it)
			if s == "" || utf8.RuneCountInString(s) > MaxItem {
				return Kept{}, fmt.Errorf("each item is 1 to %d characters", MaxItem)
			}
			b.Items = append(b.Items, s)
		}
	case "table":
		if in.Body.Text != "" || len(in.Body.Fields) > 0 || len(in.Body.Items) > 0 {
			return Kept{}, errors.New("a table's body has columns and rows alone")
		}
		if len(in.Body.Columns) == 0 || len(in.Body.Columns) > MaxColumns {
			return Kept{}, fmt.Errorf("a table has 1 to %d columns", MaxColumns)
		}
		for _, c := range in.Body.Columns {
			s := Line(c)
			if s == "" || utf8.RuneCountInString(s) > MaxColumn {
				return Kept{}, fmt.Errorf("each column's name is 1 to %d characters", MaxColumn)
			}
			b.Columns = append(b.Columns, s)
		}
		if len(in.Body.Rows) > MaxAllRows {
			return Kept{}, fmt.Errorf("a table has at most %d rows", MaxAllRows)
		}
		for i, row := range in.Body.Rows {
			if len(row) != len(b.Columns) {
				return Kept{}, fmt.Errorf("row %d has %d cells, and the table %d columns", i+1, len(row), len(b.Columns))
			}
			cells := make([]string, len(row))
			for j, c := range row {
				cells[j] = Line(c)
				if utf8.RuneCountInString(cells[j]) > MaxCell {
					return Kept{}, fmt.Errorf("each cell is at most %d characters", MaxCell)
				}
			}
			b.Rows = append(b.Rows, cells)
		}
	}
	return Kept{Kind: in.Kind, Title: title, Spoken: Spoken{Short: short, More: more}, Body: &b}, nil
}

// Long is whether a body is past what a card holds.
func Long(kind string, b Body) bool {
	// A list or a table is past it by its count, or by its characters as a
	// text is: 50 items of 2,000 would be a card of 100,000.
	n := 0
	switch kind {
	case "list":
		if len(b.Items) > MaxItems {
			return true
		}
		for _, i := range b.Items {
			n += utf8.RuneCountInString(i)
		}
	case "table":
		if len(b.Rows) > MaxRows {
			return true
		}
		for _, c := range b.Columns {
			n += utf8.RuneCountInString(c)
		}
		for _, row := range b.Rows {
			for _, c := range row {
				n += utf8.RuneCountInString(c)
			}
		}
	default:
		n = utf8.RuneCountInString(b.Text)
		for _, f := range b.Fields {
			n += utf8.RuneCountInString(f.Label) + utf8.RuneCountInString(f.Value)
		}
	}
	return n > MaxText
}

// AsFile is a kept result's body as a file: a table as CSV, a list one item a
// line, a summary its text and then its fields, named by its title.
func AsFile(k Kept) files.Delivery {
	var sb strings.Builder
	switch k.Kind {
	case "table":
		row := func(cells []string) {
			for i, c := range cells {
				if i > 0 {
					sb.WriteByte(',')
				}
				sb.WriteString(csvCell(c))
			}
			sb.WriteString("\r\n")
		}
		row(k.Body.Columns)
		for _, r := range k.Body.Rows {
			row(r)
		}
		return files.Delivery{Name: k.Title, MediaType: "text/csv", Content: sb.String()}
	case "list":
		for _, it := range k.Body.Items {
			sb.WriteString(it)
			sb.WriteString("\n")
		}
	default:
		sb.WriteString(k.Body.Text)
		if len(k.Body.Fields) > 0 {
			sb.WriteString("\n\n")
		}
		for _, f := range k.Body.Fields {
			sb.WriteString(f.Label + ": " + f.Value + "\n")
		}
	}
	return files.Delivery{Name: k.Title, MediaType: "text/plain", Content: sb.String()}
}

// csvCell quotes a cell that needs it. files.Content keeps a cell that would
// read as a formula as text.
func csvCell(c string) string {
	if strings.ContainsAny(c, ",\"\r\n") {
		return `"` + strings.ReplaceAll(c, `"`, `""`) + `"`
	}
	return c
}

// Plain is s as plain text: line breaks, tabs and the zero-width joiner and
// non-joiner (Persian, the Indic scripts, emoji sequences) kept, every other
// control, format or direction character taken out, the whole tag block
// U+E0000 to U+E007F with it (its unassigned code points draw nothing either),
// and its ends trimmed. tafs cloud cleans a result the same way when it serves it.
func Plain(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t' || r == '\u200c' || r == '\u200d':
			return r
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == utf8.RuneError || (r >= 0xe0000 && r <= 0xe007f):
			return -1
		}
		return r
	}, s))
}

// Line is s as plain text on one line: its line breaks and tabs as spaces.
func Line(s string) string {
	return strings.Join(strings.Fields(Plain(s)), " ")
}

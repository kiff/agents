package agent

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/kiff/agents/tool"
)

// Disclosure is the line every call that writes to someone outside the
// company carries first, saying an AI agent wrote it, and for whom. The
// runtime puts it in the call, so it never depends on the model remembering
// (Eval 42193895936: a dispute's evidence went to the card network without
// it).
type Disclosure struct {
	// Line is the sentence as sent: "Written by an AI agent for the company."
	Line string `json:"line"`
	// Lines, when set, is the same sentence in other languages, by ISO 639-1
	// code ("es": "Escrito por un agente de IA para la empresa."): the
	// disclosure goes in the language of the text it heads when one of these
	// is in it, and as Line otherwise.
	Lines map[string]string `json:"lines,omitempty"`
	// In is where it goes: for each tool that writes outside, the free-text
	// fields of its input, by dotted path, with "[]" after a list
	// ("content[].value"). Each one a call carries words in starts with it; the first the tool takes is where it goes alone
	// when a call carries none of them.
	In []DisclosureIn `json:"in"`
	// After is what a credit's line followed (registry Definition.Credit):
	// checked and kept for a definition that still names one. Nothing is put
	// after the disclosure any more.
	After string `json:"after,omitempty"`
}

// DisclosureIn is one tool's place for the line: Tool by its name, with or
// without the part KIFF adds to it for a connection; Fields by dotted path.
// Fallback, by dotted path too, is where it goes only when a call carries
// none of Fields as text and has no parent for the first of them: a mail's
// subject, when the line belongs in its body but a call sends no body. With
// a body there, the line never goes in the fallback.
type DisclosureIn struct {
	Tool     string   `json:"tool"`
	Fields   []string `json:"fields"`
	Fallback []string `json:"fallback,omitempty"`
}

// MaxDisclosureLine bounds the line: one sentence.
const MaxDisclosureLine = 300

// MaxDisclosureLines bounds Lines: the languages the apps speak (48 leaves room to grow), not a dictionary.
const MaxDisclosureLines = 48

// languageCode is an ISO 639-1 code, as Lines keys it.
var languageCode = regexp.MustCompile(`^[a-z]{2}$`)

// Check reports what's wrong with d, if anything.
func (d *Disclosure) Check() error {
	if d == nil {
		return nil
	}
	if strings.TrimSpace(d.Line) == "" || len(d.Line) > MaxDisclosureLine || strings.ContainsAny(d.Line, "\n\r") {
		return fmt.Errorf("a disclosure's line is one sentence of 1 to %d bytes", MaxDisclosureLine)
	}
	if d.After != "" && (len(d.After) > MaxDisclosureLine || strings.ContainsAny(d.After, "\n\r")) {
		return fmt.Errorf("a disclosure's after is one sentence of at most %d bytes", MaxDisclosureLine)
	}
	if len(d.Lines) > MaxDisclosureLines {
		return fmt.Errorf("a disclosure has its line in at most %d other languages", MaxDisclosureLines)
	}
	for code, l := range d.Lines {
		if !languageCode.MatchString(code) {
			return fmt.Errorf("a disclosure's lines are keyed by a two-letter language code, not %q", code)
		}
		if strings.TrimSpace(l) == "" || len(l) > MaxDisclosureLine || strings.ContainsAny(l, "\n\r") {
			return fmt.Errorf("a disclosure's line in %s is one sentence of 1 to %d bytes", code, MaxDisclosureLine)
		}
	}
	if len(d.In) == 0 {
		return errors.New("a disclosure names the tools it goes in")
	}
	for _, in := range d.In {
		if in.Tool == "" || len(in.Fields) == 0 {
			return errors.New("a disclosure's tool has a name and at least one field")
		}
		for _, f := range append(slices.Clone(in.Fields), in.Fallback...) {
			for _, part := range strings.Split(f, ".") {
				if part == "" {
					return fmt.Errorf("a disclosure's field is a dotted path, not %q", f)
				}
			}
		}
	}
	return nil
}

// fields is where the line goes in a call of tool, or nil when it goes in
// none: a tool named as given, or with one word of KIFF's for a connection
// after it or a vendor's before it ("update_dispute_k3f9",
// "stripe_update_dispute"); never another tool whose name only starts the
// same ("send_test_mode_off" for "send", #352). Failing that, a tool whose
// name at its vendor is exactly as given: vendor is that name as KIFF's
// gateway lists it from its record of the approved connection
// (dev.kiff/vendor_tool), never a call's input or the model's words, so a
// door bot's post (SLACKBOT_SEND_MESSAGE) carries the line whatever name its
// connection was given ("connector_…_k3f9", "post_to_slack"). No word is
// taken around a vendor's name; "" matches none.
func (d *Disclosure) fields(tool, vendor string) []string {
	if in := d.entry(tool, vendor); in != nil {
		return in.Fields
	}
	return nil
}

// entry is the tool's place for the line, as fields matches it, or nil.
func (d *Disclosure) entry(tool, vendor string) *DisclosureIn {
	if d == nil {
		return nil
	}
	for i, in := range d.In {
		after, isAfter := strings.CutPrefix(tool, in.Tool+"_")
		before, isBefore := strings.CutSuffix(tool, "_"+in.Tool)
		if tool == in.Tool || isAfter && word(after) || isBefore && word(before) {
			return &d.In[i]
		}
	}
	if vendor == "" {
		return nil
	}
	for i, in := range d.In {
		if vendor == in.Tool {
			return &d.In[i]
		}
	}
	return nil
}

// vendorOf is t's name at its vendor when KIFF's gateway lists one for it,
// through any wrapper (tool.VendorOf), "" otherwise: only a gateway tool's,
// so no tool of the agent's own can name itself into or out of the
// disclosure.
func vendorOf(t tool.Tool) string { return tool.VendorOf(t) }

// word is one lowercase word of letters and digits, at most 16: a
// connection's part or a vendor's name, never more of a tool's name.
func word(s string) bool {
	if s == "" || len(s) > 16 {
		return false
	}
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}

// textField is one of a call's fields that carries text: its name, its text as it was, and how to write it.
type textField struct {
	name, was string
	put       func(string)
	// line: a one-line field (a fallback such as a subject), where the line is followed by a space, never a blank line.
	line bool
}

// html says whether the field is a message's html part: its name says so
// ("html", "body_html", "htmlBody"), or its text is a whole html document.
func (f textField) html() bool {
	if strings.Contains(strings.ToLower(f.name), "html") {
		return true
	}
	t := strings.ToLower(strings.TrimLeft(f.was, space))
	return strings.HasPrefix(t, "<!doctype") || strings.HasPrefix(t, "<html")
}

// First is input as the call sends it, with the line first in each of the
// tool's fields the call carries words in, or in the first it carries as text
// when none has any, or as the first field the tool takes when the call
// carries its parent and none of them. One sent empty beside words stays
// empty. That's the AI disclosure's place:
// whoever reads the message, in whichever of its parts they're shown (a text
// body or its html), reads first that an AI agent wrote it, and for whom (AI
// Act Art. 50(1); the Commission's guidelines show the label at the top). The
// line is in the message's language when Lines has it, read from all the
// fields together, so its parts say the same line. It is said once in each
// field: one the model wrote anywhere in it, in any language, is taken out
// first. Unchanged when that changes nothing, when the call carries none of
// the fields nor the first's parent, and for any other tool. vendor is the
// tool's name at its vendor as KIFF's gateway lists it (fields), "" for none.
// A call with none of the fields gets the first only when schema, the tool's
// own input schema, has it (takes), or takes words elsewhere (takesWords): a
// payment that takes an amount alone tells nobody anything, and KIFF refuses a
// call with an argument the tool doesn't list. A tool that does take words, with
// the line named for a field it hasn't, still gets it there, so KIFF refuses the
// call: words never go out with the line left off in silence.
func (d *Disclosure) First(tool, vendor string, schema, input json.RawMessage) json.RawMessage {
	in := d.entry(tool, vendor)
	if in == nil || len(in.Fields) == 0 {
		return input
	}
	paths := in.Fields
	dec := json.NewDecoder(bytes.NewReader(input))
	dec.UseNumber() // an amount stays as the model wrote it
	var call map[string]any
	if dec.Decode(&call) != nil || call == nil {
		return input
	}
	var texts []textField // the tool's fields the call carries as text, in order
	for _, path := range paths {
		texts = append(texts, textsAt(call, path)...)
	}
	changed := false
	if len(texts) == 0 {
		// The first that the tool takes, or the first when it takes none of them. Never made inside a list: what else an
		// item of it needs isn't known.
		alone := func(p string) bool { return !strings.Contains(p, "[]") }
		at := slices.IndexFunc(paths, func(p string) bool { return alone(p) && takes(schema, p) })
		if at < 0 {
			at = max(0, slices.IndexFunc(paths, alone))
		}
		first := paths[at]
		parent, last := parentOf(call, first)
		if parent != nil && !strings.Contains(first, "[]") && (takes(schema, first) || takesWords(schema)) {
			parent[last], changed = d.Line, true
		} else {
			// No body to carry it, nor a place to make one in: the fallback fields the call carries as text (a
			// mail's subject), so a write to someone outside never leaves without the line.
			for _, path := range in.Fallback {
				for _, f := range textsAt(call, path) {
					f.line = true
					texts = append(texts, f)
				}
			}
			if len(texts) == 0 {
				return input
			}
		}
	}
	lines := d.lines()
	rest := make([]string, len(texts)) // each field's text without the line
	for i, f := range texts {
		rest[i] = strings.TrimLeft(without(f.was, lines), space)
	}
	line := d.lineFor(strings.Join(rest, "\n\n"))
	blank := func(s string) bool { return strings.TrimSpace(s) == "" }
	words := slices.ContainsFunc(rest, func(s string) bool { return !blank(s) })
	for i, f := range texts {
		next := line
		switch {
		case blank(rest[i]) && (words || i > 0):
			// Sent empty beside words, or beside another sent empty: the line never stands in for what isn't there, a mail's
			// subject say, which its owner would then read as the one that goes.
			next = rest[i]
		case f.html():
			next = withHTMLLine(rest[i], line)
		case f.line && !blank(rest[i]):
			next += " " + rest[i]
		case !blank(rest[i]):
			next += "\n\n" + rest[i]
		}
		if next != f.was {
			f.put(next)
			changed = true
		}
	}
	if !changed {
		return input
	}
	// As the model wrote it: no HTML escapes, which change the text sent but not its value (#352).
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if enc.Encode(call) != nil {
		return input
	}
	return bytes.TrimRight(out.Bytes(), "\n")
}

// lines is the line in every language it has, each also as html writes it
// ("&amp;" for "&") and as an html part's paragraph of its own (htmlLine),
// longest first so none is taken out as part of another.
func (d *Disclosure) lines() []string {
	var out []string
	for _, l := range append([]string{d.Line}, slices.Collect(maps.Values(d.Lines))...) {
		if l = strings.TrimSpace(l); l == "" {
			continue
		}
		out = append(out, l, html.EscapeString(l), "<p>"+l+"</p>", htmlLine(l))
	}
	slices.SortFunc(out, func(a, b string) int { return cmp.Or(len(b)-len(a), strings.Compare(a, b)) })
	return slices.Compact(out)
}

// lineFor is the line for a text: in its language when Lines has it, Line otherwise.
func (d *Disclosure) lineFor(text string) string {
	if l, ok := d.Lines[language(text)]; ok {
		return l
	}
	return d.Line
}

// space is what separates a line from the text around it.
const space = " \t\r\n"

// htmlLine is the line as an html part shows it: a paragraph of its own,
// escaped, so it never runs into the message's first sentence.
func htmlLine(line string) string { return "<p>" + html.EscapeString(line) + "</p>" }

// beforeContent are the tags the line goes just after in an html part, in
// order of preference: inside its body; else after its head, its html tag or
// its doctype. Text before a doctype would put a browser in quirks mode.
var beforeContent = []*regexp.Regexp{
	regexp.MustCompile(`(?i)<body\b[^>]*>`),
	regexp.MustCompile(`(?i)</head\s*>`),
	regexp.MustCompile(`(?i)<html\b[^>]*>`),
	regexp.MustCompile(`(?i)^<!doctype[^>]*>`),
}

// withHTMLLine is an html part with the line first in what it shows.
func withHTMLLine(text, line string) string {
	p := htmlLine(line)
	for _, re := range beforeContent {
		if at := re.FindStringIndex(text); at != nil {
			return text[:at[1]] + p + text[at[1]:]
		}
	}
	return p + text
}

// without is text with each of lines taken out wherever it is, with the space
// around it: one that starts or ends the text takes the space after or before
// it, and one between two runs of space leaves the longer. One in a quote of
// an earlier message stays (quoted). The rest of the text is as it was, so a
// text with none of them is unchanged.
func without(text string, lines []string) string {
	for _, l := range lines {
		if l == "" {
			continue
		}
		for from := 0; ; {
			j := strings.Index(text[from:], l)
			if j < 0 {
				break
			}
			i := from + j
			if quoted(text, i) {
				from = i + len(l)
				continue
			}
			from = 0
			before, after := text[:i], text[i+len(l):]
			head, tail := strings.TrimRight(before, space), strings.TrimLeft(after, space)
			switch gap, gapAfter := before[len(head):], after[:len(after)-len(tail)]; {
			case head == "":
				text = tail
			case tail == "":
				text = head
			default:
				if len(gapAfter) > len(gap) {
					gap = gapAfter
				}
				text = head + gap + tail
			}
		}
	}
	return text
}

// quoted says whether the text at i is in a quote of an earlier message: on a
// line that starts with ">", or inside an html blockquote, nested ones
// counted, so text after an inner quote closes is still in the outer one. A
// quote is the earlier message as it was sent, its line included.
func quoted(text string, i int) bool {
	start := strings.LastIndexByte(text[:i], '\n') + 1
	if strings.HasPrefix(strings.TrimLeft(text[start:i], " \t"), ">") {
		return true
	}
	lower := strings.ToLower(text[:i])
	return strings.Count(lower, "<blockquote") > strings.Count(lower, "</blockquote")
}

// takes says whether a tool with this input schema takes the field at path: no
// only when the schema lists the fields at some step and leaves the path's out,
// so a schema that can't be read, or says nothing of its fields, takes it.
func takes(schema json.RawMessage, path string) bool {
	for _, part := range strings.Split(path, ".") {
		var s struct {
			Properties           map[string]json.RawMessage `json:"properties"`
			AdditionalProperties json.RawMessage            `json:"additionalProperties"`
		}
		if json.Unmarshal(schema, &s) != nil {
			return true
		}
		next, listed := s.Properties[part]
		if !listed {
			return len(s.Properties) == 0 && string(s.AdditionalProperties) != "false"
		}
		schema = next
	}
	return true
}

// takesWords says whether a tool with this input schema takes free text
// anywhere: a string with no list of values and no format, at any depth, but for
// the arguments KIFF adds to every tool, which never reach the app. A schema
// that can't be read does.
func takesWords(schema json.RawMessage) bool {
	var s struct {
		Type       any                        `json:"type"`
		Enum       []any                      `json:"enum"`
		Format     string                     `json:"format"`
		Properties map[string]json.RawMessage `json:"properties"`
		Items      json.RawMessage            `json:"items"`
	}
	if json.Unmarshal(schema, &s) != nil {
		return true
	}
	types, _ := s.Type.([]any)
	if (s.Type == "string" || slices.Contains(types, any("string"))) && len(s.Enum) == 0 && s.Format == "" {
		return true
	}
	for name, p := range s.Properties {
		if !strings.HasPrefix(name, "kiff_") && takesWords(p) {
			return true
		}
	}
	return len(s.Items) > 0 && takesWords(s.Items)
}

// textsAt are the texts of call at path, in order. A part that ends in "[]" is a list, and its texts are those of each item
// ("content[].value", "notes[]"): whoever gets a message in parts is shown one of them, so each has the line.
func textsAt(call map[string]any, path string) []textField {
	part, rest, more := strings.Cut(path, ".")
	name, list := strings.CutSuffix(part, "[]")
	at, put := []any{call[name]}, func(_ int, s string) { call[name] = s }
	if items, ok := call[name].([]any); ok && list {
		at, put = items, func(i int, s string) { items[i] = s }
	} else if _, ok := call[name].(string); ok && list {
		more = false // words where a list of parts was looked for: they're the message all the same
	}
	var out []textField
	for i, v := range at {
		switch v := v.(type) {
		case map[string]any:
			if more {
				out = append(out, textsAt(v, rest)...)
			}
		case string:
			if !more {
				out = append(out, textField{name: name, was: v, put: func(s string) { put(i, s) }})
			}
		}
	}
	return out
}

// parentOf is the object holding path's last part in call, and that part;
// nil when an object on the way isn't there.
func parentOf(call map[string]any, path string) (map[string]any, string) {
	parts := strings.Split(path, ".")
	at := call
	for _, p := range parts[:len(parts)-1] {
		next, ok := at[p].(map[string]any)
		if !ok {
			return nil, ""
		}
		at = next
	}
	return at, parts[len(parts)-1]
}

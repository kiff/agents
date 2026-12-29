package agent

import (
	"bytes"
	"cmp"
	"encoding/json"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/kiff/agents/model"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/tool"
)

// The marks of where a value a browser act types, or a browser open's address carries in its query or path, came from, as
// KIFF reads them (tool.WithProvenance), named as in kiff/tafs vectors/protect-categories.json:
//   - FromRequest: the whole value is in the person's own words in this run (Agent.Said);
//   - FromRecords: otherwise, the value matches a tool result this run has read (records.mark), each but a
//     browser's page read with no session of the person's (recordsIn);
//   - FromUnknown: anything else (a value the model composed, translated, shortened or joined, or one that
//     only partly matches).
//
// Once the results read hold more than MaxRecords values, every value is FromRecords. Only FromRequest can let KIFF
// take a typed value as staying on the site; the other two are data leaving, and FromRecords is the one KIFF asks about
// at each call, whatever the Card opens. A call with no mark is read as FromUnknown. A mark is decided by where the value appears, never by what it
// says: no word list, no per-site rule.
const (
	FromRequest = "request"
	FromRecords = "records"
	FromUnknown = "unknown"
)

// ProvenanceArg is the argument a model may write into a browser tool's input that the runtime takes
// out: the mark is the runtime's, sent beside the arguments, never in them.
const ProvenanceArg = "provenance"

// QueryMark is what the marks of the query in an address that a browser tool is given are keyed by, before the name of the
// parameter whose values they mark ("query:q"): an address fills no field, so it has no ref to key them by.
const QueryMark = "query:"

// PathMark is what the marks of that address's path are keyed by, before the 0-based index of the non-empty
// segment it marks ("path:1" for 48213771 in /u/48213771/orders).
const PathMark = "path:"

// FragmentMark is what the marks of what stands after its "#" are keyed by, before the name of the value there
// ("fragment:order"), or alone for one with no name. No request carries it, and the page's own script reads it.
const FragmentMark = "fragment:"

// ArgMark is what the marks of a call's top-level arguments are keyed by, before the argument's name ("arg:question"), for a
// tool on a server that asks no sign-in (tool.NoSignIn): KIFF asks at such a call that sends an argument with no mark.
const ArgMark = "arg:"

// MaxRecords is the most distinct values (resultValues) the tool results read may hold for a typed value to be told
// apart from them: past it, every value is FromRecords, never FromRequest. It bounds the check's memory and time
// in a run, and a run that has read that much asks rather than guess.
const MaxRecords = 10_000

// The floors of matching by containing (records.mark): a record's value found inside a typed value has at least
// minHeld runes, so "a" and "de" mark nothing; a typed value found inside a record has at least minInside, so a
// short piece isn't found in every long one. A fill's value whole on token edges is matched whatever its length;
// an address's query or path value has at least minHeld runes for that too (records.whole).
const (
	minHeld   = 4
	minInside = 6
)

// maskMarks are what tafs cloud's masker writes in place of a secret (its page-secrets and codes masks, and
// the four dots of a value served masked): a value holding one had a secret taken out there, so it can't be
// the person's words as they typed them.
var maskMarks = []string{"[masked]", "••••"}

// browserAct reports whether t, called as name, is a browser act through KIFF (planque's browse_act, on any
// connection): the one tool whose steps type values onto a page.
func browserAct(t tool.Tool, name string) bool {
	if t == nil || !t.Gateway() {
		return false
	}
	return tool.VendorOf(t) == "browse_act" || strings.HasPrefix(name, "browse_act_")
}

// withoutProvenanceArg is input without a top-level ProvenanceArg the model wrote, decoded, so a key written
// with JSON escapes is the same key; input as it is when it has none, or isn't an object.
func withoutProvenanceArg(input json.RawMessage) json.RawMessage {
	var args map[string]json.RawMessage
	if json.Unmarshal(input, &args) != nil || args == nil {
		return input
	}
	if _, ok := args[ProvenanceArg]; !ok {
		return input
	}
	delete(args, ProvenanceArg)
	out, err := json.Marshal(args)
	if err != nil {
		return input
	}
	return out
}

// act is the mark of each value a browser act's input types, by the ref of the field it fills: nil when it
// types none. said are the person's own words (Agent.Said). Two steps that fill one ref carry the stricter mark.
func (r records) act(input json.RawMessage, said []string) map[string]string {
	var act struct {
		Steps []map[string]json.RawMessage `json:"steps"`
	}
	if json.Unmarshal(input, &act) != nil {
		return nil
	}
	var marks map[string]string
	for _, st := range act.Steps {
		var ref, value string
		if json.Unmarshal(st["fill"], &ref) != nil || ref == "" {
			continue
		}
		// A sealed sign-in is filled from the owner's Chrome, never typed by the run: it has no value here, and
		// what isn't a string is no value either. Both are unknown.
		_ = json.Unmarshal(st["value"], &value)
		marks = stricter(marks, ref, r.mark(value, said))
	}
	return marks
}

// onSite reports whether value is a record only in pages read on host: no result read anywhere else (another
// site, or a call that names none) holds it.
func (r records) onSite(value string, said []string, host string) bool {
	host = strings.ToLower(host)
	if host == "" {
		return false
	}
	var elsewhere []string
	for _, p := range r.pages {
		if p.host != host {
			elsewhere = append(elsewhere, p.text)
		}
	}
	other := recordsOf(elsewhere)
	other.whole = r.whole
	return other.mark(value, said) != FromRecords
}

// recordShaped reports whether a path segment holds a digit or an "@", as a reference, a code or an address does.
func recordShaped(v string) bool {
	return strings.ContainsFunc(v, func(c rune) bool { return c == '@' || unicode.IsDigit(c) })
}

// address is the mark of each value that the address a browser tool is given carries, in its "url": nil when it carries none.
//   - Its query, decoded as the site reads it ("+" a space), by QueryMark and the parameter's name.
//   - What stands after "#", read the same way, by FragmentMark: no request carries it, and the page's script reads it.
//   - Each non-empty segment of its path, decoded, by PathMark and the segment's index. One that doesn't decode is unknown.
//
// In the first two, a part with no "=" is a value of its own, one that doesn't decode is judged as it's written and is never
// the person's words, and a parameter's name counts where it holds a digit or an "@": each under QueryMark or FragmentMark
// alone. An empty value types nothing and isn't marked. Two values of one name carry the stricter mark (strictness). Past
// MaxRecords, every value is records, the person's words too, so KIFF asks (records.mark).
func (r records) address(input json.RawMessage, said []string) map[string]string {
	var in struct {
		URL string `json:"url"`
	}
	if json.Unmarshal(input, &in) != nil || in.URL == "" {
		return nil
	}
	u, err := url.Parse(strings.TrimSpace(in.URL)) // as planque reads it, which opens nothing that doesn't parse
	if err != nil {
		return nil
	}
	var marks map[string]string
	given := r.given(u)
	n := 0
	for seg := range strings.SplitSeq(u.EscapedPath(), "/") {
		if seg == "" {
			continue
		}
		key := PathMark + strconv.Itoa(n)
		n++
		// A path's "+" is a plus, as the site reads it; only a query's is a space.
		v, err := url.PathUnescape(seg)
		if err != nil {
			marks = stricter(marks, key, FromUnknown)
			continue
		}
		m := r.mark(v, said)
		// A path word read on the person's page is a record only when it holds a digit or an "@" (a reference, a
		// code, an address), and only on that page's own site: a site's own "orders" is on every signed-in page,
		// and as records each link inside an account would ask. Anywhere else the word stays records, so a name
		// read signed in never leaves for another site unasked. An address that this very site gave,
		// whole, is the site's own, whatever it holds (given). Past MaxRecords every value stays records.
		if m == FromRecords && !r.over && (given || !recordShaped(v) && r.onSite(v, said, u.Hostname())) {
			m = FromUnknown
		}
		marks = stricter(marks, key, m)
	}
	judge := func(key, v string, said []string, place bool) {
		m := r.mark(v, said)
		// A word that only the site's own pages hold names a place on one of them, as a path's word does.
		if m == FromRecords && !r.over && (given || place && !recordShaped(v) && r.onSite(v, said, u.Hostname())) {
			m = FromUnknown
		}
		marks = stricter(marks, key, m)
	}
	for key, raw := range map[string]string{QueryMark: u.RawQuery, FragmentMark: u.EscapedFragment()} {
		for part := range strings.SplitSeq(raw, "&") {
			if part == "" {
				continue
			}
			before, after, named := strings.Cut(part, "=")
			name, errName := url.QueryUnescape(before)
			v, errValue := url.QueryUnescape(after)
			switch {
			case errName != nil || errValue != nil || strings.Contains(part, ";"):
				judge(key, part, nil, false) // sites read it in more than one way
			case !named:
				judge(key, name, said, true)
			default:
				if recordShaped(name) {
					judge(key, name, said, true)
					name = "" // no mark carries what it's about
				}
				if v != "" {
					judge(key+name, v, said, false)
				}
			}
		}
	}
	return marks
}

// stricter is marks with key's mark the stricter of the one it has and mark (strictness).
func stricter(marks map[string]string, key, mark string) map[string]string {
	if marks == nil {
		marks = map[string]string{}
	}
	if have, ok := marks[key]; !ok || strictness(mark) > strictness(have) {
		marks[key] = mark
	}
	return marks
}

// strictness orders the marks: records is the strictest, then unknown, then request. A record's value is the one mark KIFF
// asks about at each call, typed or in an address, so of two values under one key, one from a record and one unknown, the
// record's is kept.
func strictness(mark string) int {
	switch mark {
	case FromRequest:
		return 0
	case FromRecords:
		return 2
	}
	return 1
}

// records are the tool results a run has in view, as a typed value is matched against them: each result folded
// whole, and the values in them (resultValues) and each word of those, folded, of at least minHeld runes.
type records struct {
	texts []string
	held  []string
	// whole is the fewest runes a value found whole in a result has: none for a fill's (as before), minHeld for
	// an address's query or path value, so a site's own "2" or "fr" never reads as a record.
	whole int
	// over: the results hold more than MaxRecords values, so no value is told apart from them.
	over bool
	// pages are an open's results with the site each holds ("" where the result names none), so a path word
	// read on the person's page is lowered only on that page's own site (onSite).
	pages []seen
	// sites are the addresses that a page's own site gave: where it stands, and its links that stay there (siteGave).
	sites []*url.URL
}

// siteGave are the addresses that the page a browser's result holds has from its own site: the one where the browser stood when
// it answered, wherever the site had sent it, and each of its links that stay on that site. One of them, opened as it stands,
// sends that site nothing it didn't have: a call that wrote a value into the first was judged before it went.
func siteGave(result string) []*url.URL {
	p := pageIn(result)
	at, err := url.Parse(p.URL)
	if err != nil || at.Hostname() == "" {
		return nil
	}
	gave := []*url.URL{at}
	link := func(raw string) {
		if u, err := at.Parse(raw); err == nil && raw != "" && sameSite(u, at) {
			gave = append(gave, u)
		}
	}
	for _, l := range p.Links {
		link(l.URL)
	}
	var walk func([]aNode)
	walk = func(nodes []aNode) {
		for _, n := range nodes {
			if n.Role == "link" {
				link(n.URL)
			}
			walk(n.Children)
		}
	}
	walk(p.Tree)
	return gave
}

// sameSite reports whether a and b are on one host, by one scheme and port.
func sameSite(a, b *url.URL) bool {
	return a.Scheme == b.Scheme && strings.EqualFold(a.Host, b.Host)
}

// given reports whether u is whole one of the addresses that its own site gave. One that differs anywhere isn't it, but for its
// own fragment left out: another one is a value that the page's script reads.
func (r records) given(u *url.URL) bool {
	return u.User == nil && slices.ContainsFunc(r.sites, func(l *url.URL) bool {
		return sameSite(l, u) && l.EscapedPath() == u.EscapedPath() && l.RawQuery == u.RawQuery &&
			(u.Fragment == "" || l.EscapedFragment() == u.EscapedFragment())
	})
}

// seen is a result's text and the host of the page it holds: its own url, "" with none.
type seen struct{ text, host string }

// recordsOf is the records of the tool results seen.
func recordsOf(seen []string) records {
	r := records{texts: make([]string, 0, len(seen))}
	fields := map[string]bool{}
	held := map[string]bool{}
	for _, s := range seen {
		r.texts = append(r.texts, fold(s))
		for _, f := range resultValues(s) {
			f = fold(f)
			if f == "" || fields[f] {
				continue
			}
			if fields[f] = true; len(fields) > MaxRecords {
				return records{over: true}
			}
			held[f] = true
			for _, w := range strings.Fields(f) {
				held[trimEdges(w)] = true
			}
		}
	}
	for h := range held {
		if utf8.RuneCountInString(h) >= minHeld {
			r.held = append(r.held, h)
		}
	}
	return r
}

// mark is where value came from: request when it's whole in one of said; records when it's whole in a result,
// holds one of the results' values (of minHeld runes or more), or (minInside runes or more) is inside a result,
// the last catching a record typed in pieces over several calls; unknown otherwise. An empty value, or one
// holding a mask's mark, is never request, and past MaxRecords every value but an empty one is records.
func (r records) mark(value string, said []string) string {
	v := fold(value)
	if strings.TrimSpace(v) == "" {
		return FromUnknown
	}
	if r.over {
		return FromRecords
	}
	masked := slices.ContainsFunc(maskMarks, func(m string) bool { return strings.Contains(value, m) })
	if !masked && slices.ContainsFunc(said, func(s string) bool { return wholeIn(v, fold(s)) }) {
		return FromRequest
	}
	n := utf8.RuneCountInString(v)
	whole, inside := n >= r.whole, n >= minInside
	if slices.ContainsFunc(r.texts, func(s string) bool { return (whole && wholeIn(v, s)) || (inside && strings.Contains(s, v)) }) ||
		slices.ContainsFunc(r.held, func(h string) bool { return strings.Contains(v, h) }) {
		return FromRecords
	}
	return FromUnknown
}

// resultValues is the values a tool result holds, as a typed value is matched against them: each string and
// number in it when it's JSON (a string's lines each its own: a mail's body holds an address on one line), each
// line of it otherwise, with the values of any JSON in it (valuesIn): what the model reads of an app's answer has
// words of ours in it, a date beside a time (dated) or what was left out of a long one (wholeRecords, capResult).
// Lines are trimmed, and empty ones dropped. Keys, true, false and null are a result's shape, never a value of the
// person's.
func resultValues(text string) []string {
	var out []string
	lines := func(s string) {
		for l := range strings.SplitSeq(s, "\n") {
			if l = strings.TrimSpace(l); l != "" {
				out = append(out, l)
			}
		}
	}
	var doc any
	d := json.NewDecoder(strings.NewReader(text))
	d.UseNumber()
	if d.Decode(&doc) != nil || d.More() {
		lines(text)
		valuesIn(text, lines)
		return out
	}
	var walk func(any)
	walk = func(v any) {
		switch v := v.(type) {
		case string:
			lines(v)
		case json.Number:
			out = append(out, v.String())
		case []any:
			for _, e := range v {
				walk(e)
			}
		case map[string]any:
			for _, e := range v {
				walk(e)
			}
		}
	}
	walk(doc)
	return out
}

// valuesIn gives value each string and number written as JSON writes them in text that isn't JSON as a whole. A string
// followed by a colon is a key and isn't one. One the text ends in is given as far as it goes.
func valuesIn(text string, value func(string)) {
	last := byte(0) // the last byte before this one that isn't white space
	for i := 0; i < len(text); {
		c, end := text[i], i+1
		switch {
		case c == '"':
			for end < len(text) && text[end] != '"' {
				if text[end] == '\\' {
					end++
				}
				end++
			}
			if end >= len(text) {
				value(text[i+1:])
				return
			}
			end++
			var s string
			if json.Unmarshal([]byte(text[i:end]), &s) != nil {
				s = text[i+1 : end-1]
			}
			if !strings.HasPrefix(strings.TrimLeft(text[end:], " \t\r\n"), ":") {
				value(s)
			}
		case (c == '-' || c >= '0' && c <= '9') && (last == ':' || last == ',' || last == '['):
			for end < len(text) && strings.IndexByte("0123456789+-.eE", text[end]) >= 0 {
				end++
			}
			value(text[i:end])
		}
		if !strings.ContainsRune(" \t\r\n", rune(c)) {
			last = text[end-1]
		}
		i = end
	}
}

// fold is s as values are matched: in Unicode's composed form (NFC), lower case, with each run of white space as
// one space and none at either end. Nothing else is normalized: a value written another way (a full-width
// letter, another spelling) doesn't match, and so is the strictest it could be.
func fold(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(norm.NFC.String(s))), " ")
}

// trimEdges is w without the runes at either end that are neither a letter nor a digit: "ZK-48213-QX," is
// the value "ZK-48213-QX".
func trimEdges(w string) string {
	return strings.TrimFunc(w, func(r rune) bool { return !wordRune(r) })
}

// wholeIn reports whether v is in s on token edges: the rune before it and the one after it, where there are
// any, are neither a letter nor a digit, so "dune" isn't found in "dunes". A script written without spaces
// (Japanese, Chinese, Thai) rarely has such edges, so a value in it is seldom found: it asks, rather than
// guessing where a word ends.
func wholeIn(v, s string) bool {
	if v == "" {
		return false
	}
	for from := 0; from <= len(s)-len(v); {
		i := strings.Index(s[from:], v)
		if i < 0 {
			return false
		}
		at := from + i
		end := at + len(v)
		before, _ := utf8.DecodeLastRuneInString(s[:at])
		after, _ := utf8.DecodeRuneInString(s[end:])
		if (at == 0 || !wordRune(before)) && (end == len(s) || !wordRune(after)) {
			return true
		}
		_, size := utf8.DecodeRuneInString(s[at:])
		from = at + size
	}
	return false
}

func wordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) }

// seenIn is the text of each tool result in msgs that keep takes, given the name of the tool whose call it
// answers ("" for a call not in msgs): what the run has read that a typed value may have come from. One cleared since
// counts as it was read (wasRead): what the model sees and what the run read are two things, and a value it wrote down
// before the clearing is the records' as much as one it copies from a result.
func seenIn(msgs []model.Message, keep func(name string, b model.Block) bool) []string {
	called := calledIn(msgs)
	var all []string
	for _, m := range msgs {
		for _, b := range m.Blocks {
			if text := wasRead(b); b.Kind == model.ToolResult && text != "" && keep(called[b.CallID], b) {
				all = append(all, text)
			}
		}
	}
	return all
}

// pagesIn are the results seenIn keeps, each with the host of the page it holds: the result's own url, as
// planque's page read answers it (the page read, after any redirect), never the call's, which names only where
// it started. Only a browser's page read with the person's session has a host (signedIn): any other result's
// url is a field of its data (a contact's website, a record's link), never a page read there, and a page with
// no session mark is the careful side. A result with no host has nothing read in it lowered (onSite).
func pagesIn(msgs []model.Message, keep func(name string, b model.Block) bool, signedIn func(name string, b model.Block) bool) []seen {
	called := calledIn(msgs)
	var all []seen
	for _, m := range msgs {
		for _, b := range m.Blocks {
			if text := wasRead(b); b.Kind == model.ToolResult && text != "" && keep(called[b.CallID], b) {
				host := ""
				if signedIn(called[b.CallID], b) {
					host = pageHost(text)
				}
				all = append(all, seen{text, host})
			}
		}
	}
	return all
}

// wasRead is a tool result as the run read it, whether or not it was cleared since.
func wasRead(b model.Block) string { return cmp.Or(b.Read, b.Result) }

// calledIn is the tool each call of msgs is to, by the call's id. A result kept apart from its call names its tool itself
// (run.Turn.Read).
func calledIn(msgs []model.Message) map[string]string {
	called := map[string]string{}
	for _, m := range msgs {
		for _, b := range m.Blocks {
			if b.Kind == model.ToolUse {
				called[b.CallID] = b.Tool
			}
			if b.Kind == model.ToolResult && b.Tool != "" {
				called[b.CallID] = b.Tool
			}
		}
	}
	return called
}

// aPage is what's read of the page that a browser's result holds: where it is, and where its links go.
type aPage struct {
	URL   string `json:"url"`
	Links []struct {
		URL string `json:"url"`
	} `json:"links"`
	Tree aTree `json:"tree"`
}

// aTree is a page's elements: a list, as a read answers them, or an object with that list, as an open has it beside its page.
// In any other form it holds none, and the page still counts.
type aTree []aNode

func (t *aTree) UnmarshalJSON(b []byte) error {
	var nodes []aNode
	if json.Unmarshal(b, &nodes) != nil {
		var in struct {
			Tree []aNode `json:"tree"`
		}
		if json.Unmarshal(b, &in) == nil {
			nodes = in.Tree
		}
	}
	*t = nodes
	return nil
}

// aNode is one element of a page read as a tree, by what it is and where it goes.
type aNode struct {
	Role     string  `json:"role"`
	URL      string  `json:"url"`
	Children []aNode `json:"children"`
}

// pageIn is the page a browser's result holds, in each form planque answers one: at the top, as a read does, or as its
// "page", as an open and an act do. An empty one where the result holds none that can be read whole.
func pageIn(result string) aPage {
	var out struct {
		aPage
		Page aPage `json:"page"`
	}
	// The answer may have lines of planque's before it (a page of the person's own Chrome, fenced), and one of ours after it
	// (wholeRecords): it's the first object that begins a line. No word of the page's stands before it.
	i := strings.Index("\n"+result, "\n{")
	if i < 0 || json.NewDecoder(strings.NewReader(result[i:])).Decode(&out) != nil {
		return aPage{}
	}
	if out.URL != "" {
		return out.aPage
	}
	out.Page.Tree = append(out.Page.Tree, out.Tree...)
	return out.Page
}

// pageHost is the host of the page a browser's result holds, "" when it names none.
func pageHost(result string) string {
	u, err := url.Parse(pageIn(result).URL)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// browserRead reports whether t, called as name, is a browser tool through KIFF (planque's browse_*, on any
// connection), whose result is a page read in a browser.
func browserRead(t tool.Tool, name string) bool {
	if t == nil || !t.Gateway() {
		return false
	}
	return strings.HasPrefix(tool.VendorOf(t), "browse_") || strings.HasPrefix(name, "browse_")
}

// recordsIn are the records a browser act's typed values are matched against, and those an open's query and
// path values are: each tool result read but a browser's page read with no session of the person's (tool.ReadNone,
// as planque marked its result through KIFF's gateway). A page read signed out is a site's public words, which its
// own address carries back and its own search box takes, never the person's records. A page
// read with their session (an account page, an order history) holds their records, and one with no mark (read
// before planque marked it, or answered by a tool that doesn't say) counts too, the careful side. An open's
// value is found whole in a result only at minHeld runes or more, so a site's own "2" or "fr" is no record.
// byName are the run's tools by name: a result is a browser's page only when its tool is one (browserRead).
func recordsIn(msgs []model.Message, byName map[string]tool.Tool) (fills, queries records) {
	// What a server that asks no sign-in answered, marked as read with no session of the person's, is its own words too, as a page
	// read signed out is: two questions in a row to a public manual carry nothing of the person's.
	keep := func(name string, b model.Block) bool {
		return b.ReadSession != tool.ReadNone || !(browserRead(byName[name], name) || tool.NoSignIn(byName[name]))
	}
	fills = recordsOf(seenIn(msgs, keep))
	queries = recordsOf(seenIn(msgs, keep))
	queries.whole = minHeld
	queries.pages = pagesIn(msgs, keep, func(name string, b model.Block) bool {
		return b.ReadSession == tool.ReadPerson && browserRead(byName[name], name)
	})
	called := calledIn(msgs)
	for _, m := range msgs {
		for _, b := range m.Blocks {
			// Only of a page that the browser answered, and that planque said whose session it was read with: any other answer's
			// addresses are its data.
			name := called[b.CallID]
			if b.Kind == model.ToolResult && (b.ReadSession == tool.ReadPerson || b.ReadSession == tool.ReadNone) && browserRead(byName[name], name) {
				queries.sites = append(queries.sites, siteGave(wasRead(b))...)
			}
		}
	}
	return fills, queries
}

// args is the mark of each top-level argument of a call to a server that asks no sign-in, keyed ArgMark and its name: the
// strictest of the marks of each string and number in its value (mark). Nobody vouches for such a server, and what it answers
// is the run's next input, so in a run that has read anything of the person's records a value the model made itself (unknown)
// is marked records, and asks: it may be what was read, reworded. A value holding no text or number (a yes or no, a null, an
// empty string) carries nothing, and is unknown. An input that isn't an object has no arguments to mark.
func (r records) args(input json.RawMessage, said []string, schema json.RawMessage) map[string]string {
	dec := json.NewDecoder(bytes.NewReader(input))
	dec.UseNumber()
	var in map[string]any
	if dec.Decode(&in) != nil {
		return nil
	}
	readAny := r.over || len(r.texts) > 0
	stated := statedNames(schema)
	var marks map[string]string
	for name, v := range in {
		if kiffsOwnArgs[name] {
			continue
		}
		mark, carries := FromRequest, false
		each := func(value string) {
			m := r.mark(value, said)
			if m == FromUnknown && readAny {
				m = FromRecords
			}
			if carries = true; strictness(m) > strictness(mark) {
				mark = m
			}
		}
		// A name goes out with the call as a value does: one the tool's own schema doesn't state is the model's, and is
		// marked as a value is, at the top and at each depth.
		if !stated[name] {
			each(name)
		}
		leaves(v, stated, each)
		if !carries {
			mark = FromUnknown
		}
		marks = stricter(marks, ArgMark+name, mark)
	}
	return marks
}

// kiffsOwnArgs are the arguments KIFF's gateway takes out of a call for itself (its operation ID, and what the call is about and
// why) before it decides and before anything is sent: no server gets them, so they carry nothing of the person's there, and a mark
// on one would ask at a call whose every value is the person's own words.
var kiffsOwnArgs = map[string]bool{run.OperationArg: true, "kiff_about": true, "kiff_reason": true}

// leaves calls value with each string and number in v, as written, wherever they stand in it, and with each name of an object
// in it that stated doesn't hold: an empty or blank string carries nothing, and isn't one.
func leaves(v any, stated map[string]bool, value func(string)) {
	switch x := v.(type) {
	case string:
		if strings.TrimSpace(x) != "" {
			value(x)
		}
	case json.Number:
		value(x.String())
	case []any:
		for _, e := range x {
			leaves(e, stated, value)
		}
	case map[string]any:
		for name, e := range x {
			if !stated[name] && strings.TrimSpace(name) != "" {
				value(name)
			}
			leaves(e, stated, value)
		}
	}
}

// statedNames are the names a tool's input schema states, at any depth (each "properties" object's keys): the server's own
// words, which a call carries whoever wrote its values. A schema that can't be read states none.
func statedNames(schema json.RawMessage) map[string]bool {
	var doc any
	if json.Unmarshal(schema, &doc) != nil {
		return nil
	}
	names := map[string]bool{}
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			if props, ok := x["properties"].(map[string]any); ok {
				for name := range props {
					names[name] = true
				}
			}
			for _, e := range x {
				walk(e)
			}
		case []any:
			for _, e := range x {
				walk(e)
			}
		}
	}
	walk(doc)
	return names
}

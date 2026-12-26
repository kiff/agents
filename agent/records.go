package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// A list from an app is often longer than what one result may put in the model's context. Cut in the middle of a record, it
// says neither how many came nor where to go on, and an agent asks for the same list over and over. So a JSON answer that's
// too long first loses the fields with nothing in them, and then its longest list keeps the whole records that fit.

// member is one of an object's fields, as it was written.
type member struct{ key, value json.RawMessage }

// members are raw's fields in their order, when raw is an object.
func members(raw json.RawMessage) ([]member, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, false
	}
	var out []member
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			return nil, false
		}
		key, _ := json.Marshal(k)
		var v json.RawMessage
		if dec.Decode(&v) != nil {
			return nil, false
		}
		out = append(out, member{key, v})
	}
	return out, true
}

func object(ms []member) json.RawMessage {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, m := range ms {
		if i > 0 {
			b.WriteByte(',')
		}
		b.Write(m.key)
		b.WriteByte(':')
		b.Write(m.value)
	}
	b.WriteByte('}')
	return b.Bytes()
}

func array(records []json.RawMessage) json.RawMessage {
	return append(append([]byte{'['}, bytes.Join(raws(records), []byte{','})...), ']')
}

func raws(in []json.RawMessage) [][]byte {
	out := make([][]byte, len(in))
	for i, r := range in {
		out[i] = r
	}
	return out
}

// withoutNulls is raw with no field that is null, at any depth. A null in a list keeps its place.
func withoutNulls(raw json.RawMessage) json.RawMessage {
	if ms, ok := members(raw); ok {
		kept := ms[:0]
		for _, m := range ms {
			if string(m.value) != "null" {
				kept = append(kept, member{m.key, withoutNulls(m.value)})
			}
		}
		return object(kept)
	}
	var records []json.RawMessage
	if len(raw) > 0 && raw[0] == '[' && json.Unmarshal(raw, &records) == nil {
		for i, r := range records {
			records[i] = withoutNulls(r)
		}
		return array(records)
	}
	return raw
}

// longestList finds raw's longest list of two records or more, itself or in its objects, and gives a way to write raw again
// with that list's first k. A list in another list's records isn't looked for.
func longestList(raw json.RawMessage) (records []json.RawMessage, name string, first func(k int) json.RawMessage) {
	if len(raw) > 0 && raw[0] == '[' {
		if json.Unmarshal(raw, &records) != nil || len(records) < 2 {
			return nil, "", nil
		}
		return records, "", func(k int) json.RawMessage { return array(records[:k]) }
	}
	ms, ok := members(raw)
	if !ok {
		return nil, "", nil
	}
	size := 0
	for i, m := range ms {
		rs, n, f := longestList(m.value)
		if f == nil || len(array(rs)) <= size {
			continue
		}
		if n == "" {
			_ = json.Unmarshal(m.key, &n)
		}
		size, records, name = len(array(rs)), rs, n
		first = func(k int) json.RawMessage {
			with := append([]member(nil), ms...)
			with[i].value = f(k)
			return object(with)
		}
	}
	return records, name, first
}

// wholeRecords is a JSON answer that's too long for max bytes with as much of it as fits, whole, and what was left out said.
// show is what the model reads of an answer (its dates beside its times). ok is false for any other text, and for one whose
// first record alone doesn't fit.
func wholeRecords(text string, max int, show func(string) string) (string, bool) {
	t := strings.TrimSpace(text)
	if t == "" || t[0] != '{' && t[0] != '[' || !json.Valid([]byte(t)) {
		return "", false
	}
	raw := withoutNulls(json.RawMessage(t))
	if shown := show(string(raw)); len(shown) <= max {
		return shown + "\n(Fields with nothing in them are left out.)", true
	}
	records, name, first := longestList(raw)
	if first == nil {
		return "", false
	}
	fits := sort.Search(len(records), func(k int) bool { return len(show(string(first(k+1)))) > max })
	if fits == 0 {
		return "", false
	}
	in := ""
	if name != "" {
		in = fmt.Sprintf(" of %q", name)
	}
	return show(string(first(fits))) + fmt.Sprintf("\n…(This is the first %d%s, of the %d that came: the other %d were too long to read with them, and fields with nothing in them are left out. "+
		"To go on without missing any, start after the last one above, if the tool takes that; or ask again for at most %d at a time. The answer's own next page starts after all %d.)",
		fits, in, len(records), len(records)-fits, fits, len(records)), true
}

// countLists is a JSON answer with, beside each of its lists of two records or more, how many are in it: a taf that says how
// many it read says a number that was counted, and not one it counted in its head. It stands in the name of a field of its own,
// since a field's name is never a value of the person's (resultValues), with the app's field that says there are more, if one
// does. A list that is the whole answer has no place for it and stays as it is, and so does any other text.
func countLists(text string) string {
	t := strings.TrimSpace(text)
	if t == "" || t[0] != '{' || !json.Valid([]byte(t)) {
		return text
	}
	counted, found := withCounts(json.RawMessage(t), "")
	if !found {
		return text
	}
	return string(counted)
}

// withCounts is raw, an object, with its lists counted, and whether it had one. more is the field around it that says there are
// more: an object that says it of its own list, yes or no, takes no word from around it. A list inside another list's records
// isn't counted.
func withCounts(raw json.RawMessage, more string) (json.RawMessage, bool) {
	ms, ok := members(raw)
	if !ok {
		return raw, false
	}
	if own, said := moreIn(ms); said {
		more = own
	}
	var out []member
	found := false
	for _, m := range ms {
		var records []json.RawMessage
		switch {
		case len(m.value) == 0:
		case m.value[0] == '{':
			var in bool
			m.value, in = withCounts(m.value, more)
			found = found || in
		case m.value[0] == '[' && json.Unmarshal(m.value, &records) == nil && len(records) > 1 && records[0][0] == '{':
			out, found = append(out, m), true
			name := nameOf(m) + " (counted"
			if more != "" {
				name += "; more: " + more
			}
			key, _ := json.Marshal(name + ")")
			m = member{key, json.RawMessage(strconv.Itoa(len(records)))}
		}
		out = append(out, m)
	}
	return object(out), found
}

// moreFields are the names by which apps say whether a list goes on after this page, without case or signs: whether there are
// more, or what the next page is asked for with. They're whole names: a token for a later sync, or a link to read more, says
// nothing of the page. A field that isn't here says nothing.
var moreFields = map[string]bool{
	"hasmore": true, "morerecords": true, "hasnext": true, "hasnextpage": true,
	"nextpage": true, "nextpagetoken": true, "nextpageurl": true, "nextpageuri": true, "nextpagelink": true, "nextpagecursor": true,
	"nextcursor": true, "nexttoken": true, "nextlink": true, "odatanextlink": true, "nexturl": true, "nextoffset": true,
}

// moreIn is what an object says of its list, in its own fields or in an object beside the list: the name of the field that says
// there are more, or none where one says there aren't, and whether any says either. "next" is one only as a page's own address,
// or as an object that holds what the next page is asked for with: a date may have that name too.
func moreIn(ms []member) (more string, said bool) {
	for _, m := range ms {
		if len(m.value) == 0 || m.value[0] == '[' {
			continue
		}
		name, v := nameOf(m), string(m.value)
		in, isObject := members(m.value)
		isObject = isObject && v[0] == '{'
		if moreFields[bare(name)] || bare(name) == "next" && (isObject || v == "null" || strings.Contains(v, "/")) {
			said = true
			if v != "null" && v != "false" && v != "0" && v != `""` && v != "{}" {
				return name, true
			}
			continue
		}
		if isObject && !holdsAList(in) {
			own, saidIn := moreIn(in)
			if own != "" {
				return own, true
			}
			said = said || saidIn
		}
	}
	return "", said
}

// nameOf is a member's name as its app writes it.
func nameOf(m member) string {
	var name string
	_ = json.Unmarshal(m.key, &name)
	return name
}

// bare is a field's name without case or signs, as moreFields has it.
func bare(name string) string {
	return strings.Map(func(c rune) rune {
		if unicode.IsLetter(c) || unicode.IsDigit(c) {
			return unicode.ToLower(c)
		}
		return -1
	}, name)
}

// holdsAList is whether ms has a list among its values: what it says of more is about that list, and not one beside it.
func holdsAList(ms []member) bool {
	return slices.ContainsFunc(ms, func(m member) bool { return len(m.value) > 0 && m.value[0] == '[' })
}

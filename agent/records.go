package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// A list from an app is often longer than what one result may put in the model's context. Cut in the middle of a record, it
// says neither how many came nor where to go on, and an agent asks for the same list over and over. So a JSON answer that's
// too long first loses the fields with nothing in them, then says once what every record of its longest list has the same,
// and then that list keeps the whole records that fit.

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
// with other records in that list's place. A list in another list's records isn't looked for.
func longestList(raw json.RawMessage) (records []json.RawMessage, name string, with func([]json.RawMessage) json.RawMessage) {
	if len(raw) > 0 && raw[0] == '[' {
		if json.Unmarshal(raw, &records) != nil || len(records) < 2 {
			return nil, "", nil
		}
		return records, "", array
	}
	ms, ok := members(raw)
	if !ok {
		return nil, "", nil
	}
	size := 0
	for i, m := range ms {
		rs, n, w := longestList(m.value)
		if w == nil || len(array(rs)) <= size {
			continue
		}
		if n == "" {
			_ = json.Unmarshal(m.key, &n)
		}
		size, records, name = len(array(rs)), rs, n
		with = func(other []json.RawMessage) json.RawMessage {
			ms := append([]member(nil), ms...)
			ms[i].value = w(other)
			return object(ms)
		}
	}
	return records, name, with
}

// saidOnce takes out of records, all of them objects, each field that every one has with the same value, at any depth of
// objects, and gives those apart: shared, with each of rest, is that record whole. shared is nil when they have none, or when
// one isn't an object or names a field twice.
func saidOnce(records []json.RawMessage) (shared json.RawMessage, rest []json.RawMessage) {
	all := make([][]member, len(records))
	values := make([]map[string]json.RawMessage, len(records))
	for i, r := range records {
		ms, ok := members(r)
		if !ok {
			return nil, records
		}
		all[i], values[i] = ms, make(map[string]json.RawMessage, len(ms))
		for _, m := range ms {
			values[i][string(m.key)] = m.value
		}
		if len(values[i]) != len(ms) {
			return nil, records
		}
	}
	var out []member
	own := make(map[string][]json.RawMessage) // a field's own part in each record; nil where it has none
	for _, m := range all[0] {
		key := string(m.key)
		of, same := make([]json.RawMessage, len(records)), true
		for i := range records {
			v, ok := values[i][key]
			if !ok {
				of = nil
				break
			}
			of[i], same = v, same && bytes.Equal(v, m.value)
		}
		if of == nil {
			continue
		}
		if same {
			out, own[key] = append(out, m), make([]json.RawMessage, len(records))
			continue
		}
		if in, parts := saidOnce(of); in != nil {
			for i := range parts {
				if string(parts[i]) == "{}" {
					parts[i] = nil
				}
			}
			out, own[key] = append(out, member{m.key, in}), parts
		}
	}
	if len(out) == 0 {
		return nil, records
	}
	rest = make([]json.RawMessage, len(records))
	for i, ms := range all {
		var kept []member
		for _, m := range ms {
			if parts, ok := own[string(m.key)]; ok {
				m.value = parts[i]
			}
			if m.value != nil {
				kept = append(kept, m)
			}
		}
		rest[i] = object(kept)
	}
	return object(out), rest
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
	records, name, with := longestList(raw)
	if with == nil {
		return "", false
	}
	in := ""
	if name != "" {
		in = fmt.Sprintf(" of %q", name)
	}
	shared, own := saidOnce(records)
	note := ""
	if shared != nil {
		once := show(string(shared))
		max -= len(once)
		note = fmt.Sprintf("\n(Every one%s, of all %d that came, also has these, the same in each and so said once: %s)", in, len(records), once)
	}
	if shown := show(string(with(own))); len(shown) <= max {
		return shown + "\n(Fields with nothing in them are left out.)" + note, true
	}
	fits := sort.Search(len(own), func(k int) bool { return len(show(string(with(own[:k+1])))) > max })
	if fits == 0 {
		return "", false
	}
	return show(string(with(own[:fits]))) + fmt.Sprintf("\n…(This is the first %d%s, of the %d that came: the other %d were too long to read with them, and fields with nothing in them are left out. "+
		"To go on without missing any, start after the last one above, if the tool takes that; or ask again for at most %d at a time.%s)",
		fits, in, len(records), len(records)-fits, fits, nextPage(raw, len(records))) + note, true
}

// notWhole is the field that planque puts first in an answer it shortened: how many records the app sent, and that the app's
// own next page starts after those.
const notWhole = "not_the_whole_answer"

// nextPage says where the app's own next page starts, past the came records of its answer raw. Of an answer that was shortened
// on its way here, came isn't what the app sent, and the answer says it itself.
func nextPage(raw json.RawMessage, came int) string {
	if ms, ok := members(raw); ok && len(ms) > 0 && string(ms[0].key) == `"`+notWhole+`"` {
		return ""
	}
	return fmt.Sprintf(" The answer's own next page starts after all %d.", came)
}

// countLists is a JSON answer with, beside each of its lists of two records or more, how many are in it: a taf that says how
// many it read says a number that was counted, and not one it counted in its head. It stands in the name of a field of its own,
// since a field's name is never a value of the person's (resultValues). Whether the app has more is the app's to say, in a field
// that the tool's own description explains, and the model's to read: no name of a field tells it here. A list that is the whole
// answer has no place for its count and stays as it is, and so does any other text.
func countLists(text string) string {
	t := strings.TrimSpace(text)
	if t == "" || t[0] != '{' || !json.Valid([]byte(t)) {
		return text
	}
	counted, found := withCounts(json.RawMessage(t))
	if !found {
		return text
	}
	return string(counted)
}

// withCounts is raw, an object, with its lists counted, and whether it had one. A list inside another list's records isn't
// counted.
func withCounts(raw json.RawMessage) (json.RawMessage, bool) {
	ms, ok := members(raw)
	if !ok {
		return raw, false
	}
	var out []member
	found := false
	for _, m := range ms {
		var records []json.RawMessage
		switch {
		case len(m.value) == 0:
		case m.value[0] == '{':
			var in bool
			m.value, in = withCounts(m.value)
			found = found || in
		case m.value[0] == '[' && json.Unmarshal(m.value, &records) == nil && len(records) > 1 && records[0][0] == '{':
			out, found = append(out, m), true
			var name string
			_ = json.Unmarshal(m.key, &name)
			key, _ := json.Marshal(name + " (counted)")
			m = member{key, json.RawMessage(strconv.Itoa(len(records)))}
		}
		out = append(out, m)
	}
	return object(out), found
}

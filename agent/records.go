package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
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

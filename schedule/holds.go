package schedule

import (
	"encoding/json"
	"maps"
	"net/mail"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	// holdsRoom bounds what holds says, in bytes: it goes into a card's answer, beside words of ours.
	holdsRoom = 1500
	// holdsDepth is how many objects deep an answer is looked at.
	holdsDepth = 4
)

// holds says what an app's answer holds, for whoever set its taf up to hold against the job before calling it ready: the
// names of its fields and the kind of each ("data[]: amount (number), created (time)"), never a value. The outer ones come
// first. What isn't said is said to be there: past holdsRoom or holdsDepth, or under an object whose keys may be data
// (keysMayBeData), so that nobody takes it for missing.
func holds(result string) string {
	var root any
	if json.Unmarshal([]byte(result), &root) != nil {
		return "text, whose fields can't be named"
	}
	type place struct {
		path  string
		all   []any
		depth int
	}
	var said []string
	room, full, deeper := holdsRoom, false, false
	say := func(path string, parts ...string) {
		line := path + ": "
		for i, p := range parts {
			if i > 0 {
				p = ", " + p
			}
			if full = full || len(line)+len(p)+2 > room; full {
				if i == 0 {
					return
				}
				break
			}
			line += p
		}
		said, room = append(said, line), room-len(line)-2
	}
	for next := []place{{"the answer", []any{root}, 0}}; len(next) > 0; {
		at := next[0]
		next = next[1:]
		in := func(k string) string {
			if at.depth == 0 {
				return k
			}
			return at.path + "." + k
		}
		var objects []map[string]any
		var items []any
		kinds, lists, empty := map[string]bool{}, 0, 0
		for _, v := range at.all {
			switch v := v.(type) {
			case map[string]any:
				objects = append(objects, v)
			case []any:
				lists++
				if len(v) == 0 {
					empty++
				}
				items = append(items, v...)
			default:
				kinds[kindOf(v, "")] = true
			}
		}
		if len(objects) == 0 && len(kinds) > 0 {
			say(at.path, strings.Join(slices.Sorted(maps.Keys(kinds)), " or "))
		}
		if lists > 0 {
			if empty == lists {
				say(at.path, "an empty list, so what an item has isn't known")
			} else {
				next = append(next, place{at.path + "[]", items, at.depth + 1})
			}
		}
		if len(objects) == 0 {
			continue
		}
		if slices.ContainsFunc(objects, func(o map[string]any) bool { return keysMayBeData(o, at.depth == 0) }) {
			say(at.path, "fields whose names may be somebody's data, so they aren't named")
			continue
		}
		values := map[string][]any{}
		for _, o := range objects {
			for k, v := range o {
				values[k] = append(values[k], v)
			}
		}
		var fields []string
		for _, k := range slices.Sorted(maps.Keys(values)) {
			of := map[string]bool{}
			for _, v := range values[k] {
				of[kindOf(v, k)] = true
			}
			kind := strings.Join(slices.Sorted(maps.Keys(of)), " or ")
			if len(values[k]) < len(objects) {
				kind += ", not in all"
			}
			fields = append(fields, k+" ("+kind+")")
			if of["object"] || of["list"] {
				depth := at.depth + 1
				if (k == "nodes" || k == "edges") && !slices.ContainsFunc(objects, func(o map[string]any) bool { return !pageOfNodes(o) }) {
					depth = at.depth // the page around the items is no level of the app's own
				}
				if depth < holdsDepth {
					next = append(next, place{in(k), slices.DeleteFunc(values[k], func(v any) bool { return v == nil }), depth})
				} else {
					deeper = true
				}
			}
		}
		if len(fields) == 0 {
			fields = []string{"no fields"}
		}
		say(at.path, fields...)
	}
	if full || deeper {
		said = append(said, "and more that isn't named here")
	}
	return strings.Join(said, "; ")
}

// dateForms are a day, and a moment with no zone, as apps write them beside RFC 3339.
var dateForms = []string{time.DateOnly, time.DateTime, "2006-01-02T15:04:05", "2006-01-02 15:04", "2006-01-02T15:04", "2006-01-02T15:04:05Z0700", "2006-01-02 15:04:05Z07:00", "2006-01-02 15:04:05 -0700"}

// dateWord finds date or time as a word of a field's name: date_created, paymentDate, but no update_id.
var dateWord = regexp.MustCompile(`(^|_)([dD]ate|[tT]ime)(stamp)?($|_|[A-Z])|[a-z](Date|Time)(stamp)?($|_|[A-Z])`)

// dated says whether a value is a date or a time that a cursor can't be (cursorTime is strict, since a check goes by it): a
// day, a moment with no zone, a mail's Date, or a Unix number under a name with date or time in it.
func dated(v, name string) bool {
	for _, f := range dateForms {
		if _, err := time.Parse(f, v); err == nil {
			return true
		}
	}
	if _, err := mail.ParseDate(v); err == nil {
		return true
	}
	_, ok := cursorTime(v, "time")
	return ok && dateWord.MatchString(name)
}

// kindOf is what a value is, for a field named name: a time is one by its form, or, a number, by its field's name too.
func kindOf(v any, name string) string {
	switch v := v.(type) {
	case nil:
		return "empty"
	case bool:
		return "yes or no"
	case map[string]any:
		return "object"
	case []any:
		return "list"
	case string:
		if strings.TrimSpace(v) == "" {
			return "empty"
		}
	}
	if _, ok := cursorTime(cursorText(v), name); ok {
		return "time"
	}
	if dated(cursorText(v), name) {
		return "date"
	}
	if _, ok := v.(float64); ok {
		return "number"
	}
	return "text"
}

// pageOfNodes says whether m is a page of a list as GraphQL writes one: its items under nodes or edges, beside a pageInfo
// that says whether there's more. Its names are the form's own, never somebody's data.
func pageOfNodes(m map[string]any) bool {
	info, _ := m["pageInfo"].(map[string]any)
	if len(info) == 0 {
		return false
	}
	for k := range info {
		if !slices.Contains([]string{"hasNextPage", "hasPreviousPage", "startCursor", "endCursor", "__typename"}, k) {
			return false
		}
	}
	for k := range m {
		if !slices.Contains([]string{"nodes", "edges", "pageInfo", "totalCount", "__typename"}, k) {
			return false
		}
	}
	return true
}

// keysMayBeData is keyedByData for an object that is described whole: its keys may be values, such as a price by customer.
// A field's name may have a digit or two here (line1), and a dot after an @ (@odata.etag). root is the answer itself, whose
// lists are named by listsAt too.
func keysMayBeData(m map[string]any, root bool) bool {
	if pageOfNodes(m) {
		return false
	}
	inner := 0
	for k, v := range m {
		name, digits := []byte{}, 0
		for i := range len(k) {
			switch c := k[i]; {
			case c >= '0' && c <= '9' && i > 0:
				digits++
			case c == '.' && k[0] == '@':
			default:
				name = append(name, c)
			}
		}
		if digits > 2 || len(k) > 64 || !fieldName.Match(name) || strings.LastIndexByte(k, '@') > 0 {
			return true
		}
		switch v.(type) {
		case map[string]any, []any:
			inner++
		}
	}
	return !root && inner >= 2 && inner == len(m)
}

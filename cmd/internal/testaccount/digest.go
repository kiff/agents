package testaccount

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf16"
)

// A phone approves a connection by signing its digest. The tafs apps make that digest themselves, from the view planque
// sent them, and sign nothing that differs: so does this phone. It covers the request alone where the view says no
// digest_v, and with 2 the words the person reads and their language too, which planque then keeps with the approval.

// checked is g with what its digest covers, read from the view it came in.
func (g Grant) checked(view json.RawMessage) Grant {
	made, words, err := digestOf(view)
	switch {
	case err != nil:
		g.unsignable = err.Error()
	case made != g.Digest:
		g.unsignable = "its digest isn't of what planque showed"
	default:
		g.signs, g.words = g.Digest, words
	}
	return g
}

// Signable is nil when the phone may sign g's digest: it made the same one itself.
func (g Grant) Signable() error {
	switch {
	case g.unsignable != "":
		return errors.New("the phone signs nothing for this connection: " + g.unsignable)
	case g.signs == "" || g.signs != g.Digest:
		return errors.New("the phone signs nothing for this connection: it wasn't read from planque's list")
	}
	return nil
}

// Signs says what a signature of g's digest is of, for a run to write down.
func (g Grant) Signs() string {
	if g.words == "" {
		return "the request alone, with none of its words"
	}
	return "its words, in " + g.words
}

// digestOf is the digest of a grant's view as the apps make it, and the language of the words it covers, "" for none.
func digestOf(view json.RawMessage) (sum, lang string, err error) {
	var v map[string]json.RawMessage
	if err := json.Unmarshal(view, &v); err != nil {
		return "", "", err
	}
	request := bytes.TrimSpace(v["request"])
	if len(request) == 0 || request[0] != '{' {
		return "", "", errors.New("it holds no request")
	}
	covers := request
	if version, ok := v["digest_v"]; ok {
		if string(version) != "2" {
			return "", "", errors.New("a digest_v the phone doesn't know")
		}
		var words *string
		if json.Unmarshal(v["lang"], &lang) != nil || lang == "" || json.Unmarshal(v["text"], &words) != nil || words == nil {
			return "", "", errors.New("digest_v 2 without its words or their language")
		}
		if covers, err = json.Marshal(map[string]json.RawMessage{"lang": v["lang"], "request": request, "text": v["text"]}); err != nil {
			return "", "", err
		}
	}
	canonical, err := canonicalJSON(covers)
	if err != nil {
		return "", "", err
	}
	h := sha256.Sum256(canonical)
	return hex.EncodeToString(h[:]), lang, nil
}

// canonicalJSON is b as RFC 8785 writes it. A number that isn't a plain whole one is refused, and so nothing is signed: a
// request a run makes holds none.
func canonicalJSON(b []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	err := writeCanonical(&out, v)
	return out.Bytes(), err
}

func writeCanonical(out *bytes.Buffer, v any) error {
	switch v := v.(type) {
	case nil:
		out.WriteString("null")
	case bool:
		fmt.Fprint(out, v)
	case string:
		writeCanonicalString(out, v)
	case json.Number:
		if n := strings.TrimPrefix(v.String(), "-"); v == "-0" || len(n) > 15 || strings.Trim(n, "0123456789") != "" {
			return fmt.Errorf("the phone doesn't write the number %s", v)
		}
		out.WriteString(v.String())
	case []any:
		out.WriteByte('[')
		for i, e := range v {
			if i > 0 {
				out.WriteByte(',')
			}
			if err := writeCanonical(out, e); err != nil {
				return err
			}
		}
		out.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		slices.SortFunc(keys, func(a, b string) int {
			return slices.Compare(utf16.Encode([]rune(a)), utf16.Encode([]rune(b)))
		})
		out.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				out.WriteByte(',')
			}
			writeCanonicalString(out, k)
			out.WriteByte(':')
			if err := writeCanonical(out, v[k]); err != nil {
				return err
			}
		}
		out.WriteByte('}')
	}
	return nil
}

var shortEscapes = map[rune]string{'"': `\"`, '\\': `\\`, '\b': `\b`, '\f': `\f`, '\n': `\n`, '\r': `\r`, '\t': `\t`}

func writeCanonicalString(out *bytes.Buffer, s string) {
	out.WriteByte('"')
	for _, r := range s {
		if e, ok := shortEscapes[r]; ok {
			out.WriteString(e)
		} else if r < 0x20 {
			fmt.Fprintf(out, `\u%04x`, r)
		} else {
			out.WriteRune(r)
		}
	}
	out.WriteByte('"')
}

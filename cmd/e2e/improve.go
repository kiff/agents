package main

// The improve case (kiff/tafs#107): the taf just set up holds every refund
// over 5 euros for the owner. The owner asks Setup to let it refund up to 10
// euros without asking. Setup makes that the taf's next version (a revision
// of its Card, drafted under the same id, never approved in the chat); a
// trial of the version shows an 8-euro refund allowed with nothing sent; the
// owner switches to it, confirming the Card once; and the same refund then
// goes through without a hold.

// asList is a JSON array's objects.
func asList(v any) []map[string]any {
	items, _ := v.([]any)
	var out []map[string]any
	for _, it := range items {
		if m, ok := it.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

// only is the keys of m it has.
func only(m map[string]any, keys ...string) map[string]any {
	out := map[string]any{}
	for _, k := range keys {
		if v, ok := m[k]; ok {
			out[k] = v
		}
	}
	return out
}

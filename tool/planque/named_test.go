package planque_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/planque"
)

// Which app somebody uses is theirs to say: a search that names one goes out without it unless they wrote its name in
// this chat or have connected it, and its answer says to ask. A parent who had named no app was sent to Gmail, since the
// model searched for "gmail read email" by itself (23 Dec 2026).
func TestASearchNamesNoAppThePersonDidnt(t *testing.T) {
	const mail = `{"entry":"connector:composio:gmail","app":"gmail","app_title":"Gmail","app_state":"available","slug":"GMAIL_FETCH_EMAILS"}`
	const outlook = `{"entry":"connector:composio:outlook","app":"outlook","app_title":"Outlook","app_state":"available","slug":"OUTLOOK_LIST_MESSAGES"}`
	const cal = `{"entry":"connector:composio:googlecalendar","app":"googlecalendar","app_title":"Google Calendar","app_state":"available","slug":"GOOGLECALENDAR_CREATE_EVENT"}`
	const drive = `{"entry":"connector:composio:googledrive","app":"googledrive","app_title":"Google Drive","app_state":"available","slug":"GOOGLEDRIVE_UPLOAD_FILE"}`
	var searches []string
	connected := `{"grants":[]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/accounts/tnt_1/catalog/tools":
			q, apps := r.URL.Query().Get("q"), r.URL.Query().Get("apps")
			searches = append(searches, strings.TrimSuffix(q+" @"+apps, " @"))
			switch {
			case strings.Contains(q, "gmail") || apps == "gmail":
				w.Write([]byte(`{"tools":[` + mail + `]}`))
			case strings.Contains(strings.ToLower(q), "drive") || strings.Contains(apps, "drive"):
				w.Write([]byte(`{"tools":[` + drive + `]}`))
			case strings.Contains(q, "event"):
				w.Write([]byte(`{"tools":[` + cal + `,` + outlook + `]}`))
			default:
				w.Write([]byte(`{"tools":[` + mail + `,` + outlook + `]}`))
			}
		case "/v1/accounts/tnt_1/asked-grants":
			w.Write([]byte(connected))
		default:
			w.WriteHeader(404)
			w.Write([]byte(`{"error":"no guide for this app yet"}`))
		}
	}))
	t.Cleanup(srv.Close)
	tl := planque.New(srv.URL, "tnt_1", "k_setup", nil)
	search := func(wrote, input string) (string, bool, map[string]json.RawMessage) {
		searches = nil
		res, err := tl.Call(tool.WithWrote(context.Background(), func() string { return wrote }), json.RawMessage(input))
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]json.RawMessage
		_ = json.Unmarshal([]byte(res.Text), &m)
		return res.Text, res.IsError, m
	}
	const parent = "Lee los correos del colegio y pon las fechas en mi calendario"
	for name, c := range map[string]struct {
		wrote, input, connected string
		went                    []string
		asks                    string
	}{
		"nobody named it":                     {wrote: parent, input: `{"action":"search","q":"gmail read email"}`, went: []string{"gmail read email", "read email"}, asks: "Your search named Gmail, and the owner didn't"},
		"two words, and its slug beside them": {wrote: parent, input: `{"action":"search","q":"Google Calendar create event"}`, went: []string{"Google Calendar create event", "create event"}, asks: "Google Calendar"},
		"named by its slug in apps":           {wrote: parent, input: `{"action":"search","q":"read email","apps":["gmail"]}`, went: []string{"read email @gmail", "read email"}, asks: "Gmail"},
		"they wrote it":                       {wrote: "Read the school's mail in my GMAIL.", input: `{"action":"search","q":"gmail read email"}`, went: []string{"gmail read email"}},
		"they wrote it with no space around":  {wrote: "学校のメールをGmailで読んで", input: `{"action":"search","q":"gmail read email"}`, went: []string{"gmail read email"}},
		"they wrote it in one word":           {wrote: "zet het in googlecalendar", input: `{"action":"search","q":"google calendar create event"}`, went: []string{"google calendar create event"}, asks: "More than one app"},
		"they connected it":                   {wrote: parent, connected: `{"grants":[{"vendor":"Gmail","status":"connected"}]}`, input: `{"action":"search","q":"gmail read email"}`, went: []string{"gmail read email"}},
		"asked for, never connected":          {wrote: parent, connected: `{"grants":[{"vendor":"Gmail","status":"pending"}]}`, input: `{"action":"search","q":"gmail read email"}`, went: []string{"gmail read email", "read email"}, asks: "Gmail"},
		"they wrote a word of its name":       {wrote: "Save my packing list as a file in my Drive.", input: `{"action":"search","q":"Google Drive upload file"}`, went: []string{"Google Drive upload file", "drive upload file"}, asks: "Your search named Google Drive, and the owner didn't"},
		"a word of it, with no space around":  {wrote: "荷物の一覧をDriveに保存して", input: `{"action":"search","q":"google drive upload file"}`, went: []string{"google drive upload file", "drive upload file"}, asks: "Google Drive"},
		"a word of it, inside another word":   {wrote: "Mon disque dur est plein, les driver aussi.", input: `{"action":"search","q":"google drive upload file"}`, went: []string{"google drive upload file", "upload file"}, asks: "Google Drive"},
		"a word of it, and its slug in apps":  {wrote: "Save it as a file in my Drive.", input: `{"action":"search","q":"upload file","apps":["googledrive"]}`, went: []string{"upload file @googledrive", "drive upload file"}, asks: "Google Drive"},
		"every word of it, apart":             {wrote: "The Drive of my Google account.", input: `{"action":"search","q":"google drive upload file"}`, went: []string{"google drive upload file"}},
		"a search that names none":            {wrote: parent, input: `{"action":"search","q":"read email"}`, went: []string{"read email"}, asks: "More than one app"},
	} {
		connected = `{"grants":[]}`
		if c.connected != "" {
			connected = c.connected
		}
		text, isErr, m := search(c.wrote, c.input)
		if isErr || !slices.Equal(searches, c.went) {
			t.Errorf("%s: went out as %q, want %q (%s)", name, searches, c.went, text)
		}
		if got := string(m["which_app"]); c.asks == "" && got != "" || !strings.Contains(got, c.asks) {
			t.Errorf("%s: which_app %q, want %q", name, got, c.asks)
		}
		if len(c.went) == 2 && string(m["searched_for"]) != `"`+c.went[1]+`"` && !strings.Contains(c.went[0], "@") {
			t.Errorf("%s: says it searched for %s", name, m["searched_for"])
		}
	}
	connected = `{"grants":[]}`
	// Nothing but an app's name: there's no job to search for.
	if text, isErr, _ := search(parent, `{"action":"search","q":"gmail"}`); !isErr || len(searches) != 1 || !strings.Contains(text, "only an app's name") {
		t.Errorf("an app's name alone: %q after %q", text, searches)
	}
	// Where nobody says what the person wrote, a search goes out as it came.
	if _, err := tl.Call(context.Background(), json.RawMessage(`{"action":"search","q":"gmail read email"}`)); err != nil || len(searches) != 2 {
		t.Errorf("with no words known: %q %v", searches, err)
	}
}

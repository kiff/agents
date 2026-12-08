package server_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kiff/agents/attach"
	"github.com/kiff/agents/exports"
	"github.com/kiff/agents/store/memory"
)

// withExports serves the API with data exports in memory.
func (f *runFixture) withExports() (*exports.Service, *memory.Blobs) {
	blobs := memory.NewBlobs()
	svc := &exports.Service{Store: memory.NewExports(), Blobs: blobs, Now: func() time.Time { return now }}
	f.server.Exports = svc
	f.restart()
	return svc, blobs
}

func zipDeclared() (map[string]any, []byte) {
	data := append([]byte("PK\x03\x04"), make([]byte, 40)...)
	sum := sha256.Sum256(data)
	return map[string]any{"size": len(data), "sha256": hex.EncodeToString(sum[:])}, data
}

// A person's export is declared, uploaded and downloaded by them alone: the
// upload is a zip of exactly that size and SHA-256, the download is not ready
// until the bytes are there and start as a zip, and a second export replaces
// the first.
func TestAPersonsOwnExport(t *testing.T) {
	f := newRunFixture(t)
	_, blobs := f.withExports()
	decl, data := zipDeclared()

	code, body := f.do("t1", "POST", "/exports", decl)
	f.want(400, code, body, "no person")
	code, body = f.do("t1", "POST", "/exports?by=door:d1", decl)
	f.want(400, code, body, "a door")
	code, body = f.do("t1", "POST", "/exports?by=member:ana", map[string]any{"size": exports.MaxSize + 1, "sha256": decl["sha256"]})
	f.want(400, code, body, "over the cap")
	if body["error"] != "invalid" || !strings.Contains(body["message"].(string), "the most is") {
		t.Errorf("the cap isn't said: %v", body)
	}
	code, body = f.do("t1", "POST", "/exports?by=member:ana", map[string]any{"size": 44, "sha256": "ABC"})
	f.want(400, code, body, "a bad sha256")
	code, body = f.do("t1", "POST", "/exports?by=member:ana", map[string]any{"size": 44, "sha256": decl["sha256"], "media_type": "text/html"})
	f.want(400, code, body, "a field it doesn't take")

	code, body = f.do("t1", "POST", "/exports?by=member:ana", decl)
	f.want(201, code, body, "ana's export")
	ex := body["export"].(map[string]any)
	id := ex["id"].(string)
	if !strings.HasPrefix(id, "exp_") || ex["name"] != "tafs-data-"+now.UTC().Format("2006-01-02")+".zip" {
		t.Errorf("the export: %v", ex)
	}
	if _, ok := ex["subject"]; ok {
		t.Errorf("the view names whose it is: %v", ex)
	}
	up := body["upload"].(map[string]any)
	key := "exports/t1/" + id
	if up["url"] != "memory:"+key || up["headers"].(map[string]any)["Content-Type"] != exports.MediaType {
		t.Errorf("the upload: %v", up)
	}

	code, body = f.do("t1", "GET", "/exports/"+id+"/download?by=member:ana", nil)
	f.want(409, code, body, "before the upload")
	if body["error"] != "not_ready" {
		t.Errorf("before the upload: %v", body)
	}
	_ = blobs.Put(context.Background(), key, exports.MediaType, append([]byte("<htm"), data[4:]...))
	code, body = f.do("t1", "GET", "/exports/"+id+"/download?by=member:ana", nil)
	f.want(409, code, body, "bytes that aren't a zip")
	_ = blobs.Put(context.Background(), key, exports.MediaType, data)
	code, body = f.do("t1", "GET", "/exports/"+id+"/download?by=member:ana", nil)
	f.want(200, code, body, "ana downloads")
	if body["url"] != "memory:"+key+"?name="+ex["name"].(string)+"&type=application/zip" {
		t.Errorf("the download: %v", body)
	}
	if code, body := f.do("t1", "GET", "/exports/"+id+"?by=member:ana", nil); code != 200 || body["id"] != id {
		t.Errorf("ana reads it: %d %v", code, body)
	}

	// A second export replaces the first, bytes and all.
	code, body = f.do("t1", "POST", "/exports?by=member:ana", decl)
	f.want(201, code, body, "ana's second export")
	if code, _ := f.do("t1", "GET", "/exports/"+id+"?by=member:ana", nil); code != http.StatusNotFound {
		t.Errorf("the first export is still there: %d", code)
	}
	if keys := blobs.Keys(); len(keys) != 0 {
		t.Errorf("the first export's bytes are still there: %v", keys)
	}
	second := body["export"].(map[string]any)["id"].(string)
	code, body = f.do("t1", "DELETE", "/exports/"+second+"?by=member:ana", nil)
	f.want(204, code, body, "ana deletes it")
	if code, _ := f.do("t1", "GET", "/exports/"+second+"?by=member:ana", nil); code != http.StatusNotFound {
		t.Errorf("a deleted export is still there: %d", code)
	}
}

// Only the person an export is for reaches it: another person on the same
// account, and anyone on another account, find nothing on every route, as if
// it didn't exist; and an export id means nothing to the attachment or file
// routes, nor theirs to the export routes, though all share one bucket.
func TestAnExportIsItsPersonsAlone(t *testing.T) {
	f := newRunFixture(t)
	f.putAgent("t1", "payouts")
	svc, blobs := f.withExports()
	files, _ := f.withFiles()
	f.withDelivered()
	decl, data := zipDeclared()
	e, _, err := svc.Create(context.Background(), "t1", "ana", exports.Declared{Size: int64(len(data)), SHA256: decl["sha256"].(string)})
	if err != nil {
		t.Fatal(err)
	}
	_ = blobs.Put(context.Background(), e.Key(), exports.MediaType, data)

	for _, who := range []struct{ tenant, by string }{{"t1", "member:bob"}, {"t2", "member:ana"}, {"t1", "manager:ana"}} {
		for _, r := range []struct{ method, path string }{
			{"GET", "/exports/" + e.ID},
			{"GET", "/exports/" + e.ID + "/download"},
			{"DELETE", "/exports/" + e.ID},
		} {
			code, body := f.do(who.tenant, r.method, r.path+"?by="+who.by, nil)
			if want := map[bool]int{true: 400, false: 404}[who.by == "manager:ana"]; code != want {
				t.Errorf("%s %s by %s on %s: %d %v, want %d", r.method, r.path, who.by, who.tenant, code, body, want)
			}
		}
	}
	if code, body := f.do("t1", "GET", "/exports/"+e.ID+"/download?by=member:ana", nil); code != 200 {
		t.Fatalf("ana's own download after the others: %d %v", code, body)
	}

	// Kinds stay apart.
	if code, body := f.do("t1", "GET", "/agents/payouts/attachments/"+e.ID+"?owner=member:ana", nil); code != 404 {
		t.Errorf("the attachment route reads an export: %d %v", code, body)
	}
	if code, body := f.do("t1", "GET", "/files/"+e.ID+"/download?by=member:ana", nil); code != 404 {
		t.Errorf("the file route reads an export: %d %v", code, body)
	}
	pdecl, _ := pngDeclared()
	a, _, err := files.Create(context.Background(), "t1", "payouts", "member:ana", attachDeclared(pdecl))
	if err != nil {
		t.Fatal(err)
	}
	if code, body := f.do("t1", "GET", "/exports/"+a.ID+"/download?by=member:ana", nil); code != 404 {
		t.Errorf("the export route reads an attachment: %d %v", code, body)
	}
}

// An export goes 24 hours after it was made, and with its tenant. tafs
// Privacy says "kept for 24 hours, for you alone to download, and is then
// deleted": a change to Kept changes the page, in every language, first.
func TestAnExportGoesAfterADayAndWithItsTenant(t *testing.T) {
	if exports.Kept != 24*time.Hour {
		t.Fatalf("an export is kept %v; tafs Privacy says 24 hours", exports.Kept)
	}
	ctx := context.Background()
	clock := now
	blobs := memory.NewBlobs()
	svc := &exports.Service{Store: memory.NewExports(), Blobs: blobs, Now: func() time.Time { return clock }}
	decl, data := zipDeclared()
	d := exports.Declared{Size: int64(len(data)), SHA256: decl["sha256"].(string)}
	a, _, _ := svc.Create(ctx, "t1", "ana", d)
	b, _, _ := svc.Create(ctx, "t2", "bob", d)
	_ = blobs.Put(ctx, a.Key(), exports.MediaType, data)
	_ = blobs.Put(ctx, b.Key(), exports.MediaType, data)

	clock = now.Add(exports.Kept - time.Second)
	if n, err := svc.Sweep(ctx, 10); n != 0 || err != nil {
		t.Fatalf("a sweep before the day is out removed %d, %v", n, err)
	}
	if _, _, _, err := svc.DownloadUntil(ctx, "t1", "ana", a.ID); err != nil {
		t.Fatalf("ana's export before the day is out: %v", err)
	}
	clock = now.Add(exports.Kept)
	if _, _, _, err := svc.DownloadUntil(ctx, "t1", "ana", a.ID); err != exports.ErrNotFound {
		t.Errorf("ana's export at 24 hours, before the sweep: %v", err)
	}
	if n, err := svc.Sweep(ctx, 10); n != 2 || err != nil {
		t.Fatalf("the sweep at 24 hours removed %d, %v", n, err)
	}
	if keys := blobs.Keys(); len(keys) != 0 {
		t.Errorf("bytes left after the sweep: %v", keys)
	}
	for _, tenant := range []string{"t1", "t2"} {
		if left, err := svc.Store.List(ctx, tenant); err != nil || len(left) != 0 {
			t.Errorf("%s's records left after the sweep: %+v, %v", tenant, left, err)
		}
	}

	clock = now
	c, _, _ := svc.Create(ctx, "t1", "ana", d)
	_ = blobs.Put(ctx, c.Key(), exports.MediaType, data)
	if err := svc.EraseTenant(ctx, "t1"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Get(ctx, "t1", "ana", c.ID); err != exports.ErrNotFound || len(blobs.Keys()) != 0 {
		t.Errorf("after erasing t1: %v, %v", err, blobs.Keys())
	}
}

// Deleting the account (DELETE /tenant) takes its exports with it, records
// and bytes, and leaves another account's.
func TestDeletingAnAccountTakesItsExports(t *testing.T) {
	f := newRunFixture(t)
	svc, blobs := f.withExports()
	decl, data := zipDeclared()
	ids := map[string]string{}
	for _, tenant := range []string{"t1", "t2"} {
		code, body := f.do(tenant, "POST", "/exports?by=member:ana", decl)
		f.want(201, code, body, tenant+"'s export")
		ids[tenant] = body["export"].(map[string]any)["id"].(string)
		_ = blobs.Put(context.Background(), "exports/"+tenant+"/"+ids[tenant], exports.MediaType, data)
	}
	if code, body := f.do("t1", "DELETE", "/tenant", nil); code != http.StatusNoContent {
		t.Fatalf("erasing t1: %d %v", code, body)
	}
	if left, err := svc.Store.List(context.Background(), "t1"); err != nil || len(left) != 0 {
		t.Errorf("t1's export records after its erasure: %+v, %v", left, err)
	}
	if keys := blobs.Keys(); len(keys) != 1 || keys[0] != "exports/t2/"+ids["t2"] {
		t.Errorf("bytes after erasing t1: %v; want t2's alone", keys)
	}
	if code, body := f.do("t2", "GET", "/exports/"+ids["t2"]+"/download?by=member:ana", nil); code != 200 {
		t.Errorf("t2's export after t1's erasure: %d %v", code, body)
	}
}

func attachDeclared(m map[string]any) attach.Declared {
	return attach.Declared{MediaType: m["media_type"].(string), Name: m["name"].(string), Size: int64(m["size"].(int)), SHA256: m["sha256"].(string)}
}

// tafs cloud's job declares its zip with the time the person tapped, as its
// record keeps it (JavaScript's toISOString, in milliseconds): the export's
// 24 hours run from then. A tap the job couldn't have come from is refused.
func TestAnExportDeclaredWithTheTap(t *testing.T) {
	f := newRunFixture(t)
	f.withExports()
	decl, _ := zipDeclared()
	tap := now.Add(-12*time.Minute - 345*time.Millisecond).UTC()
	body := map[string]any{"size": decl["size"], "sha256": decl["sha256"], "asked": tap.Format("2006-01-02T15:04:05.000Z")}
	code, got := f.do("t1", "POST", "/exports?by=member:ana", body)
	f.want(201, code, got, "an export declared with its tap")
	ex := got["export"].(map[string]any)
	if ex["expires"] != tap.Add(exports.Kept).Format(time.RFC3339Nano) {
		t.Errorf("expires %v; want 24 hours from the tap, %v", ex["expires"], tap.Add(exports.Kept).Format(time.RFC3339Nano))
	}
	body["asked"] = now.Add(-2 * time.Hour).UTC().Format("2006-01-02T15:04:05.000Z")
	code, got = f.do("t1", "POST", "/exports?by=member:ana", body)
	f.want(400, code, got, "a tap two hours before")
	body["asked"] = "yesterday"
	code, got = f.do("t1", "POST", "/exports?by=member:ana", body)
	f.want(400, code, got, "not a time")
}

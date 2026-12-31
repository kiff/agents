package dynamodb_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	ddb "github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/aws-sdk-go-v2/service/kms"

	"github.com/kiff/agents/drafts"
	"github.com/kiff/agents/store/dynamodb"
)

// fakeKMS seals as KMS does for these tests: what it returns can't be read
// without it, and opens only under the same key and encryption context.
type fakeKMS struct {
	mu      sync.Mutex
	down    bool
	calls   int
	at, top int // opens at once now, and the most at once
}

func ecDigest(key string, ec map[string]string) []byte {
	names := make([]string, 0, len(ec))
	for k := range ec {
		names = append(names, k)
	}
	sort.Strings(names)
	h := sha256.New()
	h.Write([]byte(key))
	for _, k := range names {
		h.Write([]byte("\x00" + k + "=" + ec[k]))
	}
	return h.Sum(nil)
}

func (f *fakeKMS) Encrypt(_ context.Context, in *kms.EncryptInput, _ ...func(*kms.Options)) (*kms.EncryptOutput, error) {
	f.mu.Lock()
	f.calls++
	down := f.down
	f.mu.Unlock()
	if down {
		return nil, errors.New("kms: unavailable")
	}
	tag := ecDigest(aws.ToString(in.KeyId), in.EncryptionContext)
	sealed := make([]byte, len(in.Plaintext))
	for i, b := range in.Plaintext {
		sealed[i] = b ^ tag[i%len(tag)]
	}
	return &kms.EncryptOutput{CiphertextBlob: append(tag, sealed...)}, nil
}

func (f *fakeKMS) Decrypt(_ context.Context, in *kms.DecryptInput, _ ...func(*kms.Options)) (*kms.DecryptOutput, error) {
	f.mu.Lock()
	f.calls++
	f.at++
	f.top = max(f.top, f.at)
	down := f.down
	f.mu.Unlock()
	defer func() { f.mu.Lock(); f.at--; f.mu.Unlock() }()
	time.Sleep(time.Millisecond) // a call takes a while, so opens at once overlap
	if down {
		return nil, errors.New("kms: unavailable")
	}
	tag := ecDigest(aws.ToString(in.KeyId), in.EncryptionContext)
	if len(in.CiphertextBlob) < len(tag) || !bytes.Equal(in.CiphertextBlob[:len(tag)], tag) {
		return nil, errors.New("kms: InvalidCiphertextException")
	}
	sealed := in.CiphertextBlob[len(tag):]
	plain := make([]byte, len(sealed))
	for i, b := range sealed {
		plain[i] = b ^ tag[i%len(tag)]
	}
	return &kms.DecryptOutput{Plaintext: plain}, nil
}

// draftT0 is the store's clock at the start of a test: the real time, so
// every "ttl" a record is written with is in the future. DynamoDB Local
// deletes items past their "ttl" now and then, as DynamoDB does: from a
// fixed date, the records went missing at random once that date plus their
// keep was past (from 20 Nov 12:00 UTC), and the tests that read the raw
// item failed. The store's own clock still moves past a record's time
// (*now = draftT0.Add(...)); only the table's never does.
var draftT0 = time.Now().UTC().Truncate(time.Second)

func draftsStore(t *testing.T) (*dynamodb.Drafts, *ddb.Client, string, *fakeKMS, *time.Time) {
	t.Helper()
	db := local(t)
	name := table(t, db)
	k := &fakeKMS{}
	now := draftT0
	return dynamodb.NewDrafts(db, name, k, "alias/drafts").WithClock(func() time.Time { return now }), db, name, k, &now
}

func rawItem(t *testing.T, db *ddb.Client, name, tenant, draft string) map[string]types.AttributeValue {
	t.Helper()
	out, err := db.Scan(context.Background(), &ddb.ScanInput{TableName: &name})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range out.Items {
		if sk, _ := it["sk"].(*types.AttributeValueMemberS); sk != nil && sk.Value == draft {
			// The tenant is the key's last part: "t1" must not find t10's.
			if pk, _ := it["pk"].(*types.AttributeValueMemberS); pk != nil && strings.HasSuffix(pk.Value, ":"+tenant) {
				return it
			}
		}
	}
	return nil
}

// A record is stored sealed: the claim secret isn't in the item, and it
// reads back whole.
func TestDraftRecordIsSealed(t *testing.T) {
	d, db, name, _, _ := draftsStore(t)
	rec := drafts.Record{AgentID: "agt_1", Secret: "kiff_claim_secret_x"}
	if err := d.Put(ctx, "t1", "drf_1", rec); err != nil {
		t.Fatal(err)
	}
	it := rawItem(t, db, name, "t1", "drf_1")
	if it == nil {
		t.Fatal("no item")
	}
	raw, _ := json.Marshal(it)
	if bytes.Contains(raw, []byte("kiff_claim_secret_x")) || bytes.Contains(raw, []byte("agt_1")) {
		t.Fatalf("the record is in clear in the item: %s", raw)
	}
	got, err := d.Get(ctx, "t1", "drf_1")
	if err != nil || got != rec {
		t.Fatalf("read back %+v %v", got, err)
	}
	if _, err := d.Get(ctx, "t2", "drf_1"); !errors.Is(err, drafts.ErrNotFound) {
		t.Fatalf("another tenant: %v", err)
	}
}

// How long a record is kept follows what it holds; one holding a live key
// is never given an expiry.
func TestDraftRecordKeptForWhatItHolds(t *testing.T) {
	d, db, name, _, _ := draftsStore(t)
	cases := []struct {
		draft string
		rec   drafts.Record
		keep  time.Duration
	}{
		{"unclaimed", drafts.Record{AgentID: "a", Secret: "s"}, 48 * time.Hour},
		{"claimed", drafts.Record{AgentID: "a", KeyRef: "kiff/taf", Claimed: true}, 14 * 24 * time.Hour},
		{"halfway", drafts.Record{AgentID: "a", Key: "kiff_key_live", KeyID: "kid"}, 0},
		{"mismatch", drafts.Record{AgentID: "a", Key: "kiff_key_other", KeyID: "kid", Mismatch: true}, 0},
	}
	for _, c := range cases {
		if err := d.Put(ctx, "t1", c.draft, c.rec); err != nil {
			t.Fatal(err)
		}
		it := rawItem(t, db, name, "t1", c.draft)
		ttlV, hasTTL := it["ttl"].(*types.AttributeValueMemberN)
		_, hasUntil := it["until"]
		if c.keep == 0 {
			if hasTTL || hasUntil {
				t.Fatalf("%s: a record holding a live key has an expiry: %v", c.draft, it)
			}
			continue
		}
		want := draftT0.Add(c.keep).Unix()
		if !hasTTL || ttlV.Value != strconv.FormatInt(want, 10) || !hasUntil {
			t.Fatalf("%s: ttl %v, want %d", c.draft, it["ttl"], want)
		}
	}
}

// DynamoDB removes an expired item late: a record past its time reads as
// gone while it's still in the table, and a second before it still reads.
func TestDraftRecordPastItsTimeIsGone(t *testing.T) {
	d, db, name, _, now := draftsStore(t)
	if err := d.Put(ctx, "t1", "drf_1", drafts.Record{AgentID: "a", Secret: "s"}); err != nil {
		t.Fatal(err)
	}
	*now = draftT0.Add(48*time.Hour - time.Second)
	if _, err := d.Get(ctx, "t1", "drf_1"); err != nil {
		t.Fatalf("a second before its time: %v", err)
	}
	*now = draftT0.Add(48 * time.Hour)
	if _, err := d.Get(ctx, "t1", "drf_1"); !errors.Is(err, drafts.ErrNotFound) || !errors.Is(err, drafts.ErrGone) {
		t.Fatalf("at its time: %v", err)
	}
	if rawItem(t, db, name, "t1", "drf_1") == nil {
		t.Fatal("the test needs the item still in the table")
	}
}

// The encryption context comes from the call: a sealed record moved to
// another tenant's key doesn't open there.
func TestDraftRecordMovedToAnotherTenantDoesNotOpen(t *testing.T) {
	d, db, name, _, _ := draftsStore(t)
	if err := d.Put(ctx, "t1", "drf_1", drafts.Record{AgentID: "a", Secret: "s"}); err != nil {
		t.Fatal(err)
	}
	if err := d.Put(ctx, "t2", "drf_1", drafts.Record{AgentID: "b", Secret: "other"}); err != nil {
		t.Fatal(err)
	}
	moved := rawItem(t, db, name, "t1", "drf_1")
	target := rawItem(t, db, name, "t2", "drf_1")
	moved["pk"], moved["sk"] = target["pk"], target["sk"]
	if _, err := db.PutItem(ctx, &ddb.PutItemInput{TableName: &name, Item: moved}); err != nil {
		t.Fatal(err)
	}
	r, err := d.Get(ctx, "t2", "drf_1")
	if err == nil || errors.Is(err, drafts.ErrNotFound) || r.Secret == "s" {
		t.Fatalf("t1's record opened as t2's: %+v %v", r, err)
	}
}

// Without KMS nothing is written or read, and no error carries the record.
func TestDraftRecordFailsClosed(t *testing.T) {
	d, db, name, k, _ := draftsStore(t)
	if err := d.Put(ctx, "t1", "drf_1", drafts.Record{AgentID: "a", Secret: "s"}); err != nil {
		t.Fatal(err)
	}
	k.down = true
	err := d.Put(ctx, "t1", "drf_2", drafts.Record{AgentID: "a", Secret: "kiff_claim_secret_y", Key: "kiff_key_z"})
	if err == nil {
		t.Fatal("a record was written without KMS")
	}
	if rawItem(t, db, name, "t1", "drf_2") != nil {
		t.Fatal("an item was written without KMS")
	}
	if strings.Contains(err.Error(), "kiff_claim_secret_y") || strings.Contains(err.Error(), "kiff_key_z") {
		t.Fatalf("the error carries the record: %v", err)
	}
	if _, err := d.Get(ctx, "t1", "drf_1"); err == nil || errors.Is(err, drafts.ErrNotFound) {
		t.Fatalf("read without KMS: %v", err)
	}
}

// Erasing a tenant's account takes its drafts and only its own.
func TestDraftRecordsErase(t *testing.T) {
	d, _, _, _, _ := draftsStore(t)
	for _, c := range [][2]string{{"t1", "a"}, {"t1", "b"}, {"t10", "a"}, {"t2", "a"}} {
		if err := d.Put(ctx, c[0], c[1], drafts.Record{AgentID: "x", Secret: "s"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.Erase(ctx, "t1"); err != nil {
		t.Fatal(err)
	}
	for _, c := range [][2]string{{"t1", "a"}, {"t1", "b"}} {
		if _, err := d.Get(ctx, c[0], c[1]); !errors.Is(err, drafts.ErrNotFound) {
			t.Fatalf("%v kept: %v", c, err)
		}
	}
	for _, c := range [][2]string{{"t10", "a"}, {"t2", "a"}} {
		if _, err := d.Get(ctx, c[0], c[1]); err != nil {
			t.Fatalf("%v erased: %v", c, err)
		}
	}
}

// List opens the tenant's records and only its own, leaving out any past
// its time; one moved from another tenant doesn't open.
func TestDraftRecordsList(t *testing.T) {
	d, db, name, _, now := draftsStore(t)
	for _, c := range []struct {
		tenant, draft string
		r             drafts.Record
	}{
		{"t1", "drf_a", drafts.Record{AgentID: "a", Secret: "s", Label: "A", Requester: &drafts.Requester{Kind: "member", ID: "u1"}}},
		{"t1", "drf_b", drafts.Record{AgentID: "b", Claimed: true, KeyRef: "r"}},
		{"t10", "drf_c", drafts.Record{AgentID: "c", Claimed: true, KeyRef: "r10"}},
	} {
		if err := d.Put(ctx, c.tenant, c.draft, c.r); err != nil {
			t.Fatal(err)
		}
	}
	got, err := d.List(ctx, "t1")
	if err != nil || len(got) != 2 || got["drf_a"].Label != "A" || got["drf_a"].Requester == nil || got["drf_a"].Requester.ID != "u1" || !got["drf_b"].Claimed {
		t.Fatalf("t1: %+v %v", got, err)
	}
	// Past drf_a's time (48 h unclaimed), within drf_b's (14 days claimed).
	*now = draftT0.Add(48 * time.Hour)
	if got, err := d.List(ctx, "t1"); err != nil || len(got) != 1 || got["drf_b"].AgentID != "b" {
		t.Fatalf("past drf_a's time: %+v %v", got, err)
	}
	// A record moved under t1 from t10 doesn't open: the list fails, never
	// shows it, whether the record is within its time (drf_c, claimed) or
	// past it (drf_d, unclaimed at the start).
	for _, from := range []string{"drf_c", "drf_d"} {
		if from == "drf_d" {
			*now = draftT0
			if err := d.Put(ctx, "t10", "drf_d", drafts.Record{AgentID: "d", Secret: "s"}); err != nil {
				t.Fatal(err)
			}
			*now = draftT0.Add(48 * time.Hour)
		}
		moved := rawItem(t, db, name, "t10", from)
		moved["pk"] = rawItem(t, db, name, "t1", "drf_b")["pk"]
		if _, err := db.PutItem(ctx, &ddb.PutItemInput{TableName: &name, Item: moved}); err != nil {
			t.Fatal(err)
		}
		if got, err := d.List(ctx, "t1"); err == nil || got != nil {
			t.Fatalf("%s moved under t1 was listed: %+v %v", from, got, err)
		}
		if _, err := db.DeleteItem(ctx, &ddb.DeleteItemInput{TableName: &name, Key: map[string]types.AttributeValue{"pk": moved["pk"], "sk": moved["sk"]}}); err != nil {
			t.Fatal(err)
		}
	}
}

// The drafts still to be claimed are listed without opening the others: a claimed record or one held back isn't decrypted,
// and one written before the mark is opened as List opens it, so none still to be claimed is left out. Each opened record is
// still opened under its own tenant and draft.
func TestDraftRecordsToClaimOpenOnlyThose(t *testing.T) {
	d, db, name, k, _ := draftsStore(t)
	for draft, r := range map[string]drafts.Record{
		"drf_to_claim": {AgentID: "a", Secret: "s", Label: "A"},
		"drf_claimed":  {AgentID: "b", Claimed: true, KeyRef: "r"},
		"drf_held":     {AgentID: "c", Mismatch: true, Key: "kiff_key_c"},
		"drf_taken":    {AgentID: "e", Withdrawn: true, Label: "E"},
		"drf_before":   {AgentID: "d", Secret: "s2", Label: "D"},
	} {
		if err := d.Put(ctx, "t1", draft, r); err != nil {
			t.Fatal(err)
		}
	}
	// drf_before was written before the mark: its item has none.
	before := rawItem(t, db, name, "t1", "drf_before")
	if _, ok := before["to_claim"]; !ok {
		t.Fatal("a record is written with no mark")
	}
	delete(before, "to_claim")
	if _, err := db.PutItem(ctx, &ddb.PutItemInput{TableName: &name, Item: before}); err != nil {
		t.Fatal(err)
	}
	k.calls = 0
	got, err := d.ListToClaim(ctx, "t1")
	if err != nil || len(got) != 2 || got["drf_to_claim"].Label != "A" || got["drf_before"].Label != "D" {
		t.Fatalf("to claim: %+v %v", got, err)
	}
	if k.calls != 2 {
		t.Fatalf("%d records opened to list the two to claim", k.calls)
	}
	// Every record, the withdrawn one too, is still listed whole.
	if all, err := d.List(ctx, "t1"); err != nil || len(all) != 5 || !all["drf_taken"].Withdrawn {
		t.Fatalf("every record: %+v %v", all, err)
	}
	// A record moved under t1 from another tenant, marked to claim, doesn't open: the list fails, never shows it.
	if err := d.Put(ctx, "t10", "drf_moved", drafts.Record{AgentID: "e", Secret: "s3"}); err != nil {
		t.Fatal(err)
	}
	moved := rawItem(t, db, name, "t10", "drf_moved")
	moved["pk"] = rawItem(t, db, name, "t1", "drf_to_claim")["pk"]
	if _, err := db.PutItem(ctx, &ddb.PutItemInput{TableName: &name, Item: moved}); err != nil {
		t.Fatal(err)
	}
	if got, err := d.ListToClaim(ctx, "t1"); err == nil || got != nil {
		t.Fatalf("a record moved under t1 was listed: %+v %v", got, err)
	}
}

// An account's many drafts are opened a few at a time, never one after another and never all at once, and each is still
// opened under its own tenant and draft: one that doesn't open among many fails the list as before.
func TestManyDraftRecordsOpenAFewAtATime(t *testing.T) {
	d, db, name, k, _ := draftsStore(t)
	const n = 3 * dynamodb.OpenAtOnce
	for i := range n {
		if err := d.Put(ctx, "t1", fmt.Sprintf("drf_%02d", i), drafts.Record{AgentID: "a", Secret: "s", Label: fmt.Sprint(i)}); err != nil {
			t.Fatal(err)
		}
	}
	k.mu.Lock()
	k.top = 0
	k.mu.Unlock()
	got, err := d.ListToClaim(ctx, "t1")
	if err != nil || len(got) != n || got["drf_07"].Label != "7" {
		t.Fatalf("%d of %d listed: %v", len(got), n, err)
	}
	if k.top < 2 || k.top > dynamodb.OpenAtOnce {
		t.Fatalf("%d opened at once, want 2 to %d", k.top, dynamodb.OpenAtOnce)
	}
	// One moved under t1 from another account, among them all, fails the list.
	if err := d.Put(ctx, "t2", "drf_x", drafts.Record{AgentID: "x", Secret: "s"}); err != nil {
		t.Fatal(err)
	}
	moved := rawItem(t, db, name, "t2", "drf_x")
	moved["pk"] = rawItem(t, db, name, "t1", "drf_00")["pk"]
	if _, err := db.PutItem(ctx, &ddb.PutItemInput{TableName: &name, Item: moved}); err != nil {
		t.Fatal(err)
	}
	if got, err := d.ListToClaim(ctx, "t1"); err == nil || got != nil {
		t.Fatalf("a record moved in among many was listed: %d %v", len(got), err)
	}
}

// A page with a record that isn't sealed fails before any of the page is opened: nothing is left opening once the list
// has failed.
func TestAnUnsealedDraftRecordFailsTheListBeforeAnyIsOpened(t *testing.T) {
	d, db, name, k, _ := draftsStore(t)
	for i := range 2 * dynamodb.OpenAtOnce {
		if err := d.Put(ctx, "t1", fmt.Sprintf("drf_%02d", i), drafts.Record{AgentID: "a", Secret: "s"}); err != nil {
			t.Fatal(err)
		}
	}
	last := rawItem(t, db, name, "t1", fmt.Sprintf("drf_%02d", 2*dynamodb.OpenAtOnce-1))
	delete(last, "sealed")
	if _, err := db.PutItem(ctx, &ddb.PutItemInput{TableName: &name, Item: last}); err != nil {
		t.Fatal(err)
	}
	k.mu.Lock()
	k.calls = 0
	k.mu.Unlock()
	if got, err := d.ListToClaim(ctx, "t1"); err == nil || got != nil {
		t.Fatalf("a page with an unsealed record was listed: %d %v", len(got), err)
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.calls != 0 {
		t.Fatalf("%d records opened before the list failed", k.calls)
	}
}

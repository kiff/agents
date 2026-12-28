package dynamodb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	ddb "github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/kiff/agents/registry"
)

// Agents is a registry.Agents on the store's table. A definition is one item,
// with no TTL: it lives until the agent is removed. Its versions
// (kiff/tafs#107) are kept beside it, one item each, numbered from 1; the
// live one is a copy in the agent's item, so Get and List read no versions.
//
//	agent    pk=G|tenant     sk=id        the live Definition, as JSON in "def"
//	version  pk=V|tenant|id  sk=%010d n   its Definition in "def", its record in "ver"
//	switch   pk=W|tenant     sk=id        a switch under way: its version in "n", its mark in "sw"
//	trial    pk=T            sk=tenant,id an open trial (kiff/tafs#173): its ID in "tid", the Trial in "tr";
//	                                      one partition, so the sweep lists them all in one query
//	halt     pk=B|tenant     sk=id or ~   an agent's halt, or the tenant's (sk ~), as JSON in "halt"
type Agents struct {
	db    API
	table string
	// now stamps a version's creation.
	now func() time.Time
}

// NewAgents returns the registry on table.
func NewAgents(db API, table string) *Agents {
	return &Agents{db: db, table: table, now: func() time.Time { return time.Now().UTC() }}
}

var _ registry.Agents = (*Agents)(nil)

func agentsPK(tenant string) string { return key("G", tenant) }

func versionsPK(tenant, id string) string { return key("V", tenant, id) }

func versionSK(n int) string { return fmt.Sprintf("%010d", n) }

func switchPK(tenant string) string { return key("W", tenant) }

// trialPK is the one partition of every open trial; trialSK names one.
const trialPK = "T"

func trialSK(tenant, id string) string { return key("", tenant, id) }
func haltPK(tenant string) string      { return key("B", tenant) }

// haltSK is id's sort key, or "~" for the tenant's own halt: no agent ID
// has a "~".
func haltSK(id string) string {
	if id == registry.Tenant {
		return "~"
	}
	return id
}

// Put stores d as the live definition. An agent with versions gets it as its
// next version, live at once (an upgrade is part of its history); one
// without stays unversioned.
func (a *Agents) Put(ctx context.Context, d registry.Definition) error {
	d.Version = 0
	last, err := a.lastVersion(ctx, d.Tenant, d.ID)
	if err != nil {
		return err
	}
	if last > 0 {
		d.Version = last + 1
		if err := a.putVersion(ctx, d, registry.Version{N: d.Version, Note: registry.NotePut}); err != nil {
			return err
		}
	}
	return a.putLive(ctx, d)
}

func (a *Agents) putLive(ctx context.Context, d registry.Definition) error {
	b, err := registry.Encode(d)
	if err != nil {
		return err
	}
	item := pkey(agentsPK(d.Tenant), d.ID)
	item["def"] = s(string(b))
	_, err = a.db.PutItem(ctx, &ddb.PutItemInput{TableName: &a.table, Item: item})
	return err
}

// putVersion stores d as version v.N, once: a second writer of the same
// number gets ErrVersionTaken, never a silent overwrite.
func (a *Agents) putVersion(ctx context.Context, d registry.Definition, v registry.Version) error {
	dg, err := registry.Digest(d)
	if err != nil {
		return err
	}
	d.Version = v.N
	v.Digest, v.Created, v.Live = dg, a.now(), false
	def, err := registry.Encode(d)
	if err != nil {
		return err
	}
	ver, err := json.Marshal(v)
	if err != nil {
		return err
	}
	item := pkey(versionsPK(d.Tenant, d.ID), versionSK(v.N))
	item["def"], item["ver"] = s(string(def)), s(string(ver))
	_, err = a.db.PutItem(ctx, &ddb.PutItemInput{TableName: &a.table, Item: item,
		ConditionExpression: aws.String("attribute_not_exists(pk)")})
	var taken *types.ConditionalCheckFailedException
	if errors.As(err, &taken) {
		return ErrVersionTaken
	}
	return err
}

// ErrVersionTaken is a version number another writer stored first: read the
// versions again and retry.
var ErrVersionTaken = errors.New("dynamodb: that version was just stored by another writer")

// lastVersion is the agent's highest version number; 0 when it has none.
func (a *Agents) lastVersion(ctx context.Context, tenant, id string) (int, error) {
	out, err := a.db.Query(ctx, &ddb.QueryInput{
		TableName:                 &a.table,
		KeyConditionExpression:    aws.String("pk = :pk"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":pk": s(versionsPK(tenant, id))},
		ScanIndexForward:          aws.Bool(false),
		Limit:                     aws.Int32(1),
		ConsistentRead:            aws.Bool(true),
	})
	if err != nil || len(out.Items) == 0 {
		return 0, err
	}
	n, err := strconv.Atoi(getS(out.Items[0], "sk"))
	if err != nil {
		return 0, fmt.Errorf("dynamodb: version key %q: %w", getS(out.Items[0], "sk"), err)
	}
	return n, nil
}

func (a *Agents) PutVersion(ctx context.Context, d registry.Definition, v registry.Version) (int, error) {
	live, err := a.Get(ctx, d.Tenant, d.ID)
	if err != nil {
		return 0, err
	}
	last, err := a.lastVersion(ctx, d.Tenant, d.ID)
	if err != nil {
		return 0, err
	}
	if last == 0 { // stored before versions: what's live is version 1
		if err := a.putVersion(ctx, live, registry.Version{N: 1, Note: registry.NoteFirst}); err != nil && !errors.Is(err, ErrVersionTaken) {
			return 0, err
		}
		live.Version = 1
		if err := a.putLive(ctx, live); err != nil {
			return 0, err
		}
		last = 1
	}
	v.N = last + 1
	if err := a.putVersion(ctx, d, v); err != nil {
		return 0, err
	}
	return v.N, nil
}

func (a *Agents) Versions(ctx context.Context, tenant, id string) ([]registry.Version, error) {
	live, err := a.Get(ctx, tenant, id)
	if err != nil {
		return nil, err
	}
	return a.VersionsOf(ctx, live)
}

func (a *Agents) VersionsOf(ctx context.Context, live registry.Definition) ([]registry.Version, error) {
	var out []registry.Version
	in := &ddb.QueryInput{
		TableName:                 &a.table,
		KeyConditionExpression:    aws.String("pk = :pk"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":pk": s(versionsPK(live.Tenant, live.ID))},
		ProjectionExpression:      aws.String("pk, sk, ver"),
		ConsistentRead:            aws.Bool(true),
	}
	for {
		page, err := a.db.Query(ctx, in)
		if err != nil {
			return nil, err
		}
		for _, item := range page.Items {
			var v registry.Version
			if err := json.Unmarshal([]byte(getS(item, "ver")), &v); err != nil {
				return nil, fmt.Errorf("dynamodb: version %q: %w", getS(item, "sk"), err)
			}
			v.Live = v.N == live.Version
			out = append(out, v)
		}
		if page.LastEvaluatedKey == nil {
			return out, nil
		}
		in.ExclusiveStartKey = page.LastEvaluatedKey
	}
}

func (a *Agents) GetVersion(ctx context.Context, tenant, id string, n int) (registry.Definition, error) {
	if n < 1 {
		return registry.Definition{}, registry.ErrNoVersion
	}
	out, err := a.db.GetItem(ctx, &ddb.GetItemInput{TableName: &a.table, Key: pkey(versionsPK(tenant, id), versionSK(n)), ConsistentRead: aws.Bool(true)})
	if err != nil {
		return registry.Definition{}, err
	}
	if out.Item == nil {
		return registry.Definition{}, registry.ErrNoVersion
	}
	return decodeAgent(out.Item)
}

func (a *Agents) Switch(ctx context.Context, tenant, id string, n int) error {
	if _, err := a.Get(ctx, tenant, id); err != nil {
		return err
	}
	d, err := a.GetVersion(ctx, tenant, id, n)
	if err != nil {
		return err
	}
	return a.putLive(ctx, d)
}

func (a *Agents) Get(ctx context.Context, tenant, id string) (registry.Definition, error) {
	out, err := a.db.GetItem(ctx, &ddb.GetItemInput{TableName: &a.table, Key: pkey(agentsPK(tenant), id), ConsistentRead: aws.Bool(true)})
	if err != nil {
		return registry.Definition{}, err
	}
	if out.Item == nil {
		return registry.Definition{}, registry.ErrNotFound
	}
	return decodeAgent(out.Item)
}

// List reads the tenant's partition, in ID order.
func (a *Agents) List(ctx context.Context, tenant string) ([]registry.Definition, error) {
	var out []registry.Definition
	in := &ddb.QueryInput{
		TableName:                 &a.table,
		KeyConditionExpression:    aws.String("pk = :pk"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":pk": s(agentsPK(tenant))},
		ConsistentRead:            aws.Bool(true),
	}
	for {
		page, err := a.db.Query(ctx, in)
		if err != nil {
			return nil, err
		}
		for _, item := range page.Items {
			d, err := decodeAgent(item)
			if err != nil {
				return nil, err
			}
			out = append(out, d)
		}
		if page.LastEvaluatedKey == nil {
			return out, nil
		}
		in.ExclusiveStartKey = page.LastEvaluatedKey
	}
}

// Delete removes the agent and its versions, versions first, so a delete
// that fails half way leaves the agent to be deleted again.
func (a *Agents) Delete(ctx context.Context, tenant, id string) error {
	in := &ddb.QueryInput{
		TableName:                 &a.table,
		KeyConditionExpression:    aws.String("pk = :pk"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":pk": s(versionsPK(tenant, id))},
		ProjectionExpression:      aws.String("pk, sk"),
	}
	var keys []map[string]types.AttributeValue
	for {
		page, err := a.db.Query(ctx, in)
		if err != nil {
			return err
		}
		keys = append(keys, keysOf(page.Items)...)
		if page.LastEvaluatedKey == nil {
			break
		}
		in.ExclusiveStartKey = page.LastEvaluatedKey
	}
	if len(keys) > 0 {
		if err := (&Store{db: a.db, table: a.table}).deleteKeys(ctx, keys); err != nil {
			return err
		}
	}
	if err := a.EndSwitch(ctx, tenant, id); err != nil {
		return err
	}
	if _, err := a.db.DeleteItem(ctx, &ddb.DeleteItemInput{TableName: &a.table, Key: pkey(trialPK, trialSK(tenant, id))}); err != nil {
		return err
	}
	if _, err := a.db.DeleteItem(ctx, &ddb.DeleteItemInput{TableName: &a.table, Key: pkey(haltPK(tenant), haltSK(id))}); err != nil {
		return err
	}
	_, err := a.db.DeleteItem(ctx, &ddb.DeleteItemInput{TableName: &a.table, Key: pkey(agentsPK(tenant), id)})
	return err
}

// BeginSwitch writes the mark only when none is stored, in one conditional
// write, so two switches can't both begin; one for the same version is kept,
// and a lapsed one is written over, only while it's still the one read.
func (a *Agents) BeginSwitch(ctx context.Context, tenant, id string, sw registry.Switching) (registry.Switching, error) {
	if _, err := a.Get(ctx, tenant, id); err != nil {
		return registry.Switching{}, err
	}
	sw.At = sw.At.UTC()
	b, err := json.Marshal(sw)
	if err != nil {
		return registry.Switching{}, err
	}
	item := pkey(switchPK(tenant), id)
	item["n"], item["sw"] = n(int64(sw.N)), s(string(b))
	_, err = a.db.PutItem(ctx, &ddb.PutItemInput{TableName: &a.table, Item: item,
		ConditionExpression: aws.String("attribute_not_exists(pk)")})
	var failed *types.ConditionalCheckFailedException
	if !errors.As(err, &failed) {
		return sw, err
	}
	was, stored, ok, err := a.switching(ctx, tenant, id)
	switch {
	case err != nil:
		return registry.Switching{}, err
	case !ok: // ended meanwhile: begin again
		return a.BeginSwitch(ctx, tenant, id, sw)
	case was.Lapsed(sw.At):
		_, err = a.db.PutItem(ctx, &ddb.PutItemInput{TableName: &a.table, Item: item,
			ConditionExpression:       aws.String("sw = :was"),
			ExpressionAttributeValues: map[string]types.AttributeValue{":was": s(stored)}})
		if errors.As(err, &failed) { // another began or ended meanwhile
			return a.BeginSwitch(ctx, tenant, id, sw)
		}
		return sw, err
	case was.N != sw.N:
		return was, registry.ErrSwitching
	}
	return was, nil
}

// SwitchDraft rewrites the mark with the new draft only over the mark it
// read, in one conditional write; a mark that changed meanwhile is read again.
func (a *Agents) SwitchDraft(ctx context.Context, tenant, id string, n int, draft string) (registry.Switching, error) {
	for try := 0; try < 3; try++ {
		out, err := a.db.GetItem(ctx, &ddb.GetItemInput{TableName: &a.table, Key: pkey(switchPK(tenant), id), ConsistentRead: aws.Bool(true)})
		if err != nil {
			return registry.Switching{}, err
		}
		if out.Item == nil {
			return registry.Switching{}, registry.ErrNoSwitch
		}
		was := getS(out.Item, "sw")
		var sw registry.Switching
		if err := json.Unmarshal([]byte(was), &sw); err != nil {
			return registry.Switching{}, fmt.Errorf("dynamodb: switch of %q: %w", id, err)
		}
		if sw.N != n {
			return registry.Switching{}, registry.ErrNoSwitch
		}
		sw.Draft, sw.Plain = draft, false
		b, err := json.Marshal(sw)
		if err != nil {
			return registry.Switching{}, err
		}
		item := pkey(switchPK(tenant), id)
		item["n"], item["sw"] = out.Item["n"], s(string(b))
		_, err = a.db.PutItem(ctx, &ddb.PutItemInput{TableName: &a.table, Item: item,
			ConditionExpression:       aws.String("sw = :was"),
			ExpressionAttributeValues: map[string]types.AttributeValue{":was": s(was)}})
		var failed *types.ConditionalCheckFailedException
		if !errors.As(err, &failed) {
			return sw, err
		}
	}
	return registry.Switching{}, registry.ErrSwitchChanged
}

func (a *Agents) Switching(ctx context.Context, tenant, id string) (registry.Switching, bool, error) {
	sw, _, ok, err := a.switching(ctx, tenant, id)
	return sw, ok, err
}

// switching is the agent's mark, and the text it's stored as, for a write
// that holds only while it's still that one.
func (a *Agents) switching(ctx context.Context, tenant, id string) (registry.Switching, string, bool, error) {
	out, err := a.db.GetItem(ctx, &ddb.GetItemInput{TableName: &a.table, Key: pkey(switchPK(tenant), id), ConsistentRead: aws.Bool(true)})
	if err != nil || out.Item == nil {
		return registry.Switching{}, "", false, err
	}
	sw, err := decodeSwitch(out.Item)
	if err != nil {
		return registry.Switching{}, "", false, err
	}
	return sw, getS(out.Item, "sw"), true, nil
}

func decodeSwitch(item map[string]types.AttributeValue) (registry.Switching, error) {
	var sw registry.Switching
	if err := json.Unmarshal([]byte(getS(item, "sw")), &sw); err != nil {
		return registry.Switching{}, fmt.Errorf("dynamodb: switch of %q: %w", getS(item, "sk"), err)
	}
	return sw, nil
}

func (a *Agents) TenantSwitching(ctx context.Context, tenant string) (map[string]registry.Switching, error) {
	out := map[string]registry.Switching{}
	err := a.each(ctx, switchPK(tenant), "", func(item map[string]types.AttributeValue) error {
		sw, err := decodeSwitch(item)
		out[getS(item, "sk")] = sw
		return err
	})
	return out, err
}

// each reads the partition pk as it stands now, or the part of it whose sort
// keys begin with prefix, and gives fn every item.
func (a *Agents) each(ctx context.Context, pk, prefix string, fn func(map[string]types.AttributeValue) error) error {
	in := &ddb.QueryInput{
		TableName:                 &a.table,
		KeyConditionExpression:    aws.String("pk = :pk"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":pk": s(pk)},
		ConsistentRead:            aws.Bool(true),
	}
	if prefix != "" {
		in.KeyConditionExpression = aws.String("pk = :pk AND begins_with(sk, :prefix)")
		in.ExpressionAttributeValues[":prefix"] = s(prefix)
	}
	for {
		page, err := a.db.Query(ctx, in)
		if err != nil {
			return err
		}
		for _, item := range page.Items {
			if err := fn(item); err != nil {
				return err
			}
		}
		if page.LastEvaluatedKey == nil {
			return nil
		}
		in.ExclusiveStartKey = page.LastEvaluatedKey
	}
}

func (a *Agents) EndSwitch(ctx context.Context, tenant, id string) error {
	_, err := a.db.DeleteItem(ctx, &ddb.DeleteItemInput{TableName: &a.table, Key: pkey(switchPK(tenant), id)})
	return err
}

func decodeAgent(item map[string]types.AttributeValue) (registry.Definition, error) {
	var d registry.Definition
	if err := json.Unmarshal([]byte(getS(item, "def")), &d); err != nil {
		return registry.Definition{}, fmt.Errorf("dynamodb: agent %q: %w", getS(item, "sk"), err)
	}
	return d, nil
}

// SetCards rewrites version n's record with its Cards, leaving its
// definition as stored; only a version that exists.
func (a *Agents) SetCards(ctx context.Context, tenant, id string, n int, cards []registry.CardRevision) error {
	if n < 1 {
		return registry.ErrNoVersion
	}
	key := pkey(versionsPK(tenant, id), versionSK(n))
	out, err := a.db.GetItem(ctx, &ddb.GetItemInput{TableName: &a.table, Key: key, ConsistentRead: aws.Bool(true), ProjectionExpression: aws.String("ver")})
	if err != nil {
		return err
	}
	if out.Item == nil {
		return registry.ErrNoVersion
	}
	var v registry.Version
	if err := json.Unmarshal([]byte(getS(out.Item, "ver")), &v); err != nil {
		return fmt.Errorf("dynamodb: version %d of %q: %w", n, id, err)
	}
	v.Cards = cards
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = a.db.UpdateItem(ctx, &ddb.UpdateItemInput{TableName: &a.table, Key: key,
		UpdateExpression:          aws.String("SET ver = :v"),
		ConditionExpression:       aws.String("attribute_exists(pk)"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":v": s(string(b))}})
	var gone *types.ConditionalCheckFailedException
	if errors.As(err, &gone) {
		return registry.ErrNoVersion
	}
	return err
}

// OpenTrial writes the trial only where the agent has none, in one
// conditional write: two opens at once give one trial.
func (a *Agents) OpenTrial(ctx context.Context, t registry.Trial) error {
	if _, err := a.Get(ctx, t.Tenant, t.Agent); err != nil {
		return err
	}
	t.Started, t.Used = t.Started.UTC(), t.Used.UTC()
	b, err := json.Marshal(t)
	if err != nil {
		return err
	}
	item := pkey(trialPK, trialSK(t.Tenant, t.Agent))
	item["tid"], item["tr"] = s(t.ID), s(string(b))
	_, err = a.db.PutItem(ctx, &ddb.PutItemInput{TableName: &a.table, Item: item,
		ConditionExpression: aws.String("attribute_not_exists(pk)")})
	var open *types.ConditionalCheckFailedException
	if errors.As(err, &open) {
		return registry.ErrTrialOpen
	}
	return err
}

// TouchTrial rewrites the trial's last use only while it is still trialID,
// in one conditional write, like EndTrial's delete.
func (a *Agents) TouchTrial(ctx context.Context, tenant, id, trialID string, used time.Time) error {
	t, ok, err := a.Trial(ctx, tenant, id)
	if err != nil {
		return err
	}
	if !ok || t.ID != trialID {
		return registry.ErrNoTrial
	}
	t.Used = used.UTC()
	b, err := json.Marshal(t)
	if err != nil {
		return err
	}
	_, err = a.db.UpdateItem(ctx, &ddb.UpdateItemInput{TableName: &a.table, Key: pkey(trialPK, trialSK(tenant, id)),
		UpdateExpression:          aws.String("SET tr = :tr"),
		ConditionExpression:       aws.String("tid = :tid"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":tr": s(string(b)), ":tid": s(trialID)}})
	var gone *types.ConditionalCheckFailedException
	if errors.As(err, &gone) {
		return registry.ErrNoTrial
	}
	return err
}

func (a *Agents) Trial(ctx context.Context, tenant, id string) (registry.Trial, bool, error) {
	out, err := a.db.GetItem(ctx, &ddb.GetItemInput{TableName: &a.table, Key: pkey(trialPK, trialSK(tenant, id)), ConsistentRead: aws.Bool(true)})
	if err != nil || out.Item == nil {
		return registry.Trial{}, false, err
	}
	t, err := decodeTrial(out.Item)
	return t, err == nil, err
}

func (a *Agents) TenantTrials(ctx context.Context, tenant string) (map[string]registry.Trial, error) {
	out := map[string]registry.Trial{}
	// Each part of a key carries its length, so no other tenant's begins so.
	err := a.each(ctx, trialPK, key("", tenant)+"|", func(item map[string]types.AttributeValue) error {
		t, err := decodeTrial(item)
		out[t.Agent] = t
		return err
	})
	return out, err
}

func (a *Agents) Trials(ctx context.Context) ([]registry.Trial, error) {
	in := &ddb.QueryInput{
		TableName:                 &a.table,
		KeyConditionExpression:    aws.String("pk = :pk"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":pk": s(trialPK)},
	}
	var out []registry.Trial
	for {
		page, err := a.db.Query(ctx, in)
		if err != nil {
			return nil, err
		}
		for _, item := range page.Items {
			t, err := decodeTrial(item)
			if err != nil {
				return nil, err
			}
			out = append(out, t)
		}
		if page.LastEvaluatedKey == nil {
			return out, nil
		}
		in.ExclusiveStartKey = page.LastEvaluatedKey
	}
}

// EndTrial deletes the trial only while it is still trialID, in one
// conditional delete: a trial that replaced it stays.
func (a *Agents) EndTrial(ctx context.Context, tenant, id, trialID string) error {
	_, err := a.db.DeleteItem(ctx, &ddb.DeleteItemInput{TableName: &a.table, Key: pkey(trialPK, trialSK(tenant, id)),
		ConditionExpression:       aws.String("tid = :tid"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":tid": s(trialID)}})
	var other *types.ConditionalCheckFailedException
	if errors.As(err, &other) {
		return nil
	}
	return err
}

func decodeTrial(item map[string]types.AttributeValue) (registry.Trial, error) {
	var t registry.Trial
	if err := json.Unmarshal([]byte(getS(item, "tr")), &t); err != nil {
		return registry.Trial{}, fmt.Errorf("dynamodb: trial %q: %w", getS(item, "sk"), err)
	}
	return t, nil
}

// AddTrialSummary rewrites version n's record with one more trial, only
// over the record it read, so two summaries written at once both stay.
func (a *Agents) AddTrialSummary(ctx context.Context, tenant, id string, n int, sum registry.TrialSummary) error {
	if n < 1 {
		return registry.ErrNoVersion
	}
	key := pkey(versionsPK(tenant, id), versionSK(n))
	for try := 0; try < 3; try++ {
		out, err := a.db.GetItem(ctx, &ddb.GetItemInput{TableName: &a.table, Key: key, ConsistentRead: aws.Bool(true), ProjectionExpression: aws.String("ver")})
		if err != nil {
			return err
		}
		if out.Item == nil {
			return registry.ErrNoVersion
		}
		was := getS(out.Item, "ver")
		var v registry.Version
		if err := json.Unmarshal([]byte(was), &v); err != nil {
			return fmt.Errorf("dynamodb: version %d of %q: %w", n, id, err)
		}
		sum.Started, sum.Ended = sum.Started.UTC(), sum.Ended.UTC()
		v.Trials = append(v.Trials, sum)
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		_, err = a.db.UpdateItem(ctx, &ddb.UpdateItemInput{TableName: &a.table, Key: key,
			UpdateExpression:          aws.String("SET ver = :v"),
			ConditionExpression:       aws.String("ver = :was"),
			ExpressionAttributeValues: map[string]types.AttributeValue{":v": s(string(b)), ":was": s(was)}})
		var changed *types.ConditionalCheckFailedException
		if !errors.As(err, &changed) {
			return err
		}
	}
	return fmt.Errorf("dynamodb: version %d of %q kept changing while its trial was recorded", n, id)
}

// haltTries bounds how often a halt that changes meanwhile is read again.
const haltTries = 5

// Halt writes the halt over none, or over the one it read: one resumed begins
// anew, and one that's on keeps its At and moves its Last.
func (a *Agents) Halt(ctx context.Context, tenant, id string, at time.Time) (registry.Halt, error) {
	if id != registry.Tenant {
		if _, err := a.Get(ctx, tenant, id); err != nil {
			return registry.Halt{}, err
		}
	}
	for try := 0; try < haltTries; try++ {
		was, item, err := a.readHalt(ctx, tenant, id)
		if err != nil {
			return registry.Halt{}, err
		}
		h, changed := was.Again(at)
		if !was.On {
			h, changed = registry.Halt{On: true, At: at.UTC(), Last: at.UTC()}, true
		}
		if !changed {
			return was, nil
		}
		if done, err := a.writeHalt(ctx, tenant, id, h, item); err != nil || done {
			return h, err
		}
	}
	return registry.Halt{}, fmt.Errorf("dynamodb: the halt of %q kept changing", id)
}

// Resume rewrites the halt, off, only over the halt it read and judged.
func (a *Agents) Resume(ctx context.Context, tenant, id string, before time.Time) (registry.Halt, bool, error) {
	if id != registry.Tenant {
		if _, err := a.Get(ctx, tenant, id); err != nil {
			return registry.Halt{}, false, err
		}
	}
	for try := 0; try < haltTries; try++ {
		h, item, err := a.readHalt(ctx, tenant, id)
		if err != nil || !h.LiftedBy(before) {
			return h, false, err
		}
		h.On = false
		if done, err := a.writeHalt(ctx, tenant, id, h, item); err != nil || done {
			return h, done, err
		}
	}
	return registry.Halt{}, false, fmt.Errorf("dynamodb: the halt of %q kept changing", id)
}

// readHalt is the halt of id and its row, nil where there is none.
func (a *Agents) readHalt(ctx context.Context, tenant, id string) (registry.Halt, map[string]types.AttributeValue, error) {
	out, err := a.db.GetItem(ctx, &ddb.GetItemInput{TableName: &a.table, Key: pkey(haltPK(tenant), haltSK(id)), ConsistentRead: aws.Bool(true)})
	if err != nil {
		return registry.Halt{}, nil, err
	}
	h, err := decodeHalt(out.Item, id)
	return h, out.Item, err
}

// writeHalt stores h over was, the row it was read from (nil: over none), and
// says whether it did: not where another write came first.
func (a *Agents) writeHalt(ctx context.Context, tenant, id string, h registry.Halt, was map[string]types.AttributeValue) (bool, error) {
	b, err := json.Marshal(h)
	if err != nil {
		return false, err
	}
	item := pkey(haltPK(tenant), haltSK(id))
	item["halt"], item["on"] = s(string(b)), &types.AttributeValueMemberBOOL{Value: h.On}
	in := &ddb.PutItemInput{TableName: &a.table, Item: item, ConditionExpression: aws.String("attribute_not_exists(pk)")}
	if was != nil {
		in.ConditionExpression, in.ExpressionAttributeValues = aws.String("halt = :was"), map[string]types.AttributeValue{":was": was["halt"]}
	}
	_, err = a.db.PutItem(ctx, in)
	var failed *types.ConditionalCheckFailedException
	if errors.As(err, &failed) {
		return false, nil
	}
	return err == nil, err
}

func (a *Agents) Halted(ctx context.Context, tenant, id string) (registry.Halt, error) {
	h, _, err := a.readHalt(ctx, tenant, id)
	return h, err
}

func (a *Agents) TenantHalts(ctx context.Context, tenant string) (map[string]registry.Halt, error) {
	out := map[string]registry.Halt{}
	err := a.each(ctx, haltPK(tenant), "", func(item map[string]types.AttributeValue) error {
		id := getS(item, "sk")
		if id == haltSK(registry.Tenant) {
			id = registry.Tenant
		}
		h, err := decodeHalt(item, id)
		out[id] = h
		return err
	})
	return out, err
}

func decodeHalt(item map[string]types.AttributeValue, id string) (registry.Halt, error) {
	var h registry.Halt
	if item == nil {
		return h, nil
	}
	if err := json.Unmarshal([]byte(getS(item, "halt")), &h); err != nil {
		return registry.Halt{}, fmt.Errorf("dynamodb: halt of %q: %w", id, err)
	}
	return h, nil
}

// EraseTenant deletes what the tenant keeps beyond its agents, when its
// account is deleted (kiff/tafs#185): the tenant's own halt, and any agent,
// halt or switch mark left in its partitions. Each agent is deleted first,
// with Delete.
func (a *Agents) EraseTenant(ctx context.Context, tenant string) error {
	st := &Store{db: a.db, table: a.table}
	for _, pk := range []string{haltPK(tenant), switchPK(tenant), agentsPK(tenant)} {
		if err := st.erasePartition(ctx, pk); err != nil {
			return err
		}
	}
	return nil
}

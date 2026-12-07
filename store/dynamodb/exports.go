package dynamodb

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	ddb "github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/kiff/agents/exports"
)

// Exports is an exports.Store on the table:
//
//	record  pk=EX|tenant  sk=id                 the Export
//	due     pk=EXD        sk=expires|tenant|id  when the sweep removes it
//
// Every read is in the tenant's partition, so a guessed id never reaches
// another account's export. Removing one is the sweep's job, since its bytes
// go too; a record still carries a TTL a week past its expiry, so a sweep
// that keeps failing leaves no record forever.
type Exports struct {
	db    API
	table string
}

// NewExports returns the exports store on table.
func NewExports(db API, table string) *Exports { return &Exports{db: db, table: table} }

var _ exports.Store = (*Exports)(nil)

const exportDuePK = "EXD"

func exportPK(tenant string) string { return key("EX", tenant) }

func exportDueSK(expires time.Time, tenant, id string) string {
	return fmt.Sprintf("%020d|%s", expires.UnixNano(), key("", tenant, id))
}

func exportItem(f exports.Export) map[string]types.AttributeValue {
	item := pkey(exportPK(f.Tenant), f.ID)
	item["subject"], item["sha"] = s(f.Subject), s(f.SHA256)
	item["size"], item["created"], item["expires"] = n(f.Size), nanos(f.Created), nanos(f.Expires)
	item["ttl"] = ttl(f.Expires.Add(attachmentGrace))
	return item
}

func decodeExport(tenant string, item map[string]types.AttributeValue) exports.Export {
	return exports.Export{ID: getS(item, "sk"), Tenant: tenant, Subject: getS(item, "subject"), Size: getN(item, "size"),
		SHA256: getS(item, "sha"), Created: getTime(item, "created"), Expires: getTime(item, "expires")}
}

// Create stores f and its due entry, in one transaction.
func (st *Exports) Create(ctx context.Context, f exports.Export) error {
	due := pkey(exportDuePK, exportDueSK(f.Expires, f.Tenant, f.ID))
	due["tenant"], due["id"] = s(f.Tenant), s(f.ID)
	_, err := st.db.TransactWriteItems(ctx, &ddb.TransactWriteItemsInput{TransactItems: []types.TransactWriteItem{
		{Put: &types.Put{TableName: &st.table, Item: exportItem(f), ConditionExpression: aws.String("attribute_not_exists(pk)")}},
		{Put: &types.Put{TableName: &st.table, Item: due}},
	}})
	return err
}

// Get reads one, consistently.
func (st *Exports) Get(ctx context.Context, tenant, id string) (exports.Export, error) {
	out, err := st.db.GetItem(ctx, &ddb.GetItemInput{TableName: &st.table, Key: pkey(exportPK(tenant), id), ConsistentRead: aws.Bool(true)})
	if err != nil {
		return exports.Export{}, err
	}
	if out.Item == nil {
		return exports.Export{}, exports.ErrNotFound
	}
	return decodeExport(tenant, out.Item), nil
}

// List reads the tenant's partition.
func (st *Exports) List(ctx context.Context, tenant string) ([]exports.Export, error) {
	var out []exports.Export
	var start map[string]types.AttributeValue
	for {
		page, err := st.db.Query(ctx, &ddb.QueryInput{TableName: &st.table, ConsistentRead: aws.Bool(true),
			KeyConditionExpression:    aws.String("pk = :pk"),
			ExpressionAttributeValues: map[string]types.AttributeValue{":pk": s(exportPK(tenant))},
			ExclusiveStartKey:         start})
		if err != nil {
			return nil, err
		}
		for _, item := range page.Items {
			out = append(out, decodeExport(tenant, item))
		}
		if start = page.LastEvaluatedKey; start == nil {
			return out, nil
		}
	}
}

// Due lists what is due by now, oldest first.
func (st *Exports) Due(ctx context.Context, now time.Time, limit int) ([]exports.Export, error) {
	out, err := st.db.Query(ctx, &ddb.QueryInput{TableName: &st.table,
		KeyConditionExpression:    aws.String("pk = :pk AND sk <= :now"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":pk": s(exportDuePK), ":now": s(fmt.Sprintf("%020d|~", now.UnixNano()))},
		Limit:                     aws.Int32(int32(limit))})
	if err != nil {
		return nil, err
	}
	var due []exports.Export
	for _, item := range out.Items {
		f, err := st.Get(ctx, getS(item, "tenant"), getS(item, "id"))
		if errors.Is(err, exports.ErrNotFound) {
			// The record is gone already: drop its stray entry.
			if _, err := st.db.DeleteItem(ctx, &ddb.DeleteItemInput{TableName: &st.table, Key: pkey(exportDuePK, getS(item, "sk"))}); err != nil {
				return nil, err
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		due = append(due, f)
	}
	return due, nil
}

// Delete removes one and its due entry.
func (st *Exports) Delete(ctx context.Context, tenant, id string) error {
	f, err := st.Get(ctx, tenant, id)
	if errors.Is(err, exports.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = st.db.TransactWriteItems(ctx, &ddb.TransactWriteItemsInput{TransactItems: []types.TransactWriteItem{
		{Delete: &types.Delete{TableName: &st.table, Key: pkey(exportPK(tenant), id)}},
		{Delete: &types.Delete{TableName: &st.table, Key: pkey(exportDuePK, exportDueSK(f.Expires, tenant, id))}},
	}})
	return err
}

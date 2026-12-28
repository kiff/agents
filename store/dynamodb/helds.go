package dynamodb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	ddb "github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/kiff/agents/schedule"
)

// Helds is a schedule.Helds on the store's table: the firings to try again,
// all in one partition the sweep reads, the longest due first. It's empty
// while everything answers, and a firing leaves it within the hour its
// schedule's rule gives a late run.
//
//	held  pk=SH  sk=due|tenant|schedule  the Held, as JSON in "held", its mark in "mark"
type Helds struct {
	db    API
	table string
}

// NewHelds returns the store of held firings on table.
func NewHelds(db API, table string) *Helds { return &Helds{db: db, table: table} }

var _ schedule.Helds = (*Helds)(nil)

const heldsPK = "SH"

func heldSK(h schedule.Held) string {
	return key("H", h.Due.UTC().Format(time.RFC3339), h.Tenant, h.Schedule)
}

// Hold writes h over what is held of the same firing.
func (st *Helds) Hold(ctx context.Context, h schedule.Held) error {
	b, err := json.Marshal(h)
	if err != nil {
		return err
	}
	item := pkey(heldsPK, heldSK(h))
	item["held"] = s(string(b))
	item["mark"] = s(h.Mark)
	_, err = st.db.PutItem(ctx, &ddb.PutItemInput{TableName: &st.table, Item: item})
	return err
}

// LetGo deletes h while its mark is h's: held again meanwhile, it stays.
func (st *Helds) LetGo(ctx context.Context, h schedule.Held) error {
	_, err := st.db.DeleteItem(ctx, &ddb.DeleteItemInput{TableName: &st.table, Key: pkey(heldsPK, heldSK(h)),
		ConditionExpression:       aws.String("#mark = :mark"),
		ExpressionAttributeNames:  map[string]string{"#mark": "mark"},
		ExpressionAttributeValues: map[string]types.AttributeValue{":mark": s(h.Mark)}})
	var failed *types.ConditionalCheckFailedException
	if errors.As(err, &failed) {
		return nil
	}
	return err
}

// List reads up to limit held firings, across tenants.
func (st *Helds) List(ctx context.Context, limit int) ([]schedule.Held, error) {
	out, err := st.db.Query(ctx, &ddb.QueryInput{
		TableName:                 &st.table,
		KeyConditionExpression:    aws.String("pk = :pk"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":pk": s(heldsPK)},
		Limit:                     aws.Int32(int32(limit)),
	})
	if err != nil {
		return nil, err
	}
	all := make([]schedule.Held, 0, len(out.Items))
	for _, item := range out.Items {
		v, _ := item["held"].(*types.AttributeValueMemberS)
		if v == nil {
			return nil, errors.New("dynamodb: a held firing with nothing in it")
		}
		var h schedule.Held
		if err := json.Unmarshal([]byte(v.Value), &h); err != nil {
			return nil, fmt.Errorf("dynamodb: a held firing: %w", err)
		}
		all = append(all, h)
	}
	return all, nil
}

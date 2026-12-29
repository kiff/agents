package dynamodb_test

import (
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	ddb "github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/kiff/agents/run"
	"github.com/kiff/agents/store/dynamodb"
)

// roleKeys are the partition keys the alerts function's role may write, as
// infra/aws.sh gives them to it.
func roleKeys(t *testing.T) []string {
	t.Helper()
	script, err := os.ReadFile("../../infra/aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	_, role, ok := strings.Cut(string(script), `--role-name "$ALERTS_ROLE" --policy-name agents-kiffalerts`)
	role, _, end := strings.Cut(role, "\nEOF\n")
	m := regexp.MustCompile(`"dynamodb:PutItem"[^\n]*\n[^\n]*"dynamodb:LeadingKeys":(\[[^\]]*\])`).FindAllStringSubmatch(role, -1)
	if !ok || !end || len(m) != 1 {
		t.Fatalf("the alerts function's role isn't in infra/aws.sh as one statement that writes: %d found", len(m))
	}
	var keys []string
	if err := json.Unmarshal([]byte(m[0][1]), &keys); err != nil {
		t.Fatal(err)
	}
	return keys
}

// queues are the partition keys of the sweep's queues: each one that runs.go
// reads through due.
func queues(t *testing.T) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "runs.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	named, out := map[string]string{}, []string{}
	ast.Inspect(f, func(n ast.Node) bool {
		if v, ok := n.(*ast.ValueSpec); ok {
			for i, name := range v.Names {
				if i < len(v.Values) {
					if lit, ok := v.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
						named[name.Name], _ = strconv.Unquote(lit.Value)
					}
				}
			}
		}
		return true
	})
	ast.Inspect(f, func(n ast.Node) bool {
		c, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if sel, ok := c.Fun.(*ast.SelectorExpr); !ok || sel.Sel.Name != "due" {
			return true
		}
		id, ok := c.Args[1].(*ast.Ident)
		if !ok || named[id.Name] == "" {
			t.Fatalf("a queue is read by a key that isn't one of runs.go's named ones: %v", c.Args[1])
		}
		out = append(out, named[id.Name])
		return true
	})
	return out
}

// Recording an answer moves the run in the sweep's queues, in the write that
// records it: a queue the alerts function's role doesn't hold refuses the
// whole answer. So the role holds each of the store's queues, and no other.
func TestTheAlertsRoleHoldsEachQueue(t *testing.T) {
	var held []string
	for _, k := range roleKeys(t) {
		if !strings.HasSuffix(k, "|*") {
			held = append(held, k)
		}
	}
	want := queues(t)
	slices.Sort(held)
	slices.Sort(want)
	if len(want) == 0 || !slices.Equal(held, want) {
		t.Errorf("the alerts function's role holds the queues %q, and the store has %q", held, want)
	}
}

// touched is a table's client that keeps the partition key of each item it is
// asked for or told to write.
type touched struct {
	*ddb.Client
	keys map[string]bool
}

func (c touched) pk(item map[string]types.AttributeValue) {
	c.keys[item["pk"].(*types.AttributeValueMemberS).Value] = true
}

func (c touched) GetItem(ctx context.Context, in *ddb.GetItemInput, o ...func(*ddb.Options)) (*ddb.GetItemOutput, error) {
	c.pk(in.Key)
	return c.Client.GetItem(ctx, in, o...)
}

func (c touched) Query(ctx context.Context, in *ddb.QueryInput, o ...func(*ddb.Options)) (*ddb.QueryOutput, error) {
	c.keys[in.ExpressionAttributeValues[":pk"].(*types.AttributeValueMemberS).Value] = true
	return c.Client.Query(ctx, in, o...)
}

func (c touched) TransactWriteItems(ctx context.Context, in *ddb.TransactWriteItemsInput, o ...func(*ddb.Options)) (*ddb.TransactWriteItemsOutput, error) {
	for _, it := range in.TransactItems {
		switch {
		case it.Put != nil:
			c.pk(it.Put.Item)
		case it.Delete != nil:
			c.pk(it.Delete.Key)
		case it.Update != nil:
			c.pk(it.Update.Key)
		case it.ConditionCheck != nil:
			c.pk(it.ConditionCheck.Key)
		}
	}
	return c.Client.TransactWriteItems(ctx, in, o...)
}

// What the alerts function does with an answer, on a run that waits on two
// holds, touches no key its role would be refused.
func TestAnAnswerTouchesOnlyWhatTheAlertsRoleHolds(t *testing.T) {
	db := local(t)
	name, at := table(t, db), now()
	clock := func() time.Time { return at }
	rs := dynamodb.NewRunsAt(db, name, clock)
	r := run.New("t1", "refunds", "s1", run.BySchedule, "go", at)
	r.Source = "sch1"
	if err := rs.Create(ctx, r); err != nil {
		t.Fatal(err)
	}
	r, err := run.Claim(ctx, rs, "t1", r.ID, "i1", at.Add(15*time.Minute), at)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run.Save(ctx, rs, r, at, func(n *run.Run) error {
		n.Status, n.Paused = run.Paused, &run.Turn{}
		for _, ex := range []string{"exc_1", "exc_2"} {
			n.Requirements = append(n.Requirements, run.Requirement{CallID: "c" + ex, Tool: "pay", Exception: ex, Expires: at.Add(24 * time.Hour)})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	c := touched{Client: db, keys: map[string]bool{}}
	alerts := dynamodb.NewRunsAt(c, name, clock)
	if _, err := run.Answer(ctx, alerts, "t1", "exc_1", "approved", at); err != nil {
		t.Fatal(err)
	}
	if _, err := run.AnswerOn(ctx, alerts, "t1", r.ID, "exc_2", "approved", at); err != nil {
		t.Fatal(err)
	}
	role := roleKeys(t)
	for k := range c.keys {
		if !slices.ContainsFunc(role, func(may string) bool {
			prefix, any := strings.CutSuffix(may, "*")
			return k == may || any && strings.HasPrefix(k, prefix)
		}) {
			t.Errorf("recording an answer touches %q, which the alerts function's role is refused: it holds %q", k, role)
		}
	}
	if !c.keys["WK"] || !c.keys["WP"] {
		t.Errorf("the answers moved the run in neither queue of paused runs: %v", c.keys)
	}
}

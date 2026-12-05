package awslog

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"

	"github.com/kiff/agents/logsafe"
)

const message = "Hi Anna, the invoice for 12 rue Exemple is attached"

// An AWS call says its service, operation, status and AWS's own code, never
// AWS's message, which can quote an item's values.
func TestAnAWSCallSaysItsCodesNeverAWSsMessage(t *testing.T) {
	logsafe.Describe(Parts)
	api := &smithy.GenericAPIError{Code: "ValidationException", Message: "One or more parameter values were invalid: " + message}
	resp := &awshttp.ResponseError{ResponseError: &smithyhttp.ResponseError{Response: &smithyhttp.Response{Response: &http.Response{StatusCode: 400}}, Err: api}}
	err := fmt.Errorf("dynamodb: putting the run: %w", &smithy.OperationError{ServiceID: "DynamoDB", OperationName: "PutItem", Err: resp})
	why := logsafe.Why(err)
	for _, want := range []string{"aws:DynamoDB.PutItem", "http:400", "aws_code:ValidationException"} {
		if !strings.Contains(why, want) {
			t.Errorf("%q doesn't say %s", why, want)
		}
	}
	if strings.Contains(why, "invoice") || strings.Contains(why, "invalid") {
		t.Errorf("%q carries AWS's message", why)
	}
	// An APIError outside an AWS call isn't read.
	if p := Parts(api); p != nil {
		t.Errorf("read %v of an error no AWS call made", p)
	}
}

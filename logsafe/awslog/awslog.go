// Package awslog is the AWS SDK's describer for logsafe: of an AWS call's
// error, its service and operation and AWS's error code, read from the
// SDK's own types, never from AWS's message, which can quote an item's
// values.
package awslog

import (
	"errors"

	"github.com/aws/smithy-go"
)

// Parts says, of an error from an AWS call, "aws:<Service>.<Operation>"
// and "aws_code:<code>". Only a *smithy.OperationError is read, and the
// code only from the smithy.APIError it wraps: the SDK makes both for each
// call it sends, and fills the code with AWS's fixed error type.
func Parts(err error) []string {
	var op *smithy.OperationError
	if !errors.As(err, &op) {
		return nil
	}
	parts := []string{"aws:" + op.Service() + "." + op.Operation()}
	var api smithy.APIError
	if errors.As(op.Err, &api) {
		parts = append(parts, "aws_code:"+api.ErrorCode())
	}
	return parts
}

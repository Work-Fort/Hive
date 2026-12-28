// SPDX-License-Identifier: Apache-2.0
package domain

import "errors"

// RemoteAPIError is a non-2xx answer of a service that Hive calls. Adapters
// return it; transport failures are other errors.
type RemoteAPIError interface {
	error
	// HTTPStatus is the status code of the answer.
	HTTPStatus() int
	// Refusal reports whether the service answered that it did not do the
	// call, with its reason. Otherwise the outcome is unknown.
	Refusal() (RefusalCode, bool)
	// Answer is what the service answered.
	Answer() RemoteAnswer
}

// RemoteAnswer is the content of a non-2xx answer.
type RemoteAnswer struct {
	// Status is the HTTP status code.
	Status int
	// Detail is the service's message, clipped and without secrets.
	Detail string
	// Check is the machine-readable check of the error body; empty when the
	// service sent none.
	Check string
	// RetryAfterSec is the Retry-After header in seconds; 0 when absent.
	RetryAfterSec int
}

// AsRemoteAnswer returns the answer in err. ok is false when err is no
// RemoteAPIError: the service could not be asked, or its answer not be read.
func AsRemoteAnswer(err error) (a RemoteAnswer, ok bool) {
	var re RemoteAPIError
	if !errors.As(err, &re) {
		return RemoteAnswer{}, false
	}
	return re.Answer(), true
}

// RefusalCode is why a service refused a call.
type RefusalCode string

const (
	// RefusalOther is a refusal without a reason, or with one that Hive
	// treats no differently.
	RefusalOther         RefusalCode = ""
	RefusalNameTaken     RefusalCode = "name_taken"
	RefusalLimitExceeded RefusalCode = "limit_exceeded"
	RefusalInUse         RefusalCode = "in_use"
	RefusalChanged       RefusalCode = "changed"
	RefusalDenied        RefusalCode = "denied"
)

// Refused reports whether err is a service's answer that it did not do a
// call, with its reason. Any other error leaves the outcome unknown: the
// request may have taken effect, so it must be repeated with the same
// idempotency key and never with a new one.
func Refused(err error) (RefusalCode, bool) {
	var re RemoteAPIError
	if !errors.As(err, &re) {
		return RefusalOther, false
	}
	return re.Refusal()
}

// RemoteStatus returns the HTTP status of a RemoteAPIError, 0 for any other
// error.
func RemoteStatus(err error) int {
	var re RemoteAPIError
	if !errors.As(err, &re) {
		return 0
	}
	return re.HTTPStatus()
}

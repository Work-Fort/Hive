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

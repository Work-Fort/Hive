// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"syscall"

	"github.com/Work-Fort/Hive/internal/domain"
)

// FlowHoldsCheckName is the health check that proves Hive can read holds
// from Flow.
const FlowHoldsCheckName = "flow_holds"

// FlowHoldsProbeAgent is the agent ID the flow_holds check looks up. Any ID
// works: the check only needs Flow to answer the read.
const FlowHoldsProbeAgent = "hive-health-probe"

// HoldLookup is the read-only Flow hold lookup the flow_holds check uses.
type HoldLookup interface {
	ActiveHold(ctx context.Context, agentID string) domain.HoldResult
}

// FlowHoldsCheck returns a health check that makes one read-only hold lookup
// in Flow, so a missing agent_control:read grant or a broken route shows up
// before a wake or replacement answers 503 hold_unavailable. It only reports;
// it never changes how holds gate wake or replacement.
func FlowHoldsCheck(holds HoldLookup) CheckFunc {
	return func(ctx context.Context) CheckResult {
		r := holds.ActiveHold(ctx, FlowHoldsProbeAgent)
		switch {
		case r.State == domain.HoldClear || r.State == domain.HoldHeld:
			return CheckResult{Severity: SeverityOK, Message: "Hive can read holds from Flow"}
		case r.HTTPStatus == http.StatusForbidden:
			return CheckResult{Severity: SeverityError, Message: "Flow refused the hold lookup (HTTP 403): Hive's service identity needs the agent_control:read grant in Flow's policy"}
		case r.HTTPStatus == http.StatusUnauthorized:
			return CheckResult{Severity: SeverityError, Message: "Flow did not accept Hive's credentials for the hold lookup (HTTP 401)"}
		case r.HTTPStatus == 0:
			// The transport error names Flow's address; /v1/health must not.
			return CheckResult{Severity: SeverityWarning, Message: unreachable(r.Err)}
		case r.HTTPStatus >= 500:
			return CheckResult{Severity: SeverityWarning, Message: r.Describe()}
		case r.HTTPStatus >= 400:
			return CheckResult{Severity: SeverityError, Message: fmt.Sprintf("%s: check --flow-url (HIVE_FLOW_URL) points at Flow", r.Describe())}
		default:
			// A 2xx (or redirect) without a usable answer.
			return CheckResult{Severity: SeverityWarning, Message: r.Describe()}
		}
	}
}

func unreachable(err error) string {
	const msg = "the Flow hold lookup is unavailable: "
	var ne net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()):
		return msg + "Flow did not answer in time"
	case errors.Is(err, syscall.ECONNREFUSED):
		return msg + "Flow refused the connection"
	case err != nil && !errors.As(err, &ne):
		// Not a network error (for example the token file): no address in it.
		return msg + err.Error()
	default:
		return msg + "Flow could not be reached"
	}
}

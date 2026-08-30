package api

import "fmt"

// Error kinds. Every error the client returns carries exactly one of these.
const (
	KindAuth           = "auth"
	KindForbidden      = "forbidden"
	KindNotFound       = "not_found"
	KindValidation     = "validation"
	KindConflict       = "conflict"
	KindRateLimited    = "rate_limited"
	KindServer         = "server"
	KindTransport      = "transport"
	KindOutcomeUnknown = "outcome_unknown"
	KindIncomplete     = "incomplete"
	KindUsage          = "usage"
)

// Error is the single error type the client returns, shaped for JSON output.
type Error struct {
	Kind    string `json:"kind"`
	Message string `json:"error"`
	Status  int    `json:"status,omitempty"`
	Details any    `json:"details"`
}

func (e *Error) Error() string { return e.Message }

// Usagef builds a caller-error: something wrong before any request is sent.
func Usagef(format string, a ...any) *Error {
	return &Error{Kind: KindUsage, Message: fmt.Sprintf(format, a...)}
}

func kindForStatus(status int) string {
	switch {
	case status == 401:
		return KindAuth
	case status == 403:
		return KindForbidden
	case status == 404 || status == 410:
		return KindNotFound
	// 409 is a state conflict (setup already done, username taken, stale
	// update), 412 a failed If-Match precondition. Both mean: re-read the
	// resource, then decide — which is a different move than fixing the
	// request (validation) or retrying (server), so they get their own kind.
	case status == 409 || status == 412:
		return KindConflict
	case status == 429:
		return KindRateLimited
	case status >= 500:
		return KindServer
	default:
		return KindValidation
	}
}

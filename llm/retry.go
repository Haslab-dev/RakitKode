package llm

import (
	"errors"
	"math/rand"
	"net"
	"strings"
	"time"
)

const retryAfterCap = 60 * time.Minute

// RetryKind classifies provider failures into distinct retry budgets.
type RetryKind int

const (
	RetryTransient RetryKind = iota
	RetryConnect
	RetryRateLimit
	RetryTimeout
)

// RetryPolicy configures per-failure-kind retry budgets and backoff delays.
type RetryPolicy struct {
	BaseDelay           time.Duration
	MaxDelay            time.Duration
	MaxRetries          int
	MaxTimeoutRetries   int
	MaxTransientRetries int
}

// DefaultRetryPolicy returns a RetryPolicy aligned with the package's
// configured retryBaseDelay and maxRetryAttempts.
func DefaultRetryPolicy() RetryPolicy {
	maxAttempts := maxRetryAttempts
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	maxRetries := maxAttempts - 1
	return RetryPolicy{
		BaseDelay:           retryBaseDelay,
		MaxDelay:            retryMaxDelay,
		MaxRetries:          maxRetries,
		MaxTimeoutRetries:   maxRetries,
		MaxTransientRetries: maxRetries,
	}
}

// RetryState tracks spent retry attempts across distinct failure budgets for a single request.
type RetryState struct {
	policy RetryPolicy
	spent  [5]int // 0=Transient, 1=HintedRateLimit, 2=RateLimit, 3=Timeout, 4=Connect
}

// NewRetryState initializes a RetryState from policy.
func NewRetryState(policy RetryPolicy) *RetryState {
	return &RetryState{policy: policy}
}

// BookRetry records a failure of kind (with optional server-sent Retry-After hint)
// and returns (waitDuration, true) if another attempt is allowed, or (0, false) if exhausted.
func (s *RetryState) BookRetry(kind RetryKind, hint time.Duration) (time.Duration, bool) {
	idx := 0
	limit := s.policy.MaxTransientRetries
	switch kind {
	case RetryTransient:
		idx = 0
		limit = s.policy.MaxTransientRetries
	case RetryRateLimit:
		if hint > 0 {
			idx = 1
			// Hinted rate limits still respect an upper attempt cap in Go client
			// so non-streaming/test callers remain bounded, while obeying Retry-After.
			limit = s.policy.MaxRetries
			if limit < 2 {
				limit = 2
			}
		} else {
			idx = 2
			limit = s.policy.MaxRetries
		}
	case RetryTimeout:
		idx = 3
		limit = s.policy.MaxTimeoutRetries
	case RetryConnect:
		idx = 4
		limit = s.policy.MaxRetries
	}

	if s.spent[idx] >= limit {
		return 0, false
	}
	s.spent[idx]++
	attempt := s.spent[idx]

	if hint > 0 {
		if hint > retryAfterCap {
			hint = retryAfterCap
		}
		return hint, true
	}

	base := s.policy.BaseDelay
	if base <= 0 {
		base = time.Millisecond
	}
	maxD := s.policy.MaxDelay
	if maxD < base {
		maxD = base
	}
	d := base << (attempt - 1)
	if d > maxD || d <= 0 {
		d = maxD
	}
	jitter := time.Duration(rand.Int63n(int64(base)))
	return d + jitter, true
}

// ClassifyHTTPStatus maps an HTTP status code to a RetryKind and whether it is retryable.
func ClassifyHTTPStatus(statusCode int) (RetryKind, bool) {
	switch statusCode {
	case 429:
		return RetryRateLimit, true
	case 408:
		return RetryTimeout, true
	case 425, 500, 502, 503, 504, 529:
		return RetryTransient, true
	default:
		return RetryTransient, false
	}
}

// ClassifyTransportError distinguishes connection-refused/DNS errors from timeouts
// and mid-connection transient failures.
func ClassifyTransportError(err error) RetryKind {
	if err == nil {
		return RetryTransient
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return RetryTimeout
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "connection refused") ||
		strings.Contains(msg, "no such host") ||
		strings.Contains(msg, "dial tcp") {
		return RetryConnect
	}
	if strings.Contains(msg, "timeout") || strings.Contains(msg, "deadline exceeded") {
		return RetryTimeout
	}
	return RetryTransient
}

// IsThinkingUnboundError reports whether an error indicates that thinking/reasoning
// signatures in history are no longer valid for the current prefix or model.
func IsThinkingUnboundError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "thinking") &&
		(strings.Contains(msg, "signature") ||
			strings.Contains(msg, "modified") ||
			strings.Contains(msg, "invalid") ||
			strings.Contains(msg, "model_binding_mismatch"))
}

// IsAuthError reports whether an error is an authentication/authorization failure (401/403).
func IsAuthError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "status 401") ||
		strings.Contains(msg, "status 403") ||
		strings.Contains(msg, "authentication_error") ||
		strings.Contains(msg, "invalid api key")
}

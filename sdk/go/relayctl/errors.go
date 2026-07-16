package relayctl

import (
	"errors"
	"fmt"
	"time"
)

var (
	ErrRateLimited     = errors.New("relayctl: rate limited")
	ErrTimeout         = errors.New("relayctl: request timed out")
	ErrInvalidResponse = errors.New("relayctl: invalid response")
)

// APIError is returned for a non-2xx RelayCtl response. RetryAfter is populated
// from Retry-After when the server supplies either seconds or an HTTP date.
type APIError struct {
	StatusCode int
	Code       string
	Message    string
	RequestID  string
	RetryAfter time.Duration
}

func (e *APIError) Error() string {
	if e == nil {
		return "relayctl: API request failed"
	}
	if e.Code != "" {
		return fmt.Sprintf("relayctl: API request failed (%d %s): %s", e.StatusCode, e.Code, e.Message)
	}
	return fmt.Sprintf("relayctl: API request failed (%d): %s", e.StatusCode, e.Message)
}

func (e *APIError) Is(target error) bool {
	return target == ErrRateLimited && e != nil && e.StatusCode == 429
}

// TimeoutError preserves the transport error while allowing errors.Is checks
// against both ErrTimeout and context.DeadlineExceeded.
type TimeoutError struct {
	Err error
}

func (e *TimeoutError) Error() string {
	return ErrTimeout.Error()
}

func (e *TimeoutError) Unwrap() error {
	return e.Err
}

func (e *TimeoutError) Is(target error) bool {
	return target == ErrTimeout || errors.Is(e.Err, target)
}

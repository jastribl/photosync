package photos

import (
	"errors"
	"strings"
)

// ErrorKind is what kind of Photos API failure an error is, so the
// caller can decide whether (and how fast) to retry it.
type ErrorKind int

const (
	// KindOther is an error this code does not recognise as retryable:
	// a 4xx that is not a quota error (including the anchor-missing
	// 400 the caller handles), an auth failure, or a non-API error.
	KindOther ErrorKind = iota
	// KindRateLimit is a 429 for a per-minute limit: slow down and
	// retry. The daily quota is KindDailyQuota instead.
	KindRateLimit
	// KindDailyQuota is a 429 for a per-day limit: stop, it resets
	// daily, so retrying cannot help.
	KindDailyQuota
	// KindServerError is a 5xx (or a transport failure): transient,
	// so retry fast, capped.
	KindServerError
	// KindAuthExpired is a dead refresh token (invalid_grant):
	// retrying cannot help; the user must re-authenticate.
	KindAuthExpired
)

// QuotaViolation is one entry of a google.rpc.QuotaFailure detail: which
// quota was exceeded and what its limit is.
type QuotaViolation struct {
	QuotaMetric string `json:"quotaMetric"`
	QuotaID     string `json:"quotaId"`
	QuotaValue  string `json:"quotaValue"`
}

// ClassifyError reports what kind of Photos API failure err is. It
// returns KindOther for errors that are not API errors.
func ClassifyError(err error) ErrorKind {
	if IsAuthExpired(err) {
		return KindAuthExpired
	}
	var apiErr *ErrorResponse
	if !errors.As(err, &apiErr) || apiErr == nil {
		return KindOther
	}
	return ClassifyAPIError(apiErr)
}

// ClassifyAPIError reports what kind of failure an API error is. It
// reads the quota the error names, in order of precision: the
// structured QuotaFailure violations, then the ErrorInfo reason, then
// the message text ("Quota exceeded for quota metric 'Requests' and
// limit 'Requests per minute' ..."). A 429 that names no limit is
// treated as a rate limit — the daily-quota case is named explicitly
// by the API, so an unnamed 429 is far more likely to be the
// per-minute limit — and the retry for it is capped, so a wrong guess
// costs minutes, not a stuck run.
func ClassifyAPIError(e *ErrorResponse) ErrorKind {
	if e == nil {
		return KindOther
	}
	if _, limit, ok := e.QuotaLimit(); ok {
		lower := strings.ToLower(limit)
		if strings.Contains(lower, "minute") {
			return KindRateLimit
		}
		if strings.Contains(lower, "day") {
			return KindDailyQuota
		}
	}
	for _, d := range e.Details {
		if d.Reason == "RATE_LIMIT_EXCEEDED" {
			return KindRateLimit
		}
		if d.Reason == "QUOTA_EXCEEDED" {
			return KindDailyQuota
		}
	}
	if e.Status == "RESOURCE_EXHAUSTED" || e.Code == 429 {
		return KindRateLimit
	}
	if e.Code >= 500 && e.Code < 600 {
		return KindServerError
	}
	switch e.Status {
	case "INTERNAL", "UNAVAILABLE", "DEADLINE_EXCEEDED":
		return KindServerError
	}
	return KindOther
}

// QuotaLimit returns the quota metric and limit named by this error,
// e.g. ("photoslibrary.googleapis.com/requests", "RequestsPerMinute")
// from a QuotaFailure violation, or ("Requests", "Requests per day")
// from the message. ok is false when the error names no quota.
func (e *ErrorResponse) QuotaLimit() (metric, limit string, ok bool) {
	for _, d := range e.Details {
		for _, v := range d.Violations {
			if v.QuotaMetric != "" || v.QuotaID != "" {
				return v.QuotaMetric, v.QuotaID, true
			}
		}
	}
	return parseQuotaMessage(e.Message)
}

// QuotaDescription renders the named limit for a log line, e.g.
// "limit 'Requests per minute'", or "" when the error names none.
func (e *ErrorResponse) QuotaDescription() string {
	_, limit, ok := e.QuotaLimit()
	if !ok {
		return ""
	}
	return "limit '" + limit + "'"
}

// parseQuotaMessage reads the quota metric and limit out of an error
// message of the form "Quota exceeded for quota metric 'Requests' and
// limit 'Requests per day' of service ...".
func parseQuotaMessage(msg string) (metric, limit string, ok bool) {
	metric = between(msg, "quota metric '", "'")
	limit = between(msg, "limit '", "'")
	if metric == "" || limit == "" {
		return "", "", false
	}
	return metric, limit, true
}

func between(s, start, end string) string {
	i := strings.Index(s, start)
	if i < 0 {
		return ""
	}
	s = s[i+len(start):]
	j := strings.Index(s, end)
	if j < 0 {
		return ""
	}
	return s[:j]
}

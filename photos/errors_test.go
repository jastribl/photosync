package photos

import (
	"testing"
)

func TestClassifyAPIError(t *testing.T) {
	rateLimitMsg := "Quota exceeded for quota metric 'Requests' and limit 'Requests per minute' of service 'photoslibrary.googleapis.com' for consumer 'project_number:123'."
	dailyMsg := "Quota exceeded for quota metric 'Requests' and limit 'Requests per day' of service 'photoslibrary.googleapis.com' for consumer 'project_number:123'."

	cases := []struct {
		name string
		err  *ErrorResponse
		want ErrorKind
	}{
		{
			"per-minute limit in the message is a rate limit",
			&ErrorResponse{Code: 429, Status: "RESOURCE_EXHAUSTED", Message: rateLimitMsg},
			KindRateLimit,
		},
		{
			"per-day limit in the message is the daily quota",
			&ErrorResponse{Code: 429, Status: "RESOURCE_EXHAUSTED", Message: dailyMsg},
			KindDailyQuota,
		},
		{
			"per-minute quota violation is a rate limit",
			&ErrorResponse{Code: 429, Status: "RESOURCE_EXHAUSTED", Details: []ErrorDetails{
				{AtType: "type.googleapis.com/google.rpc.QuotaFailure", Violations: []QuotaViolation{
					{QuotaMetric: "photoslibrary.googleapis.com/requests", QuotaID: "RequestsPerMinute"},
				}},
			}},
			KindRateLimit,
		},
		{
			"per-day quota violation is the daily quota",
			&ErrorResponse{Code: 429, Status: "RESOURCE_EXHAUSTED", Details: []ErrorDetails{
				{AtType: "type.googleapis.com/google.rpc.QuotaFailure", Violations: []QuotaViolation{
					{QuotaMetric: "photoslibrary.googleapis.com/requests", QuotaID: "RequestsPerDay"},
				}},
			}},
			KindDailyQuota,
		},
		{
			"RATE_LIMIT_EXCEEDED reason is a rate limit",
			&ErrorResponse{Code: 429, Status: "RESOURCE_EXHAUSTED", Details: []ErrorDetails{
				{AtType: "type.googleapis.com/google.rpc.ErrorInfo", Reason: "RATE_LIMIT_EXCEEDED"},
			}},
			KindRateLimit,
		},
		{
			"QUOTA_EXCEEDED reason is the daily quota",
			&ErrorResponse{Code: 429, Status: "RESOURCE_EXHAUSTED", Details: []ErrorDetails{
				{AtType: "type.googleapis.com/google.rpc.ErrorInfo", Reason: "QUOTA_EXCEEDED"},
			}},
			KindDailyQuota,
		},
		{
			"unnamed 429 is treated as a rate limit",
			&ErrorResponse{Code: 429, Status: "RESOURCE_EXHAUSTED", Message: "Quota exceeded."},
			KindRateLimit,
		},
		{
			"503 is a server error",
			&ErrorResponse{Code: 503, Status: "UNAVAILABLE", Message: "The service is currently unavailable."},
			KindServerError,
		},
		{
			"500 by status is a server error",
			&ErrorResponse{Code: 500, Status: "INTERNAL", Message: "Internal error."},
			KindServerError,
		},
		{
			"anchor-missing 400 is not retryable",
			&ErrorResponse{Code: 400, Status: "INVALID_ARGUMENT", Message: "Invalid media item ID."},
			KindOther,
		},
		{
			"permission denied is not retryable",
			&ErrorResponse{Code: 403, Status: "PERMISSION_DENIED", Message: "The caller does not have permission."},
			KindOther,
		},
	}
	for _, tc := range cases {
		if got := ClassifyAPIError(tc.err); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
	if got := ClassifyAPIError(nil); got != KindOther {
		t.Errorf("nil error: got %v, want KindOther", got)
	}
	if got := ClassifyError(nil); got != KindOther {
		t.Errorf("ClassifyError(nil): got %v, want KindOther", got)
	}
}

func TestQuotaLimit(t *testing.T) {
	// Structured violations win over the message.
	e := &ErrorResponse{
		Code: 429, Status: "RESOURCE_EXHAUSTED",
		Message: "Quota exceeded for quota metric 'Requests' and limit 'Requests per day' of service 'photoslibrary.googleapis.com'.",
		Details: []ErrorDetails{{Violations: []QuotaViolation{
			{QuotaMetric: "photoslibrary.googleapis.com/requests", QuotaID: "RequestsPerMinute"},
		}}},
	}
	if metric, limit, ok := e.QuotaLimit(); !ok || limit != "RequestsPerMinute" {
		t.Errorf("violations should win: got (%q, %q, %v)", metric, limit, ok)
	}
	if got := e.QuotaDescription(); got != "limit 'RequestsPerMinute'" {
		t.Errorf("QuotaDescription: got %q", got)
	}

	// No violations: the message is parsed.
	e = &ErrorResponse{
		Code: 429, Status: "RESOURCE_EXHAUSTED",
		Message: "Quota exceeded for quota metric 'Requests' and limit 'Requests per day' of service 'photoslibrary.googleapis.com' for consumer 'project_number:123'.",
	}
	if metric, limit, ok := e.QuotaLimit(); !ok || metric != "Requests" || limit != "Requests per day" {
		t.Errorf("message should parse: got (%q, %q, %v)", metric, limit, ok)
	}
	if got := e.QuotaDescription(); got != "limit 'Requests per day'" {
		t.Errorf("QuotaDescription: got %q", got)
	}

	// No quota named anywhere.
	e = &ErrorResponse{Code: 503, Status: "UNAVAILABLE", Message: "The service is currently unavailable."}
	if _, _, ok := e.QuotaLimit(); ok {
		t.Error("a server error should name no quota")
	}
	if got := e.QuotaDescription(); got != "" {
		t.Errorf("QuotaDescription should be empty, got %q", got)
	}
}

func TestParseQuotaMessage(t *testing.T) {
	metric, limit, ok := parseQuotaMessage("Quota exceeded for quota metric 'Requests' and limit 'Requests per minute' of service 'x'.")
	if !ok || metric != "Requests" || limit != "Requests per minute" {
		t.Errorf("got (%q, %q, %v)", metric, limit, ok)
	}
	if _, _, ok := parseQuotaMessage("something else went wrong"); ok {
		t.Error("a message with no quota should not parse")
	}
	if _, _, ok := parseQuotaMessage(""); ok {
		t.Error("an empty message should not parse")
	}
}

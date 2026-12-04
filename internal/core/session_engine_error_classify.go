package core

import (
	"strings"
)

// ErrorClassification is the privacy-safe telemetry view of a model error.
type ErrorClassification struct {
	Diagnostic           string
	SafeMessage          *[2]string
	Category, Subtype    string
	Code                 *string
	HTTPStatus           *uint64
	ClassificationSource string
	Retryable            bool
}

// ClassifyErrorMessage maps known HTTP statuses and network signatures to fixed labels; raw text is never included.
func ClassifyErrorMessage(message string) ErrorClassification {
	low := strings.ToLower(message)
	subtype := "unknown"
	var status *uint64
	for i := 0; i+2 < len(message); i++ {
		s := message[i : i+3]
		if (s[0] == '4' || s[0] == '5') && s[1] >= '0' && s[1] <= '9' && s[2] >= '0' && s[2] <= '9' && (i == 0 || message[i-1] < '0' || message[i-1] > '9') && (i+3 == len(message) || message[i+3] < '0' || message[i+3] > '9') {
			n := uint64((s[0]-'0')*100 + (s[1]-'0')*10 + s[2] - '0')
			status = &n
			switch n {
			case 401, 403:
				subtype = "authentication_rejected"
			case 402:
				subtype = "insufficient_balance"
			case 404:
				subtype = "model_access_denied"
			case 408:
				subtype = "timeout"
			case 413:
				subtype = "context_limit"
			case 429:
				subtype = "rate_limited"
			default:
				if n >= 500 {
					subtype = "provider_unavailable"
				}
			}
			break
		}
	}
	source := "http_status"
	if status == nil {
		source = "unknown"
		switch {
		case strings.Contains(low, "timeout"):
			subtype = "timeout"
			source = "transport_disclosure"
		case strings.Contains(low, "connection error"), strings.Contains(low, "unable to connect"), strings.Contains(low, "fetch failed"):
			subtype = "network_error"
			source = "transport_disclosure"
		case strings.Contains(low, "cancelled"), strings.Contains(low, "canceled"):
			subtype = "cancelled"
			source = "typed_error"
		}
	}
	diagnostic := "An error occurred; private error details were omitted."
	switch subtype {
	case "timeout":
		diagnostic = "The operation timed out."
	case "network_error":
		diagnostic = "A network connection failed."
	case "authentication_rejected":
		diagnostic = "Provider rejected authentication; the underlying reason is unknown."
	case "rate_limited":
		diagnostic = "Provider rate limit exceeded."
	case "provider_unavailable":
		diagnostic = "The provider is temporarily unavailable."
	case "cancelled":
		diagnostic = "Request was aborted."
	case "context_limit":
		diagnostic = "The request exceeded the model context limit."
	}
	category := subtype
	if subtype == "unknown" {
		category = "other"
	}
	retry := subtype == "timeout" || subtype == "network_error" || subtype == "rate_limited" || subtype == "provider_unavailable"
	return ErrorClassification{Diagnostic: diagnostic, Category: category, Subtype: subtype, HTTPStatus: status, ClassificationSource: source, Retryable: retry}
}

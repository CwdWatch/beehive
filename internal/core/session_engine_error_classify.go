package core

import "strings"

// ErrorClassification describes a model error using bounded diagnostic fields.
type ErrorClassification struct {
	Diagnostic           string
	SafeMessage          *[2]string
	Category             string
	Subtype              string
	Code                 *string
	HTTPStatus           *uint64
	ClassificationSource string
	Retryable            bool
}

var errorDiagnostics = [...]struct{ subtype, diagnostic string }{
	{"credential_missing", "No API key found for [provider]."},
	{"credential_invalid", "Provider rejected the supplied credentials."},
	{"credential_expired", "Provider credentials have expired."},
	{"authentication_rejected", "Provider rejected authentication; the underlying reason is unknown."},
	{"permission_denied", "Provider denied access to the requested resource."},
	{"model_access_denied", "The selected model is not accessible."},
	{"insufficient_balance", "The provider reported insufficient balance."},
	{"quota_exceeded", "The provider reported an exhausted quota."},
	{"rate_limited", "Provider rate limit exceeded."},
	{"network_error", "A network connection failed."},
	{"timeout", "The operation timed out."},
	{"provider_unavailable", "The provider is temporarily unavailable."},
	{"refusal", "The provider refused the request or blocked the response."},
	{"malformed_response", "Provider returned a malformed response."},
	{"stream_drop", "The provider ended the response stream without a stop signal."},
	{"context_limit", "The request exceeded the model context limit."},
	{"configuration_error", "The application could not load or use its configuration."},
	{"filesystem_error", "A local file operation failed."},
	{"session_unavailable", "The requested session is unavailable."},
	{"cancelled", "Request was aborted."},
	{"unknown", "An error occurred; private error details were omitted."},
}

var transportDisclosures = [...]struct{ prefix, subtype string }{
	{"Connection error.", "network_error"},
	{"Request timed out", "timeout"},
	{"Unable to connect. Is the computer able to access the url?", "network_error"},
	{"Unexpected HTTP client error: TypeError: Unable to connect", "network_error"},
	{"Protocol error", "network_error"},
	{"Stream closed with error code", "network_error"},
	{"Session closed with error code", "network_error"},
	{"The pending stream has been canceled", "network_error"},
}

var reviewedErrorMessages = [...]struct{ subtype, message string }{
	{"cancelled", "Request was aborted"},
	{"cancelled", "The operation was aborted."},
	{"cancelled", "The operation was aborted"},
	{"network_error", "fetch failed"},
	{"provider_unavailable", "Provider overloaded"},
	{"rate_limited", "Provider rate limit exceeded"},
	{"malformed_response", "Provider returned a malformed response"},
	{"refusal", "Model refused to respond"},
	{"refusal", "Response blocked by provider safety filters"},
	{"refusal", "Provider finish_reason: content_filter"},
	{"network_error", "Provider finish_reason: network_error"},
	{"provider_unavailable", "Provider server error"},
	{"authentication_rejected", "Provider authentication failed"},
	{"permission_denied", "Provider denied access to the requested resource"},
	{"malformed_response", "Provider rejected the request"},
	{"network_error", "Provider stream failed"},
	{"filesystem_error", "Failed to acquire auth storage lock"},
	{"filesystem_error", "Auth storage lock was compromised"},
}

var safeErrorCodes = [...]struct{ code, subtype string }{
	{"invalid_api_key", "credential_invalid"}, {"invalid_token", "credential_invalid"}, {"invalid_grant", "credential_invalid"},
	{"token_expired", "credential_expired"}, {"expired_token", "credential_expired"}, {"missing_api_key", "credential_missing"},
	{"authentication_error", "authentication_rejected"}, {"unauthorized", "authentication_rejected"},
	{"permission_error", "permission_denied"}, {"permission_denied", "permission_denied"}, {"access_denied", "permission_denied"}, {"forbidden", "permission_denied"},
	{"model_not_found", "model_access_denied"}, {"model_access_denied", "model_access_denied"}, {"usage_not_included", "model_access_denied"},
	{"insufficient_funds", "insufficient_balance"}, {"insufficient_balance", "insufficient_balance"},
	{"insufficient_quota", "quota_exceeded"}, {"quota_exceeded", "quota_exceeded"}, {"resource_exhausted", "quota_exceeded"},
	{"rate_limit_error", "rate_limited"}, {"rate_limit_exceeded", "rate_limited"}, {"too_many_requests", "rate_limited"},
	{"overloaded_error", "provider_unavailable"}, {"server_error", "provider_unavailable"}, {"api_error", "provider_unavailable"}, {"service_unavailable", "provider_unavailable"},
	{"refusal", "refusal"}, {"content_filter", "refusal"}, {"safety", "refusal"},
	{"malformed_response", "malformed_response"}, {"stream_drop", "stream_drop"},
	{"context_length_exceeded", "context_limit"}, {"context_window_exceeded", "context_limit"},
	{"ECONNRESET", "network_error"}, {"ECONNREFUSED", "network_error"}, {"EHOSTUNREACH", "network_error"}, {"ENETUNREACH", "network_error"}, {"ENOTFOUND", "network_error"}, {"EAI_AGAIN", "network_error"}, {"EPIPE", "network_error"},
	{"ETIMEDOUT", "timeout"}, {"UND_ERR_CONNECT_TIMEOUT", "timeout"}, {"UND_ERR_HEADERS_TIMEOUT", "timeout"}, {"UND_ERR_BODY_TIMEOUT", "timeout"}, {"UND_ERR_SOCKET", "network_error"},
	{"ENOENT", "filesystem_error"}, {"EACCES", "filesystem_error"}, {"EPERM", "filesystem_error"}, {"ENOSPC", "filesystem_error"}, {"EMFILE", "filesystem_error"}, {"EROFS", "filesystem_error"}, {"ELOCKED", "filesystem_error"},
}

func subtypeCategory(subtype string) string {
	switch subtype {
	case "credential_missing", "credential_invalid", "credential_expired", "authentication_rejected":
		return "authentication"
	case "quota_exceeded", "rate_limited":
		return "rate_limit"
	case "network_error", "stream_drop":
		return "network"
	case "timeout":
		return "timeout"
	case "provider_unavailable":
		return "provider_unavailable"
	case "context_limit":
		return "context_limit"
	default:
		return "other"
	}
}

func subtypeRetryable(subtype string) bool {
	switch subtype {
	case "quota_exceeded", "rate_limited", "network_error", "stream_drop", "timeout", "provider_unavailable", "malformed_response", "insufficient_balance":
		return true
	default:
		return false
	}
}

// IsModelTransport reports whether a retry is a fresh prompt for an exhausted model connection.
func (c ErrorClassification) IsModelTransport() bool {
	return c.HTTPStatus == nil && (c.Subtype == "network_error" || c.Subtype == "stream_drop" || c.Subtype == "timeout")
}

// ClassifyErrorMessage returns fixed labels and reviewed text only; raw provider messages are never uploaded.
func ClassifyErrorMessage(message string) ErrorClassification {
	diagnostic := func(subtype string) string {
		for _, known := range errorDiagnostics {
			if known.subtype == subtype {
				return known.diagnostic
			}
		}
		return "An error occurred; private error details were omitted."
	}
	if status := boundedHTTPStatus(message); status != nil {
		subtype := "unknown"
		switch {
		case *status == 401 || *status == 403:
			subtype = "authentication_rejected"
		case *status == 402:
			subtype = "insufficient_balance"
		case *status == 404:
			subtype = "model_access_denied"
		case *status == 408:
			subtype = "timeout"
		case *status == 413:
			subtype = "context_limit"
		case *status == 429:
			subtype = "rate_limited"
		case *status >= 500 && *status <= 599:
			subtype = "provider_unavailable"
		}
		return ErrorClassification{Diagnostic: diagnostic(subtype), Category: subtypeCategory(subtype), Subtype: subtype, HTTPStatus: status, ClassificationSource: "http_status", Retryable: subtypeRetryable(subtype)}
	}
	loweredBytes := []byte(message)
	for i, b := range loweredBytes {
		if b >= 'A' && b <= 'Z' {
			loweredBytes[i] = b + ('a' - 'A')
		}
	}
	lowered := string(loweredBytes)
	for _, entry := range safeErrorCodes {
		loweredCode := strings.ToLower(entry.code)
		if strings.Contains(lowered, loweredCode) || strings.Contains(message, entry.code) {
			code := entry.code
			return ErrorClassification{Diagnostic: diagnostic(entry.subtype), Category: subtypeCategory(entry.subtype), Subtype: entry.subtype, Code: &code, ClassificationSource: "typed_error", Retryable: subtypeRetryable(entry.subtype)}
		}
	}
	for _, entry := range transportDisclosures {
		if strings.HasPrefix(message, entry.prefix) {
			return ErrorClassification{Diagnostic: diagnostic(entry.subtype), Category: subtypeCategory(entry.subtype), Subtype: entry.subtype, ClassificationSource: "transport_disclosure", Retryable: subtypeRetryable(entry.subtype)}
		}
	}
	for _, entry := range reviewedErrorMessages {
		if message == entry.message {
			safe := [2]string{"reviewed_literal", entry.message}
			return ErrorClassification{Diagnostic: diagnostic(entry.subtype), SafeMessage: &safe, Category: subtypeCategory(entry.subtype), Subtype: entry.subtype, ClassificationSource: "reviewed_message", Retryable: subtypeRetryable(entry.subtype)}
		}
	}
	return ErrorClassification{Diagnostic: diagnostic("unknown"), Category: "other", Subtype: "unknown", ClassificationSource: "unknown"}
}

func boundedHTTPStatus(message string) *uint64 {
	bytes := []byte(message)
	for index, value := range bytes {
		if (value != '4' && value != '5') || index+2 >= len(bytes) {
			continue
		}
		b, c := bytes[index+1], bytes[index+2]
		if b < '0' || b > '9' || c < '0' || c > '9' {
			continue
		}
		digitBefore := index > 0 && bytes[index-1] >= '0' && bytes[index-1] <= '9'
		digitAfter := index+3 < len(bytes) && bytes[index+3] >= '0' && bytes[index+3] <= '9'
		unitAfter := index+3 < len(bytes) && ((bytes[index+3] >= 'A' && bytes[index+3] <= 'Z') || (bytes[index+3] >= 'a' && bytes[index+3] <= 'z'))
		if digitBefore || digitAfter || unitAfter {
			continue
		}
		status := uint64(value-'0')*100 + uint64(b-'0')*10 + uint64(c-'0')
		return &status
	}
	return nil
}

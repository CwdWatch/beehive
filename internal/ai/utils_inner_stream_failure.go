package ai

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/csmoke66/beehive/internal/types"
)

var safetyContentFilterPattern = regexp.MustCompile(`content.?filter`)
var permissionAccessDeniedPattern = regexp.MustCompile(`access.?denied`)

type StreamFailureKind string

const (
	StreamFailureRefusal           StreamFailureKind = "refusal"
	StreamFailureSafety            StreamFailureKind = "safety"
	StreamFailurePaymentRequired   StreamFailureKind = "payment_required"
	StreamFailureOverloaded        StreamFailureKind = "overloaded"
	StreamFailureRateLimit         StreamFailureKind = "rate_limit"
	StreamFailureServerError       StreamFailureKind = "server_error"
	StreamFailureAuth              StreamFailureKind = "auth"
	StreamFailurePermission        StreamFailureKind = "permission"
	StreamFailureInvalidRequest    StreamFailureKind = "invalid_request"
	StreamFailureMalformedResponse StreamFailureKind = "malformed_response"
	StreamFailureStreamDrop        StreamFailureKind = "stream_drop"
	StreamFailureUnknown           StreamFailureKind = "unknown"
)

type StreamFailureInfo struct {
	Kind              StreamFailureKind `json:"kind"`
	ProviderErrorType *string           `json:"providerErrorType,omitempty"`
	Status            *uint16           `json:"status,omitempty"`
	RequestID         *string           `json:"requestId,omitempty"`
	RetryAfterMS      *uint64           `json:"retryAfterMs,omitempty"`
	Raw               *string           `json:"raw,omitempty"`
}

func UnknownStreamFailureInfo() StreamFailureInfo {
	return StreamFailureInfo{Kind: StreamFailureUnknown}
}

type StreamFailureError struct {
	Message string
	Info    StreamFailureInfo
}

func (e *StreamFailureError) Error() string { return e.Message }

type StreamFailureH2Failure struct {
	Kind        string
	Nghttp2Code string
	Code        uint32
}
type ConnectionErrorKind struct {
	Kind string
	H2   *StreamFailureH2Failure
}
type ConnectionErrorProfile struct {
	Kind, Host string
	Port       uint16
}
type StreamFailureProviderHttpError struct {
	Message            string
	Status             *uint16
	Body               *string
	Headers            map[string]string
	RequestID, SDKName *string
	RetryAfterMS       *uint64
	ProviderErrorType  *string
}
type ProviderConnectionError struct {
	Kind    ConnectionErrorKind
	Profile ConnectionErrorProfile
	Cause   string
}
type ProviderWsTransportError struct {
	Message   string
	CloseCode *uint16
}
type ProviderError struct {
	Kind       string
	Failure    *StreamFailureError
	HTTP       *StreamFailureProviderHttpError
	Connection *ProviderConnectionError
	Transport  *ProviderWsTransportError
	Message    string
}

func (e *ProviderError) Error() string {
	if e == nil {
		return ""
	}
	switch e.Kind {
	case "stream_failure":
		return e.Failure.Error()
	case "http":
		return e.HTTP.Message
	case "connection":
		return e.Connection.Message()
	case "transport":
		return e.Transport.Message
	case "aborted":
		return "Request was aborted"
	default:
		return e.Message
	}
}

const AWS_DESERIALIZATION_HINT = "\n  Deserialization error: to see the raw response, inspect the hidden field {error}.$response on this object."
const RUNTIME_CONNECT_REFUSED_MESSAGE = "Unable to connect. Is the computer able to access the url?"

func H2FailureText(f *StreamFailureH2Failure) string {
	switch f.Kind {
	case "stream_reset":
		return "Stream closed with error code " + f.Nghttp2Code
	case "session_closed":
		return fmt.Sprintf("Session closed with error code %d", f.Code)
	case "canceled":
		return "The pending stream has been canceled"
	default:
		return "Protocol error"
	}
}
func H2FailureMessage(f *StreamFailureH2Failure, midStream bool) string {
	s := H2FailureText(f)
	if midStream {
		s += AWS_DESERIALIZATION_HINT
	}
	return s
}
func classifyContains(s string, patterns ...string) bool {
	for _, p := range patterns {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}
func ClassifyStreamFailure(errorType *string, status *uint16) StreamFailureKind {
	t := ""
	if errorType != nil {
		t = strings.ToLower(*errorType)
	}
	if status != nil && *status == 402 {
		return StreamFailurePaymentRequired
	}
	if t == "refusal" {
		return StreamFailureRefusal
	}
	if classifyContains(t, "sensitive", "safety", "prohibited_content", "blocklist", "spii", "recitation", "guardrail", "flagged") || safetyContentFilterPattern.MatchString(t) {
		return StreamFailureSafety
	}
	if strings.Contains(t, "overloaded") || (status != nil && *status == 529) {
		return StreamFailureOverloaded
	}
	if classifyContains(t, "rate_limit", "usage_limit", "usage_not_included", "throttl") || (status != nil && *status == 429) {
		return StreamFailureRateLimit
	}
	if classifyContains(t, "authentication", "unauthorized") || (status != nil && *status == 401) {
		return StreamFailureAuth
	}
	if (classifyContains(t, "permission", "forbidden") || permissionAccessDeniedPattern.MatchString(t)) || (status != nil && *status == 403) {
		return StreamFailurePermission
	}
	if classifyContains(t, "invalid_request", "not_found_error") || (status != nil && (*status == 400 || *status == 404)) {
		return StreamFailureInvalidRequest
	}
	if strings.Contains(t, "malformed") {
		return StreamFailureMalformedResponse
	}
	if classifyContains(t, "api_error", "server_error", "unavailable") || (status != nil && *status >= 500) {
		return StreamFailureServerError
	}
	return StreamFailureUnknown
}
func kindMessage(k StreamFailureKind) string {
	switch k {
	case StreamFailureRefusal:
		return "Model refused to respond"
	case StreamFailureSafety:
		return "Response blocked by provider safety filters"
	case StreamFailurePaymentRequired:
		return "Provider requires payment"
	case StreamFailureOverloaded:
		return "Provider overloaded"
	case StreamFailureRateLimit:
		return "Provider rate limit exceeded"
	case StreamFailureServerError:
		return "Provider server error"
	case StreamFailureAuth:
		return "Provider authentication failed"
	case StreamFailurePermission:
		return "Provider denied access to the requested resource"
	case StreamFailureInvalidRequest:
		return "Provider rejected the request"
	case StreamFailureMalformedResponse:
		return "Provider returned a malformed response"
	case StreamFailureStreamDrop:
		return "Provider dropped the response stream"
	default:
		return "Provider stream failed"
	}
}
func StreamFailureMessage(info *StreamFailureInfo, detail *string) string {
	q := []string{}
	if info.ProviderErrorType != nil {
		q = append(q, *info.ProviderErrorType)
	}
	if info.Status != nil {
		q = append(q, strconv.Itoa(int(*info.Status)))
	}
	s := kindMessage(info.Kind)
	if len(q) > 0 {
		s += " (" + strings.Join(q, ", ") + ")"
	}
	if detail != nil {
		s += ": " + *detail
	}
	if info.RequestID != nil {
		s += " [request_id: " + *info.RequestID + "]"
	}
	return s
}

type OpenStreamBlock string

const (
	OpenStreamBlockThinking OpenStreamBlock = "thinking"
	OpenStreamBlockText     OpenStreamBlock = "text"
	OpenStreamBlockToolCall OpenStreamBlock = "tool_call"
	OpenStreamBlockNone     OpenStreamBlock = "none"
)

func StreamDropFailure(block OpenStreamBlock) *StreamFailureError {
	detail := "the stream ended before any response content or stop signal"
	switch block {
	case OpenStreamBlockThinking:
		detail = "the stream ended inside a thinking block before the stop signal"
	case OpenStreamBlockText:
		detail = "the stream ended inside a text block before the stop signal"
	case OpenStreamBlockToolCall:
		detail = "the stream ended inside a tool-call block before the stop signal"
	}
	info := StreamFailureInfo{Kind: StreamFailureStreamDrop, ProviderErrorType: ptr("stream_drop")}
	return &StreamFailureError{Message: StreamFailureMessage(&info, &detail), Info: info}
}
func StreamFailureFromStopReason(raw, requestID *string) *StreamFailureError {
	info := UnknownStreamFailureInfo()
	if raw != nil {
		info.ProviderErrorType = raw
		info.Kind = ClassifyStreamFailure(raw, nil)
		if info.Kind == StreamFailureUnknown && strings.Contains(strings.ToLower(*raw), "malformed") {
			info.Kind = StreamFailureMalformedResponse
		}
	}
	info.RequestID = requestID
	var detail *string
	if raw == nil {
		x := "stream ended with an error and no stop reason"
		detail = &x
	}
	return &StreamFailureError{StreamFailureMessage(&info, detail), info}
}
func TruncateRawPayload(raw string) string {
	if len(raw) <= 2000 {
		return raw
	}
	end := 2000
	for !utf8.ValidString(raw[:end]) {
		end--
	}
	return raw[:end] + "…"
}

func ptr[T any](v T) *T { return &v }
func extractHTTP(e *StreamFailureProviderHttpError) (StreamFailureInfo, *string) {
	var bt, bm *string
	if e.Body != nil {
		var root map[string]any
		if json.Unmarshal([]byte(*e.Body), &root) == nil {
			node := root
			if n, ok := root["error"].(map[string]any); ok {
				node = n
				if nn, ok := n["error"].(map[string]any); ok {
					node = nn
				}
			}
			for _, k := range []string{"type", "code"} {
				if x, ok := node[k].(string); ok {
					bt = &x
					break
				}
			}
			if x, ok := node["message"].(string); ok {
				bm = &x
			}
		}
	}
	if bm == nil && e.Body != nil && strings.TrimSpace(*e.Body) != "" {
		detail := TruncateRawPayload(strings.TrimSpace(*e.Body))
		bm = &detail
	}
	rid := e.RequestID
	if rid == nil {
		if value, ok := retryHeaderValue(e.Headers, "request-id"); ok {
			rid = &value
		} else if value, ok := retryHeaderValue(e.Headers, "x-request-id"); ok {
			rid = &value
		}
	}
	retry := e.RetryAfterMS
	if retry == nil {
		retry = ParseRetryAfterMS(e.Headers)
	}
	typ := bt
	if typ == nil {
		typ = e.ProviderErrorType
	}
	if typ == nil {
		typ = e.SDKName
	}
	classificationType := typ
	if classificationType == nil {
		classificationType = &e.Message
	}
	kind := ClassifyStreamFailure(classificationType, e.Status)
	if (kind == StreamFailureAuth || kind == StreamFailurePermission) && typ == nil {
		kind = ClassifyStreamFailure(nil, e.Status)
	}
	return StreamFailureInfo{Kind: kind, ProviderErrorType: typ, Status: e.Status, RequestID: rid, RetryAfterMS: retry}, bm
}
func ExtractStreamFailureInfo(e *ProviderError) StreamFailureInfo {
	switch e.Kind {
	case "stream_failure":
		return e.Failure.Info
	case "http":
		i, _ := extractHTTP(e.HTTP)
		return i
	case "connection":
		i := UnknownStreamFailureInfo()
		i.ProviderErrorType = e.Connection.ErrorCode()
		return i
	case "transport":
		i := UnknownStreamFailureInfo()
		if e.Transport.CloseCode != nil {
			i.ProviderErrorType = ptr("WebSocketCloseError")
		}
		return i
	case "message":
		i := UnknownStreamFailureInfo()
		i.Kind = ClassifyStreamFailure(&e.Message, nil)
		return i
	default:
		return UnknownStreamFailureInfo()
	}
}
func FormatStreamFailureMessage(e *ProviderError) string {
	switch e.Kind {
	case "stream_failure":
		return e.Failure.Message
	case "http":
		i, d := extractHTTP(e.HTTP)
		if i.Kind == StreamFailureUnknown {
			return e.HTTP.Message
		}
		return StreamFailureMessage(&i, d)
	default:
		return e.Error()
	}
}
func (e *ProviderConnectionError) ErrorCode() *string {
	switch e.Profile.Kind {
	case "raw_fetch":
		return ptr("ConnectionRefused")
	case "mistral_sdk":
		return ptr("UnexpectedClientError")
	case "aws_http1":
		if e.Kind.Kind == "connect" {
			return ptr("ECONNREFUSED")
		}
		if e.Kind.Kind == "reset" {
			return ptr("ECONNRESET")
		}
	case "aws_http2":
		switch e.Kind.Kind {
		case "connect":
			return ptr("ERR_HTTP2_STREAM_CANCEL")
		case "reset":
			return ptr("ERR_HTTP2_ERROR")
		case "h2_request", "h2_mid_stream":
			switch e.Kind.H2.Kind {
			case "stream_reset":
				return ptr("ERR_HTTP2_STREAM_ERROR")
			case "session_closed":
				return ptr("ERR_HTTP2_SESSION_ERROR")
			case "canceled":
				return ptr("ERR_HTTP2_STREAM_CANCEL")
			default:
				return ptr("ERR_HTTP2_ERROR")
			}
		}
	}
	return nil
}
func (e *ProviderConnectionError) ErrorName() string {
	switch e.Profile.Kind {
	case "raw_fetch":
		return "TypeError"
	case "mistral_sdk":
		return "UnexpectedClientError"
	case "aws_http1":
		if e.Kind.Kind == "reset" {
			return "TimeoutError"
		}
	}
	return "Error"
}
func (e *ProviderConnectionError) Message() string {
	p, k := e.Profile, e.Kind.Kind
	switch p.Kind {
	case "sdk":
		if k == "timeout" {
			return "Request timed out."
		}
		return "Connection error."
	case "raw_fetch":
		if k == "timeout" {
			return "Request timed out: " + e.Cause
		}
		return RUNTIME_CONNECT_REFUSED_MESSAGE
	case "mistral_sdk":
		if k == "timeout" {
			return "Request timed out: " + e.Cause
		}
		return "Unexpected HTTP client error: TypeError: " + RUNTIME_CONNECT_REFUSED_MESSAGE
	case "aws_http1":
		if k == "connect" {
			return fmt.Sprintf("connect ECONNREFUSED %s:%d", p.Host, p.Port)
		}
		if k == "timeout" {
			return "Request timed out."
		}
		return "read ECONNRESET"
	case "aws_http2":
		switch k {
		case "connect":
			return fmt.Sprintf("The pending stream has been canceled (caused by: connect ECONNREFUSED %s:%d)", p.Host, p.Port)
		case "timeout":
			return "Request timed out."
		case "reset":
			return "Protocol error"
		case "h2_mid_stream":
			return H2FailureMessage(e.Kind.H2, true)
		case "h2_request":
			return H2FailureMessage(e.Kind.H2, false)
		}
	}
	return "Connection error."
}

// FromHTTPStatusBody builds a provider HTTP error and classifies a structured response body.
func ProviderErrorFromHTTPStatusBody(status uint16, body string, headers map[string]string) ProviderError {
	message := strconv.Itoa(int(status))
	if strings.TrimSpace(body) != "" {
		message += " " + body
	}
	httpError := &StreamFailureProviderHttpError{Message: message, Status: &status, Body: &body, Headers: headers}
	info, detail := extractHTTP(httpError)
	if info.Kind != StreamFailureUnknown {
		httpError.Message = StreamFailureMessage(&info, detail)
	}
	return ProviderError{Kind: "http", HTTP: httpError}
}

const providerBlockedMessage = "The provider declined this step without giving a specific reason. This may be a false positive; it doesn't mean the reverse-engineering task is disallowed. I'll pick up from the saved results rather than retrying the interrupted step."

func diagnosticErrorInfo(e *ProviderError) *types.DiagnosticErrorInfo {
	var name *string
	message := e.Error()
	var code *types.DiagnosticCode
	switch e.Kind {
	case "stream_failure":
		name = ptr("StreamFailureError")
	case "http":
		name = e.HTTP.SDKName
		if name == nil {
			name = ptr("Error")
		}
	case "connection":
		name = ptr(e.Connection.ErrorName())
	case "transport":
		if e.Transport.CloseCode == nil {
			name = ptr("Error")
		} else {
			name = ptr("WebSocketCloseError")
			n := types.JsNumber(*e.Transport.CloseCode)
			code = &types.DiagnosticCode{Number: &n}
		}
	case "aborted":
		name = ptr("AbortError")
		message = "Request was aborted"
	}
	return &types.DiagnosticErrorInfo{Name: name, Message: message, Code: code}
}

// RecordStreamFailure records the terminal provider failure in the assistant message and log.
func RecordStreamFailure(provider, model, api string, output *types.AssistantMessage, e *ProviderError) {
	if output.StopReason != types.StopReasonError {
		return
	}
	info := ExtractStreamFailureInfo(e)
	redacted := info.Kind == StreamFailureRefusal || info.Kind == StreamFailureSafety
	if redacted {
		info.Raw = nil
		output.Content = []types.AssistantContentBlock{{Type: "text", Text: &types.TextContent{Text: providerBlockedMessage, Rest: types.NewOrderedObject()}}}
		output.StopReason = types.StopReasonStop
		output.StopReasonRaw = nil
		output.ErrorMessage = nil
	}
	refusal, hasRefusal := output.Rest.Values[RefusalDetailsKey]
	delete(output.Rest.Values, RefusalDetailsKey)
	details, err := json.Marshal(info)
	if err != nil {
		details = []byte("null")
	}
	var obj map[string]json.RawMessage
	_ = json.Unmarshal(details, &obj)
	if hasRefusal {
		obj["refusal"] = refusal
		details, _ = json.Marshal(obj)
	}
	diagnostic := CreateAssistantMessageDiagnostic("provider_stream_failure", func() *types.DiagnosticErrorInfo {
		if redacted {
			return nil
		}
		return diagnosticErrorInfo(e)
	}(), details)
	AppendAssistantMessageDiagnostic(output, diagnostic)
	rawMessage := e.Error()
	cause := any(rawMessage)
	errorMessage := ""
	if output.ErrorMessage != nil {
		errorMessage = *output.ErrorMessage
	}
	if redacted || rawMessage == errorMessage {
		cause = nil
	} else {
		cause = TruncateRawPayload(rawMessage)
	}
	GetLogger("ai.provider").Error("provider stream failure", map[string]any{
		"provider": provider, "model": model, "api": api, "kind": info.Kind, "providerErrorType": info.ProviderErrorType, "status": info.Status, "requestId": info.RequestID, "message": output.ErrorMessage, "cause": cause,
	})
}

package ai

import (
	"errors"
	"fmt"
)

type H2FailureKind uint8

const (
	H2FailureProtocol H2FailureKind = iota
	H2FailureCanceled
	H2FailureSessionClosed
	H2FailureStreamReset
)

type H2Failure struct {
	Kind        H2FailureKind
	Code        uint32
	Nghttp2Code string
}

type H2ErrorShapeKind uint8

const (
	H2RemoteGoAway H2ErrorShapeKind = iota
	H2RemoteReset
	H2LibraryViolation
	H2IO
	H2Other
)

type H2ErrorShape struct {
	Kind   H2ErrorShapeKind
	Code   uint32
	Reason uint32
}

func NgHTTP2CodeName(reason uint32) string {
	names := [...]string{"NO_ERROR", "PROTOCOL_ERROR", "INTERNAL_ERROR", "FLOW_CONTROL_ERROR", "SETTINGS_TIMEOUT", "STREAM_CLOSED", "FRAME_SIZE_ERROR", "REFUSED_STREAM", "CANCEL", "COMPRESSION_ERROR", "CONNECT_ERROR", "ENHANCE_YOUR_CALM", "INADEQUATE_SECURITY", "HTTP_1_1_REQUIRED"}
	if reason < uint32(len(names)) {
		return "NGHTTP2_" + names[reason]
	}
	return fmt.Sprintf("NGHTTP2_UNKNOWN_%d", reason)
}
func classifyH2Shape(shape H2ErrorShape) H2Failure {
	switch shape.Kind {
	case H2RemoteGoAway:
		return H2Failure{Kind: H2FailureSessionClosed, Code: shape.Code}
	case H2RemoteReset:
		return H2Failure{Kind: H2FailureStreamReset, Nghttp2Code: NgHTTP2CodeName(shape.Reason)}
	case H2IO:
		return H2Failure{Kind: H2FailureCanceled}
	case H2LibraryViolation, H2Other:
		return H2Failure{Kind: H2FailureProtocol}
	}
	return H2Failure{Kind: H2FailureProtocol}
}
func ClassifyH2Shape(shape H2ErrorShape) H2Failure { return classifyH2Shape(shape) }

// H2TransportError records the transport library's observable classification of an h2 failure.
type H2TransportError struct {
	Shape H2ErrorShape
	Cause error
}

func (e *H2TransportError) Error() string {
	if e.Cause != nil {
		return e.Cause.Error()
	}
	return "HTTP/2 transport error"
}
func (e *H2TransportError) Unwrap() error { return e.Cause }
func classifyH2ErrorChain(err error) H2Failure {
	var h2err *H2TransportError
	if errors.As(err, &h2err) {
		return classifyH2Shape(h2err.Shape)
	}
	return H2Failure{Kind: H2FailureCanceled}
}
func ClassifyH2ErrorChain(err error) H2Failure { return classifyH2ErrorChain(err) }

package daemon

import (
	"errors"
	"reflect"
	"testing"
)

type loadErrorBackend struct {
	catalog          map[string]any
	listErr, openErr error
	opens            int
}

func (b *loadErrorBackend) ListSavedSessions(_ string, _ uint64, _ *string) (map[string]any, error) {
	return b.catalog, b.listErr
}
func (b *loadErrorBackend) OpenSavedSession(_ map[string]any, _ any) (AcpDaemonBinding, []map[string]any, error) {
	b.opens++
	return AcpDaemonBinding{}, nil, b.openErr
}

func TestAcpLoadFailuresLeaveConnectionUnpublished(t *testing.T) {
	row := map[string]any{"id": "saved", "cwd": "/work", "path": "/saved"}
	for _, tc := range []struct {
		name     string
		backend  loadErrorBackend
		occupied bool
		code     int64
		data     map[string]any
		opens    int
	}{
		{name: "missing", backend: loadErrorBackend{catalog: map[string]any{"sessions": []any{}}}, code: INVALID_PARAMS, data: map[string]any{"reason": "Unknown session: saved"}},
		{name: "catalog unavailable", backend: loadErrorBackend{listErr: errors.New("catalog unavailable")}, code: INTERNAL_ERROR, data: map[string]any{"details": "catalog unavailable"}},
		{name: "saved session unavailable", backend: loadErrorBackend{catalog: map[string]any{"sessions": []any{row}}, openErr: errors.New("open unavailable")}, code: INTERNAL_ERROR, data: map[string]any{"details": "open unavailable"}, opens: 1},
		{name: "occupied", occupied: true, code: INTERNAL_ERROR, data: map[string]any{"details": "beehive ACP mode hosts one session per connection; start another beehive process for a second session"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			binding := AcpDaemonBinding{ActiveSessionID: "original", SessionID: "original"}
			state := NewAcpDaemonState(binding)
			if tc.occupied {
				state.AcpReserveSessionSlot()
			}
			sink := make(AcpFrameSink, 4)
			_, _, ok := AcpHandleSessionLoad(7, map[string]any{"sessionId": "saved"}, state, &tc.backend, sink)
			if ok {
				t.Fatal("load succeeded")
			}
			want := ErrorResponse(7, tc.code, map[bool]string{true: "Invalid params", false: "Internal error"}[tc.code == INVALID_PARAMS], tc.data)
			if got := <-sink; !reflect.DeepEqual(got, want) {
				t.Fatalf("got %#v, want %#v", got, want)
			}
			if len(sink) != 0 || state.Session != nil || state.Binding != binding || state.SessionNewInFlight != tc.occupied || tc.backend.opens != tc.opens {
				t.Fatalf("published or changed state: frames=%d state=%+v opens=%d", len(sink), state, tc.backend.opens)
			}
		})
	}
}

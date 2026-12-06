package core

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestNamespaceNamesResult(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status ExecuteStatus
		fields string
		want   []string
		ok     bool
	}{
		{"mixed names", ExecuteStatusOK, `{"names":["alpha",null,2,false,{},"beta"]}`, []string{"alpha", "beta"}, true},
		{"missing names", ExecuteStatusOK, `{}`, []string{}, true},
		{"non-array names", ExecuteStatusOK, `{"names":"alpha"}`, []string{}, true},
		{"failed", ExecuteStatusError, `{"names":["alpha"]}`, nil, false},
		{"aborted", ExecuteStatusAborted, `{"names":["alpha"]}`, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := NewReplKernelManager(KernelManagerOptions{})
			got, ok := m.namespaceNamesResult(InternalExecuteResult{result: ExecuteResult{Status: tc.status}, doneFields: json.RawMessage(tc.fields)})
			if ok != tc.ok || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got (%v, %v), want (%v, %v)", got, ok, tc.want, tc.ok)
			}
			if !tc.ok && !strings.Contains(m.inner.diagnostics.String(), "namespace listing failed:") {
				t.Fatal("missing failure diagnostic")
			}
		})
	}
}

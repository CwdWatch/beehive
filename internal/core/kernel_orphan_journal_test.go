package core

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestReadActiveOrphanProcessesValidatesRequiredFieldsIndependently(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal")
	journal := `{"version":1,"ownerPid":7,"pid":10,"active":true,"recordedAt":"" ,"kernelPid":"bad","processStartId":42}
{"version":1,"ownerPid":7,"pid":10,"recordedAt":"later"}
{"version":1,"ownerPid":7,"pid":11,"active":null,"recordedAt":"later"}
`
	if err := os.WriteFile(path, []byte(journal), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := ReadActiveOrphanProcesses(path, 7)
	if err != nil {
		t.Fatal(err)
	}
	want := []ActiveOrphanProcess{{PID: 10}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

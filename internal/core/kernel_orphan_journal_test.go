package core

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestOrphanJournalPersistsCurrentProcessIdentity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal")
	t.Setenv(OrphanProcessJournalEnv, path)
	pid := os.Getpid()
	RecordOrphanProcessState(pid, true)
	rows, err := ReadActiveOrphanProcesses(path, int64(pid))
	if err != nil || len(rows) != 1 || rows[0].PID != pid || rows[0].ProcessStartID == nil {
		t.Fatalf("active orphan rows = %+v (%v), want current process with identity", rows, err)
	}
}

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

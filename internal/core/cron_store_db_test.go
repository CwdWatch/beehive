package core

import (
	"context"
	"database/sql"
	"reflect"
	"testing"

	"github.com/csmoke66/beehive/internal/db"
)

func TestCronDatabaseStateRoundTrip(t *testing.T) {
	d, err := db.OpenHome(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	want := CronJobsState{Jobs: []AgentCronJob{{ID: "job"}}, Dispatches: []AgentCronDispatchRecord{{ID: "dispatch", JobID: "job"}}}
	err = d.Tx(context.Background(), func(tx *sql.Tx) error {
		if err := writeCronDatabaseState(tx, "session", want); err != nil {
			return err
		}
		got, err := readCronDatabaseState(tx, "session")
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("got %#v, want %#v", got, want)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

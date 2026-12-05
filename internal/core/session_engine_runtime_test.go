package core

import "testing"

func TestSessionRuntimeRegistersHandlersForAvailableStores(t *testing.T) {
	var handlers HostRequestHandlers
	runtime := &SessionRuntime{goalDriver: &GoalDriver{}}
	runtime.RegisterHostHandlers(nil, &handlers)
	if handlers.Len() != 3 {
		t.Fatalf("handlers without cron store = %d, want goal handlers only", handlers.Len())
	}
	if _, ok := handlers.Get("goal.get"); !ok {
		t.Fatal("goal handlers were not registered")
	}
	if _, ok := handlers.Get("rlm_heartbeat.list"); ok {
		t.Fatal("heartbeat handler registered without a cron store")
	}

	handlers = HostRequestHandlers{}
	runtime.cronStore = &AgentCronJobStore{}
	runtime.RegisterHostHandlers(nil, &handlers)
	if handlers.Len() != 7 {
		t.Fatalf("handlers with cron store = %d, want goal and heartbeat handlers", handlers.Len())
	}
	if _, ok := handlers.Get("rlm_heartbeat.list"); !ok {
		t.Fatal("heartbeat handler was not registered with a cron store")
	}
}

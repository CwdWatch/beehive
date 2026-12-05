package daemon

import "testing"

func TestPromptAdmissionRegistryTransitions(t *testing.T) {
	var supervisor PromptAdmissionTable
	for _, halves := range [][2]string{{"session\x00part", "id"}, {"session", "id\x00part"}} {
		if err := supervisor.Register(halves[0], halves[1]); err == nil {
			t.Fatalf("NUL in admission key %q / %q must be rejected", halves[0], halves[1])
		}
	}
	if err := supervisor.Register("active", "admission"); err != nil {
		t.Fatal(err)
	}
	key, ok := supervisor.SoleKeyForAdmissionID("admission")
	if !ok || key != promptAdmissionKey("active", "admission") {
		t.Fatalf("sole admission lookup = %q, %t", key, ok)
	}
	if !supervisor.Rekey(key, promptAdmissionKey("replacement", "admission")) {
		t.Fatal("expected live admission to rekey")
	}
	if _, ok := supervisor.Status("replacement", "admission"); !ok {
		t.Fatal("rekeyed admission missing")
	}

	var worker WorkerAdmissions
	worker.register("cancel-before-commit")
	if status, ok := worker.cancel("cancel-before-commit"); !ok || status != AdmissionCancelled {
		t.Fatalf("waiting cancellation status = %v, %t", status, ok)
	}
	if worker.commit("cancel-before-commit") {
		t.Fatal("cancelled admission must refuse delivery")
	}
	worker.clear("cancel-before-commit")

	worker.register("worker-admission")
	if !worker.commit("worker-admission") {
		t.Fatal("waiting admission should commit")
	}
	if status, ok := worker.cancel("worker-admission"); !ok || status != AdmissionOwned {
		t.Fatalf("owned cancellation status = %v, %t", status, ok)
	}
	worker.clear("worker-admission")
	if _, ok := worker.cancel("worker-admission"); ok {
		t.Fatal("cleared admission should be unknown")
	}
}

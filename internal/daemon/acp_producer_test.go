package daemon

import "testing"

func TestAcpProducerBuffersUntilSessionResponse(t *testing.T) {
	sink := make(AcpFrameSink, 2)
	p := NewAcpUpdateProducer("s", sink)
	if !p.Publish(map[string]any{"type": "text"}, 1, BeehiveEvent, nil) {
		t.Fatal("publish")
	}
	if len(sink) != 0 {
		t.Fatal("sent before admission")
	}
	p.CommitSessionNewResponse()
	frame := <-sink
	params := frame["params"].(map[string]any)
	update := params["update"].(map[string]any)
	meta := update["_meta"].(map[string]any)[BeehiveMetaNamespace].(map[string]any)
	if meta["eventSequence"] != uint64(1) && meta["eventSequence"] != float64(1) {
		t.Fatalf("%v", meta)
	}
}
func TestAcpProducerCloseFencesUpdates(t *testing.T) {
	p := NewAcpUpdateProducer("s", make(AcpFrameSink, 1))
	p.Close()
	if p.Publish(map[string]any{}, 0, BeehiveEvent, nil) {
		t.Fatal("closed producer accepted update")
	}
}

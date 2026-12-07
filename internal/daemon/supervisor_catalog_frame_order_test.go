package daemon

import "testing"

func TestSavedCatalogFrameWireOrder(t *testing.T) {
	active, cursor, id := "active", "next", "cmd"
	row := map[string]any{"path": "path", "id": "session"}
	cases := []struct {
		name  string
		frame map[string]any
		want  string
	}{
		{"text escaping", SessionListItemFrame("<cmd>&\u2028", map[string]any{"firstMessage": "<tag>&\u2028\u2029 literal \\u2028"}, nil), "{\"id\":\"<cmd>&\u2028\",\"type\":\"session_list_item\",\"command\":\"list_saved_sessions\",\"session\":{\"firstMessage\":\"<tag>&\u2028\u2029 literal \\\\u2028\"}}"},
		{"item", SessionListItemFrame("cmd", row, &active), `{"id":"cmd","type":"session_list_item","command":"list_saved_sessions","session":{"path":"path","id":"session"},"activeSessionId":"active"}`},
		{"progress text escaping", SessionListProgressFrame("<&\u2029", 1, 2, nil), "{\"id\":\"<&\u2029\",\"type\":\"session_list_progress\",\"command\":\"list_saved_sessions\",\"loaded\":1,\"total\":2}"},
		{"progress", SessionListProgressFrame("cmd", 1, 2, nil), `{"id":"cmd","type":"session_list_progress","command":"list_saved_sessions","loaded":1,"total":2}`},
		{"progress active", SessionListProgressFrame("cmd", 1, 2, &active), `{"id":"cmd","type":"session_list_progress","command":"list_saved_sessions","loaded":1,"total":2,"activeSessionId":"active"}`},
		{"item without active", SessionListItemFrame("cmd", row, nil), `{"id":"cmd","type":"session_list_item","command":"list_saved_sessions","session":{"path":"path","id":"session"}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := marshalSavedCatalogFrame(tc.frame)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
		})
	}
	got := marshalDaemonResponse(DaemonResponse{ID: &id, Type: "list_saved_sessions", Success: true, Data: SavedSessionListResult{Sessions: []map[string]any{row}, Remaining: 1, NextCursor: &cursor}})
	const want = `{"id":"cmd","type":"response","command":"list_saved_sessions","success":true,"data":{"sessions":[{"path":"path","id":"session"}],"remaining":1,"nextCursor":"next"}}`
	if string(got) != want {
		t.Fatalf("terminal got %s, want %s", got, want)
	}
}

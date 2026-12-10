package daemon

import (
	"encoding/json"
)

func (s *Supervisor) publishOutbound(routing ClientRouting, payload json.RawMessage) {
	s.clientEventHub().broadcastOutbound(routing, payload)
}

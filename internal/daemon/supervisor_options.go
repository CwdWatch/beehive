package daemon

// SupervisorOptions configures the daemon socket and agent data directory.
type SupervisorOptions struct {
	SocketPath string
	AgentDir   string
}

// ClientRouting selects recipients for supervisor outbound frames. Session events use
// subscriber resolution at publish time rather than this connection routing.
type ClientRouting interface{ clientRouting() }

type broadcastClients struct{}

func (broadcastClients) clientRouting() {}

// BroadcastClients delivers a frame to every connected client.
var BroadcastClients ClientRouting = broadcastClients{}

type broadcastExceptClient struct{ ConnectionID string }

func (broadcastExceptClient) clientRouting() {}

// BroadcastExcept delivers a frame to every client except the named connection.
func BroadcastExcept(connectionID string) ClientRouting {
	return broadcastExceptClient{ConnectionID: connectionID}
}

type rosterSubscribers struct{}

func (rosterSubscribers) clientRouting() {}

// RosterSubscribers delivers a frame to clients with roster subscriptions.
var RosterSubscribers ClientRouting = rosterSubscribers{}

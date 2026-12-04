package daemon

import (
	"context"
	"time"
)

const PeerDeliveryTimeout = 15 * time.Second

type PeerDeliveryOutcomeKind uint8

const (
	PeerDeliveryAnswered PeerDeliveryOutcomeKind = iota
	PeerDeliveryNotEstablished
	PeerDeliveryLost
)

type PeerDeliveryOutcome struct {
	Kind     PeerDeliveryOutcomeKind
	Response any
}

// PeerDeliveryTransport is the one-shot peer connection's ordered stages.
type PeerDeliveryTransport interface {
	Hello(context.Context) error
	Authenticate(context.Context, PeerTransportTicket) error
	Deliver(context.Context, PeerTransportTicket, string, map[string]any, string, string) (any, error)
	Close() error
}

// DeliverMessageOverPeerTransport distinguishes pre-delivery failures from uncertain delivery.
func DeliverMessageOverPeerTransport(ctx context.Context, ticket PeerTransportTicket, message string, sender map[string]any, deliveryMode, priority string, transport PeerDeliveryTransport) PeerDeliveryOutcome {
	ctx, cancel := context.WithTimeout(ctx, PeerDeliveryTimeout)
	defer cancel()
	defer transport.Close()
	if err := transport.Hello(ctx); err != nil {
		return PeerDeliveryOutcome{Kind: PeerDeliveryNotEstablished}
	}
	if err := transport.Authenticate(ctx, ticket); err != nil {
		return PeerDeliveryOutcome{Kind: PeerDeliveryNotEstablished}
	}
	response, err := transport.Deliver(ctx, ticket, message, sender, deliveryMode, priority)
	if err != nil {
		return PeerDeliveryOutcome{Kind: PeerDeliveryLost}
	}
	return PeerDeliveryOutcome{Kind: PeerDeliveryAnswered, Response: response}
}

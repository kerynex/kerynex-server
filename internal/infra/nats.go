package infra

import (
	"fmt"

	"github.com/nats-io/nats.go"
	"github.com/kerynex/kerynex-server/internal/config"
)

// NewNATS creates a NATS connection with JetStream enabled.
func NewNATS(cfg config.NATSConfig) (*nats.Conn, nats.JetStreamContext, error) {
	nc, err := nats.Connect(cfg.URL)
	if err != nil {
		return nil, nil, fmt.Errorf("connect nats: %w", err)
	}
	js, err := nc.JetStream()
	if err != nil {
		nc.Close()
		return nil, nil, fmt.Errorf("init jetstream: %w", err)
	}
	return nc, js, nil
}

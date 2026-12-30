package infra

import (
	"context"
	"fmt"
	"net"

	"github.com/gocql/gocql"
	"github.com/kerynex/kerynex-server/internal/config"
)

// NewScylla creates a ScyllaDB session.
func NewScylla(cfg config.ScyllaConfig) (*gocql.Session, error) {
	cluster := gocql.NewCluster(cfg.Hosts...)
	cluster.Keyspace = cfg.Keyspace
	cluster.Port = cfg.Port
	cluster.Consistency = gocql.LocalQuorum
	cluster.ConnectTimeout = cfg.ConnectTimeout
	cluster.Timeout = cfg.Timeout
	cluster.WriteTimeout = cfg.WriteTimeout
	cluster.NumConns = cfg.NumConns
	cluster.ReconnectInterval = cfg.ReconnectInterval
	cluster.ReconnectionPolicy = &gocql.ConstantReconnectionPolicy{
		MaxRetries: cfg.ReconnectionMaxRetries,
		Interval:   cfg.ReconnectionInterval,
	}
	cluster.RetryPolicy = &gocql.SimpleRetryPolicy{NumRetries: cfg.RetryNumRetries}

	// Force IPv4 to prevent "no suitable address found" when
	// ScyllaDB advertises IPv6 node addresses via system.local /
	// system.peers but the container network has no IPv6 connectivity.
	//
	// DisableInitialHostLookup prevents gocql from querying the
	// cluster topology and discovering IPv6 broadcast addresses.
	dialer := &net.Dialer{
		Timeout:   cfg.ConnectTimeout,
		KeepAlive: cfg.TCPKeepAlive,
	}
	cluster.Dialer = gocqlTCP4Dialer{inner: dialer}
	cluster.DisableInitialHostLookup = true
	cluster.Events.DisableNodeStatusEvents = cfg.DisableNodeEventsEnabled()
	cluster.Events.DisableTopologyEvents = cfg.DisableTopologyEventsEnabled()

	session, err := cluster.CreateSession()
	if err != nil {
		return nil, fmt.Errorf("connect scylla: %w", err)
	}
	return session, nil
}

// gocqlTCP4Dialer wraps net.Dialer to force tcp4 connections.
type gocqlTCP4Dialer struct {
	inner *net.Dialer
}

func (d gocqlTCP4Dialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return d.inner.DialContext(ctx, "tcp4", addr)
}

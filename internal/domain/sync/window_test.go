package sync

import (
	"errors"
	"testing"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

type testManager struct {
	nats.JetStreamManager
	info              *nats.ConsumerInfo
	readErr, writeErr error
	written           *nats.ConsumerConfig
}

func (m *testManager) ConsumerInfo(string, string, ...nats.JSOpt) (*nats.ConsumerInfo, error) {
	return m.info, m.readErr
}

func (m *testManager) UpdateConsumer(_ string, cfg *nats.ConsumerConfig, _ ...nats.JSOpt) (*nats.ConsumerInfo, error) {
	m.written = cfg
	return m.info, m.writeErr
}

func TestDeliveryWindow(t *testing.T) {
	const durable = "sync-updates"
	manager := &testManager{readErr: nats.ErrConsumerNotFound}
	get := func() (int, error) { return deliveryWindow(manager, "UPDATES", durable) }
	n, err := get()
	require.NoError(t, err)
	require.Equal(t, maxInFlight, n)
	require.Nil(t, manager.written)

	failure := errors.New("unavailable")
	manager.readErr = failure
	_, err = get()
	require.ErrorIs(t, err, failure)
	manager.readErr = nil
	manager.info = &nats.ConsumerInfo{Config: nats.ConsumerConfig{Durable: durable, DeliverGroup: durable, DeliverSubject: "inbox", MaxDeliver: 10, MaxAckPending: 8}}
	n, err = get()
	require.NoError(t, err)
	require.Equal(t, 8, n)
	require.Nil(t, manager.written)
	for _, prior := range []int{-1, 0, 1000} {
		manager.info.Config.MaxAckPending = prior
		want := manager.info.Config
		want.MaxAckPending = maxInFlight
		n, err = get()
		require.NoError(t, err)
		require.Equal(t, maxInFlight, n)
		require.Equal(t, &want, manager.written)
		require.Equal(t, prior, manager.info.Config.MaxAckPending)
	}
	manager.writeErr = failure
	_, err = get()
	require.ErrorIs(t, err, failure)
	manager.written = nil
	manager.info.Config.DeliverGroup = "other"
	_, err = get()
	require.Error(t, err)
	require.Nil(t, manager.written)
}

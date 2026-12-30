//go:build e2e

package e2etest

import (
	"context"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/coder/websocket"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

const wsTimeout = 10 * time.Second

// WSClient is a test WebSocket client that connects to the gateway,
// authenticates, and collects pushed updates.
type WSClient struct {
	t        *testing.T
	conn     *websocket.Conn
	userID   int32
	deviceID string
	token    string

	mu      sync.Mutex
	updates []*apiv1.Update
	closed  chan struct{}
	notify  chan struct{} // signaled on each new update
	cancel  context.CancelFunc
}

// ConnectWS creates a new WebSocket connection to the gateway,
// authenticates with the given token and device info, and starts
// a background read loop that collects updates.
func ConnectWS(t *testing.T, wsURL, token, deviceID string) *WSClient {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())

	conn, _, err := websocket.Dial(ctx, wsURL+"/ws", nil) //nolint:bodyclose // websocket.Dial owns the handshake response body.
	require.NoError(t, err)

	c := &WSClient{
		t:        t,
		conn:     conn,
		deviceID: deviceID,
		token:    token,
		closed:   make(chan struct{}), notify: make(chan struct{}, 64),
		cancel: cancel,
	}

	// Authenticate.
	authFrame := &apiv1.ClientFrame{
		RequestId: 1,
		Type:      apiv1.ClientFrameType_CLIENT_FRAME_TYPE_AUTH_REQUEST,
		Payload: &apiv1.ClientFrame_AuthRequest{
			AuthRequest: &apiv1.AuthRequest{
				Token: token,
				DeviceInfo: &apiv1.DeviceInput{
					DeviceId:   deviceID,
					DeviceType: sharedv1.DeviceType_DEVICE_TYPE_CLI,
					DeviceName: "E2E-WS",
					AppVersion: "0.0.1",
				},
			},
		},
	}
	c.writeFrame(ctx, authFrame)

	// Read auth response.
	sf := c.readServerFrame(ctx)
	require.Equal(t, apiv1.ServerFrameType_SERVER_FRAME_TYPE_AUTH_RESPONSE, sf.Type)
	require.True(t, sf.GetAuthResponse().Success, "ws auth failed: %v", sf.GetAuthResponse().GetError())
	c.userID = sf.GetAuthResponse().UserId

	// Start background read loop.
	go c.readLoop(ctx)

	t.Cleanup(func() {
		cancel()
		_ = conn.Close(websocket.StatusNormalClosure, "test done")
	})

	return c
}

// WaitForUpdate blocks until an update matching the predicate is
// received, or the timeout expires.
func (c *WSClient) WaitForUpdate(timeout time.Duration, match func(*apiv1.Update) bool) *apiv1.Update {
	c.t.Helper()
	deadline := time.After(timeout)
	for {
		// Check existing updates first.
		c.mu.Lock()
		for i, u := range c.updates {
			if match(u) {
				// Remove from slice.
				c.updates = append(c.updates[:i], c.updates[i+1:]...)
				c.mu.Unlock()
				return u
			}
		}
		c.mu.Unlock()

		select {
		case <-c.notify:
			// New update arrived, loop and check again.
		case <-deadline:
			c.t.Fatalf("timeout waiting for update on device %s", c.deviceID)
			return nil
		}
	}
}

// WaitForSnUpdate waits for an SnUpdate matching the predicate.
func (c *WSClient) WaitForSnUpdate(timeout time.Duration, match func(*sharedv1.SnUpdate) bool) *sharedv1.SnUpdate {
	c.t.Helper()
	u := c.WaitForUpdate(timeout, func(u *apiv1.Update) bool {
		sn := u.GetSnUpdate()
		return sn != nil && match(sn)
	})
	return u.GetSnUpdate()
}

// TryWaitForSnUpdate is like WaitForSnUpdate but returns nil on timeout
// instead of failing the test. Use for non-deterministic flows (e.g. LLM).
func (c *WSClient) TryWaitForSnUpdate(timeout time.Duration, match func(*sharedv1.SnUpdate) bool) *sharedv1.SnUpdate {
	c.t.Helper()
	u := c.TryWaitForUpdate(timeout, func(u *apiv1.Update) bool {
		sn := u.GetSnUpdate()
		return sn != nil && match(sn)
	})
	if u == nil {
		return nil
	}
	return u.GetSnUpdate()
}

// TryWaitForUpdate is like WaitForUpdate but returns nil on timeout
// instead of calling t.Fatalf.
func (c *WSClient) TryWaitForUpdate(timeout time.Duration, match func(*apiv1.Update) bool) *apiv1.Update {
	c.t.Helper()
	deadline := time.After(timeout)
	for {
		c.mu.Lock()
		for i, u := range c.updates {
			if match(u) {
				c.updates = append(c.updates[:i], c.updates[i+1:]...)
				c.mu.Unlock()
				return u
			}
		}
		c.mu.Unlock()

		select {
		case <-c.notify:
		case <-deadline:
			return nil
		}
	}
}

// DrainUpdates returns all currently buffered updates and clears the buffer.
func (c *WSClient) DrainUpdates() []*apiv1.Update {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.updates
	c.updates = nil
	return out
}

func (c *WSClient) readLoop(ctx context.Context) {
	defer close(c.closed)
	for {
		_, data, err := c.conn.Read(ctx)
		if err != nil {
			return
		}
		var frame apiv1.ServerFrame
		if err := proto.Unmarshal(data, &frame); err != nil {
			continue
		}
		if frame.Type == apiv1.ServerFrameType_SERVER_FRAME_TYPE_UPDATE {
			if u := frame.GetUpdate(); u != nil {
				c.mu.Lock()
				c.updates = append(c.updates, u)
				c.mu.Unlock()
				select {
				case c.notify <- struct{}{}:
				default:
				}
			}
		}
	}
}

func (c *WSClient) writeFrame(ctx context.Context, frame *apiv1.ClientFrame) {
	c.t.Helper()
	data, err := proto.Marshal(frame)
	require.NoError(c.t, err)
	err = c.conn.Write(ctx, websocket.MessageBinary, data)
	require.NoError(c.t, err)
}

func (c *WSClient) readServerFrame(ctx context.Context) *apiv1.ServerFrame {
	c.t.Helper()
	readCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, data, err := c.conn.Read(readCtx)
	require.NoError(c.t, err)
	var frame apiv1.ServerFrame
	require.NoError(c.t, proto.Unmarshal(data, &frame))
	return &frame
}

// RegisterUserWithDevice registers a user and returns credentials.
func (e *Env) RegisterUserWithDevice(t *testing.T, phone, deviceID string) (int32, string) {
	t.Helper()
	ctx := context.Background()

	reqResp, err := e.Auth.RequestVerifyCode(ctx, connect.NewRequest(&apiv1.RequestVerifyCodeRequest{
		IdentityType:  apiv1.IdentityType_IDENTITY_TYPE_PHONE,
		IdentityValue: phone,
	}))
	require.NoError(t, err)

	verifyResp, err := e.Auth.VerifyCode(ctx, connect.NewRequest(&apiv1.VerifyCodeRequest{
		VerifyToken: reqResp.Msg.VerifyToken,
		Code:        testVerifyCode,
		DeviceInfo: &apiv1.DeviceInput{
			DeviceId:   deviceID,
			DeviceType: sharedv1.DeviceType_DEVICE_TYPE_CLI,
			DeviceName: "E2E-" + deviceID,
			AppVersion: "0.0.1",
		},
	}))
	require.NoError(t, err)
	return verifyResp.Msg.UserId, verifyResp.Msg.AccessToken
}

// LoginDevice logs in an existing user on a new device and returns
// the access token for that device session.
func (e *Env) LoginDevice(t *testing.T, phone, deviceID string) string {
	t.Helper()
	ctx := context.Background()

	reqResp, err := e.Auth.RequestVerifyCode(ctx, connect.NewRequest(&apiv1.RequestVerifyCodeRequest{
		IdentityType:  apiv1.IdentityType_IDENTITY_TYPE_PHONE,
		IdentityValue: phone,
	}))
	require.NoError(t, err)

	verifyResp, err := e.Auth.VerifyCode(ctx, connect.NewRequest(&apiv1.VerifyCodeRequest{
		VerifyToken: reqResp.Msg.VerifyToken,
		Code:        testVerifyCode,
		DeviceInfo: &apiv1.DeviceInput{
			DeviceId:   deviceID,
			DeviceType: sharedv1.DeviceType_DEVICE_TYPE_DESKTOP,
			DeviceName: "E2E-" + deviceID,
			AppVersion: "0.0.1",
		},
	}))
	require.NoError(t, err)
	return verifyResp.Msg.AccessToken
}

// setupThreeDevices creates User A (2 devices) and User B (1 device),
// establishes a contact relationship, and connects all three to the
// gateway via WebSocket. Returns the WS clients and conversation ID.
func setupThreeDevices(t *testing.T) (wsA1, wsA2, wsB1 *WSClient, convID int64, tokenA1, tokenB1 string) {
	t.Helper()

	phoneA := RandomPhone()
	phoneB := RandomPhone()

	userIDA, tokenA1 := env.RegisterUserWithDevice(t, phoneA, "a-dev1")
	tokenA2 := env.LoginDevice(t, phoneA, "a-dev2")
	userIDB, tokenB1 := env.RegisterUserWithDevice(t, phoneB, "b-dev1")

	convID = env.MakeFriends(t, tokenA1, tokenB1, userIDA, userIDB)

	time.Sleep(500 * time.Millisecond)

	wsA1 = ConnectWS(t, env.GatewayWSURL, tokenA1, "a-dev1")
	wsA2 = ConnectWS(t, env.GatewayWSURL, tokenA2, "a-dev2")
	wsB1 = ConnectWS(t, env.GatewayWSURL, tokenB1, "b-dev1")

	time.Sleep(300 * time.Millisecond)
	wsA1.DrainUpdates()
	wsA2.DrainUpdates()
	wsB1.DrainUpdates()

	return wsA1, wsA2, wsB1, convID, tokenA1, tokenB1
}

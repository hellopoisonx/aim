package wshandler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/authctx"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/config"
	wsmanager "github.com/hellopoisonx/aim/app/gateway/api/internal/ws"
	"github.com/hellopoisonx/aim/app/shared/jwt"
	"github.com/stretchr/testify/require"
)

func dialOfferingBatch(ctx context.Context, serverURL, token string, subprotocols []string) (*websocket.Conn, *http.Response, error) {
	return websocket.Dial(ctx, "ws"+serverURL[len("http"):]+"/ws", &websocket.DialOptions{
		HTTPHeader:   http.Header{"Authorization": []string{"Bearer " + token}},
		Subprotocols: subprotocols,
	})
}

func registeredBatchConf(t *testing.T, manager *wsmanager.Manager, userID int64, deviceID string) wsmanager.FrameBatchConf {
	t.Helper()

	identity := authctx.Identity{UserID: userID, DeviceID: deviceID}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if entry, err := manager.Get(identity); err == nil {
			return entry.FrameBatchConf()
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for registration of user %d", userID)

	return wsmanager.FrameBatchConf{}
}

func TestServeWSNegotiatesFrameBatchSubprotocol(t *testing.T) {
	t.Parallel()

	serverCtx := newTestServiceContext(t)
	serverCtx.Config.WebSocket.FrameBatch = config.WebSocketFrameBatch{Enabled: true, MaxFrames: 8, MaxBytes: 4096}
	manager := wsmanager.NewManager()
	handler := NewWsHandler(serverCtx, manager)
	server := httptest.NewServer(http.HandlerFunc(handler.ServeWS))
	t.Cleanup(server.Close)

	ctx := context.Background()
	token, _, err := jwt.NewManager("test-secret").GenerateAccessToken(42, "batch-device")
	require.NoError(t, err)

	conn, resp, err := dialOfferingBatch(ctx, server.URL, token, []string{wsmanager.SubprotocolFrameBatch})
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.CloseNow() })

	require.Equal(t, wsmanager.SubprotocolFrameBatch, resp.Header.Get("Sec-WebSocket-Protocol"), "the gateway echoes the subprotocol it supports")
	require.Equal(t, wsmanager.SubprotocolFrameBatch, conn.Subprotocol())

	conf := registeredBatchConf(t, manager, 42, "batch-device")
	require.True(t, conf.Enabled(), "a negotiated connection may coalesce frames")
	require.Equal(t, 8, conf.MaxFrames)
	require.Equal(t, 4096, conf.MaxBytes)

	// A client that offers nothing gets one frame per message.
	plainToken, _, err := jwt.NewManager("test-secret").GenerateAccessToken(43, "plain-device")
	require.NoError(t, err)
	plain, plainResp, err := dialOfferingBatch(ctx, server.URL, plainToken, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = plain.CloseNow() })
	require.Empty(t, plainResp.Header.Get("Sec-WebSocket-Protocol"))
	require.False(t, registeredBatchConf(t, manager, 43, "plain-device").Enabled())

	// An unknown subprotocol is not negotiated either.
	other, otherResp, err := dialOfferingBatch(ctx, server.URL, plainToken, []string{"aim.other"})
	if err == nil {
		t.Cleanup(func() { _ = other.CloseNow() })
		require.Empty(t, otherResp.Header.Get("Sec-WebSocket-Protocol"))
	}
}

func TestServeWSKeepsFrameBatchOffWhenDisabled(t *testing.T) {
	t.Parallel()

	serverCtx := newTestServiceContext(t)
	require.False(t, serverCtx.Config.WebSocket.FrameBatch.Enabled, "the test config leaves batching off")
	manager := wsmanager.NewManager()
	handler := NewWsHandler(serverCtx, manager)
	server := httptest.NewServer(http.HandlerFunc(handler.ServeWS))
	t.Cleanup(server.Close)

	ctx := context.Background()
	token, _, err := jwt.NewManager("test-secret").GenerateAccessToken(44, "device")
	require.NoError(t, err)

	conn, resp, err := dialOfferingBatch(ctx, server.URL, token, []string{wsmanager.SubprotocolFrameBatch})
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.CloseNow() })

	require.Empty(t, resp.Header.Get("Sec-WebSocket-Protocol"), "a disabled gateway does not echo the subprotocol")
	require.False(t, registeredBatchConf(t, manager, 44, "device").Enabled())
}

// Package ws provides tests for the GatewayServer gRPC implementation.
package ws

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/authctx"

	"github.com/coder/websocket"
	pb "github.com/hellopoisonx/aim/shared/proto/gateway/pb"
	wspb "github.com/hellopoisonx/aim/shared/proto/ws/pb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
)

const bufSize = 1024 * 1024

type gatewayTestEnv struct {
	manager  *Manager
	listener *bufconn.Listener
	server   *grpc.Server
	client   pb.GatewayServiceClient
	cleanup  func()
}

func setupGatewayTest(t *testing.T) *gatewayTestEnv {
	t.Helper()

	manager := NewManager()

	listener := bufconn.Listen(bufSize)
	server := grpc.NewServer()
	pb.RegisterGatewayServiceServer(server, NewGatewayServer(manager))

	go func() {
		_ = server.Serve(listener)
	}()

	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
			return listener.Dial()
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	require.NoError(t, err)

	client := pb.NewGatewayServiceClient(conn)

	return &gatewayTestEnv{
		manager:  manager,
		listener: listener,
		server:   server,
		client:   client,
		cleanup: func() {
			if err := conn.Close(); err != nil {
				t.Logf("close grpc connection: %v", err)
			}

			server.Stop()
		},
	}
}

type wsTestServer struct {
	manager  *Manager
	server   *httptest.Server
	identity authctx.Identity
	conn     *websocket.Conn
	mu       sync.Mutex
	done     chan struct{}
}

func newWSTestServer(t *testing.T, manager *Manager, userID int64, deviceID string) *wsTestServer {
	t.Helper()

	wsServer := &wsTestServer{
		manager:  manager,
		identity: authctx.Identity{UserID: userID, DeviceID: deviceID},
		done:     make(chan struct{}),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Logf("websocket accept error: %v", err)
			return
		}

		wsServer.mu.Lock()
		wsServer.conn = conn
		wsServer.mu.Unlock()

		ctx, cancel := context.WithCancel(context.Background())
		_, _ = manager.Register(ctx, wsServer.identity, conn, cancel)

		select {
		case <-ctx.Done():
		case <-wsServer.done:
			cancel()
		}

		// Clean up on disconnect - this mirrors the real ws_handler.go defer block
		// Close the websocket connection first (simulates what happens on real disconnect)
		_ = conn.Close(websocket.StatusNormalClosure, "connection closed by server")
		_, _ = manager.Unregister(ctx, wsServer.identity)
	})

	wsServer.server = httptest.NewServer(mux)

	return wsServer
}

func (s *wsTestServer) close() {
	close(s.done)

	// Wait for the handler to unregister instead of guessing a delay.
	waitForManagerEmpty(s.manager, 2*time.Second)

	s.server.Close()
}

func (s *wsTestServer) dialWebSocket(token string) (*websocket.Conn, error) {
	ctx := context.Background()
	conn, _, err := websocket.Dial(ctx, "ws"+s.server.URL[len("http"):]+"/ws", &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + token}},
	})

	return conn, err
}

func waitForRegistration(manager *Manager, userID int64, timeout time.Duration) error {
	return waitForRegistrationCount(manager, userID, 1, timeout)
}

func waitForRegistrationCount(manager *Manager, userID int64, expectedCount int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if manager.CountByUser(userID) >= expectedCount {
			return nil
		}

		time.Sleep(5 * time.Millisecond)
	}

	return fmt.Errorf("timeout waiting for registration of user %d (expected %d, got %d)",
		userID, expectedCount, manager.CountByUser(userID))
}

func readFrame(ctx context.Context, conn *websocket.Conn) (*wspb.WsFrame, error) {
	msgType, data, err := conn.Read(ctx)
	if err != nil {
		return nil, err
	}

	if msgType != websocket.MessageBinary {
		return nil, nil
	}

	return DecodeFrame(data)
}

func TestGatewayServerPushMessage(t *testing.T) {
	t.Parallel()

	env := setupGatewayTest(t)
	t.Cleanup(env.cleanup)

	userID := int64(12345)
	deviceID := "test-device-push"

	wsServer := newWSTestServer(t, env.manager, userID, deviceID)
	t.Cleanup(wsServer.close)

	token := "test-token" // not validated in this test path
	conn, err := wsServer.dialWebSocket(token)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(websocket.StatusNormalClosure, "test done") })

	require.NoError(t, waitForRegistration(env.manager, userID, 500*time.Millisecond))

	require.Equal(t, 1, env.manager.CountByUser(userID))

	ctx := context.Background()
	resp, err := env.client.PushMessage(ctx, &pb.PushMessageReq{
		MessageId:        999,
		ConversationId:   100,
		ConversationType: "single",
		MessageType:      "text",
		Content:          "hello from push",
		SenderId:         111,
		SentAt:           time.Now().UnixMilli(),
		ClientMsgId:      "client-msg-123",
		Mentions:         []string{"42"},
		TargetUserId:     userID,
	})
	require.NoError(t, err)
	require.True(t, resp.Success)

	frame, err := readFrame(ctx, conn)
	require.NoError(t, err)
	require.Equal(t, wspb.FrameType_FRAME_TYPE_PUSH_MESSAGE, frame.GetType())
	require.Equal(t, int64(1), frame.GetSeq())

	payload, err := DecodePayload(frame)
	require.NoError(t, err)

	pushMsg, ok := payload.(*wspb.PushMessagePayload)
	require.True(t, ok)
	require.Equal(t, int64(999), pushMsg.GetMessageId())
	require.Equal(t, "hello from push", pushMsg.GetContent())
	require.Equal(t, "client-msg-123", pushMsg.GetClientMsgId())
	require.Equal(t, []string{"42"}, pushMsg.GetMentions())
}

func TestGatewayServerConnectionSeqIncrementsPerConnection(t *testing.T) {
	t.Parallel()

	env := setupGatewayTest(t)
	t.Cleanup(env.cleanup)

	userID := int64(22345)
	wsServer := newWSTestServer(t, env.manager, userID, "seq-device")
	t.Cleanup(wsServer.close)

	conn, err := wsServer.dialWebSocket("test-token")
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(websocket.StatusNormalClosure, "test done") })

	require.NoError(t, waitForRegistration(env.manager, userID, 500*time.Millisecond))

	ctx := context.Background()
	pushResp, err := env.client.PushMessage(ctx, &pb.PushMessageReq{
		MessageId:        1001,
		ConversationId:   2001,
		ConversationType: "single",
		MessageType:      "text",
		Content:          "first",
		SenderId:         3001,
		SentAt:           time.Now().UnixMilli(),
		ClientMsgId:      "seq-msg-1",
		TargetUserId:     userID,
	})
	require.NoError(t, err)
	require.True(t, pushResp.Success)

	presenceResp, err := env.client.PushPresence(ctx, &pb.PushPresenceReq{
		UserId:       3001,
		Status:       "online",
		UpdatedAt:    time.Now().UnixMilli(),
		TargetUserId: userID,
	})
	require.NoError(t, err)
	require.True(t, presenceResp.Success)

	firstFrame, err := readFrame(ctx, conn)
	require.NoError(t, err)
	require.Equal(t, wspb.FrameType_FRAME_TYPE_PUSH_MESSAGE, firstFrame.GetType())
	require.Equal(t, int64(1), firstFrame.GetSeq())

	secondFrame, err := readFrame(ctx, conn)
	require.NoError(t, err)
	require.Equal(t, wspb.FrameType_FRAME_TYPE_PUSH_PRESENCE, secondFrame.GetType())
	require.Equal(t, int64(2), secondFrame.GetSeq())
}

func TestConnectionWriteQueueAssignsSeqForConcurrentWrites(t *testing.T) {
	t.Parallel()

	env := setupGatewayTest(t)
	t.Cleanup(env.cleanup)

	identity := authctx.Identity{UserID: 22346, DeviceID: "queue-device"}
	wsServer := newWSTestServer(t, env.manager, identity.UserID, identity.DeviceID)
	t.Cleanup(wsServer.close)

	conn, err := wsServer.dialWebSocket("test-token")
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(websocket.StatusNormalClosure, "test done") })

	require.NoError(t, waitForRegistration(env.manager, identity.UserID, 500*time.Millisecond))
	connEntry, err := env.manager.Get(identity)
	require.NoError(t, err)

	const frameCount = 8
	readCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	framesCh := make(chan *wspb.WsFrame, frameCount)
	readErrCh := make(chan error, 1)
	go func() {
		for range frameCount {
			frame, err := readFrame(readCtx, conn)
			if err != nil {
				readErrCh <- err
				return
			}

			framesCh <- frame
		}

		close(framesCh)
	}()

	var wg sync.WaitGroup
	writeErrCh := make(chan error, frameCount)
	for i := range frameCount {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()

			writeErrCh <- connEntry.WriteFrame(context.Background(), wspb.FrameType_FRAME_TYPE_PUSH_NOTIFICATION, &wspb.PushNotificationPayload{
				NotificationType: "seq-test",
				Title:            fmt.Sprintf("title-%d", i),
				Body:             "body",
			})
		}(i)
	}

	wg.Wait()
	close(writeErrCh)
	for err := range writeErrCh {
		require.NoError(t, err)
	}

	frames := make([]*wspb.WsFrame, 0, frameCount)
	for len(frames) < frameCount {
		select {
		case err := <-readErrCh:
			require.NoError(t, err)
		case frame, ok := <-framesCh:
			require.True(t, ok, "reader finished before receiving all frames")
			frames = append(frames, frame)
		case <-readCtx.Done():
			require.NoError(t, readCtx.Err())
		}
	}

	for i, frame := range frames {
		require.Equal(t, wspb.FrameType_FRAME_TYPE_PUSH_NOTIFICATION, frame.GetType())
		require.Equal(t, int64(i+1), frame.GetSeq())
	}
}

func TestConnectionWriteFrameAfterUnregisterReturnsError(t *testing.T) {
	t.Parallel()

	env := setupGatewayTest(t)
	t.Cleanup(env.cleanup)

	identity := authctx.Identity{UserID: 22347, DeviceID: "closed-writer-device"}
	wsServer := newWSTestServer(t, env.manager, identity.UserID, identity.DeviceID)
	t.Cleanup(wsServer.close)

	conn, err := wsServer.dialWebSocket("test-token")
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(websocket.StatusNormalClosure, "test done") })

	require.NoError(t, waitForRegistration(env.manager, identity.UserID, 500*time.Millisecond))
	connEntry, err := env.manager.Get(identity)
	require.NoError(t, err)

	_, err = env.manager.Unregister(context.Background(), identity)
	require.NoError(t, err)

	err = connEntry.WriteFrame(context.Background(), wspb.FrameType_FRAME_TYPE_PUSH_NOTIFICATION, &wspb.PushNotificationPayload{
		NotificationType: "closed",
		Title:            "closed",
		Body:             "writer closed",
	})
	require.ErrorIs(t, err, errConnectionWriterClosed)
}

func TestGatewayServerPushPresence(t *testing.T) {
	t.Parallel()

	env := setupGatewayTest(t)
	t.Cleanup(env.cleanup)

	userID := int64(12346)
	deviceID := "test-device-presence"

	wsServer := newWSTestServer(t, env.manager, userID, deviceID)
	t.Cleanup(wsServer.close)

	conn, err := wsServer.dialWebSocket("test-token")
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(websocket.StatusNormalClosure, "test done") })

	// Call PushPresence via gRPC — TargetUserId specifies which user's connections
	// should receive the push (the friend who needs to see the presence update).
	ctx := context.Background()
	resp, err := env.client.PushPresence(ctx, &pb.PushPresenceReq{
		UserId:       99999, // the user whose status changed
		Status:       "online",
		UpdatedAt:    time.Now().UnixMilli(),
		TargetUserId: userID, // the target user on this node who should receive the push
	})
	require.NoError(t, err)
	require.True(t, resp.Success)

	frame, err := readFrame(ctx, conn)
	require.NoError(t, err)
	require.Equal(t, wspb.FrameType_FRAME_TYPE_PUSH_PRESENCE, frame.GetType())
	require.Equal(t, int64(1), frame.GetSeq())

	payload, err := DecodePayload(frame)
	require.NoError(t, err)

	pushPresence, ok := payload.(*wspb.PushPresencePayload)
	require.True(t, ok)
	require.Equal(t, int64(99999), pushPresence.GetUserId()) // the user whose status changed
	require.Equal(t, "online", pushPresence.GetStatus())
}

func TestGatewayServerKickUser(t *testing.T) {
	t.Parallel()

	env := setupGatewayTest(t)
	t.Cleanup(env.cleanup)

	userID := int64(12347)
	deviceID := "test-device-kick"

	wsServer := newWSTestServer(t, env.manager, userID, deviceID)
	t.Cleanup(wsServer.close)

	conn, err := wsServer.dialWebSocket("test-token")
	require.NoError(t, err)

	require.NoError(t, waitForRegistration(env.manager, userID, 500*time.Millisecond))

	require.Equal(t, 1, env.manager.CountByUser(userID))

	ctx := context.Background()
	resp, err := env.client.KickUser(ctx, &pb.KickUserReq{
		UserId: userID,
		Reason: "test kick reason",
	})
	require.NoError(t, err)
	require.Equal(t, int32(1), resp.GetKickedCount())

	// Cancel triggers Unregister asynchronously; wait for it rather than sleeping.
	waitForManagerEmpty(env.manager, 2*time.Second)

	_, _, err = conn.Read(ctx)
	require.Error(t, err) // connection should be closed

	require.Equal(t, 0, env.manager.CountByUser(userID))
}

func TestGatewayServerKickUserSpecificDevice(t *testing.T) {
	t.Parallel()

	env := setupGatewayTest(t)
	t.Cleanup(env.cleanup)

	userID := int64(12348)

	wsServer1 := newWSTestServer(t, env.manager, userID, "device-1")
	wsServer2 := newWSTestServer(t, env.manager, userID, "device-2")
	t.Cleanup(func() { wsServer1.close(); wsServer2.close() })

	conn1, err := wsServer1.dialWebSocket("test-token")
	require.NoError(t, err)
	conn2, err := wsServer2.dialWebSocket("test-token")
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = conn1.Close(websocket.StatusNormalClosure, "test done")
		_ = conn2.Close(websocket.StatusNormalClosure, "test done")
	})

	require.NoError(t, waitForRegistrationCount(env.manager, userID, 2, 500*time.Millisecond))

	require.Equal(t, 2, env.manager.CountByUser(userID))

	ctx := context.Background()
	resp, err := env.client.KickUser(ctx, &pb.KickUserReq{
		UserId:   userID,
		DeviceId: "device-1",
		Reason:   "kick specific device",
	})
	require.NoError(t, err)
	require.Equal(t, int32(1), resp.GetKickedCount())

	_, _, err = conn1.Read(ctx)
	require.Error(t, err) // connection should be closed

	require.Equal(t, 1, env.manager.CountByUser(userID))
}

func TestGatewayServerDrainNotify(t *testing.T) {
	t.Parallel()

	env := setupGatewayTest(t)
	t.Cleanup(env.cleanup)

	userID1 := int64(12349)
	userID2 := int64(12350)

	wsServer1 := newWSTestServer(t, env.manager, userID1, "device-a")
	wsServer2 := newWSTestServer(t, env.manager, userID2, "device-b")
	t.Cleanup(func() { wsServer1.close(); wsServer2.close() })

	conn1, err := wsServer1.dialWebSocket("test-token")
	require.NoError(t, err)
	conn2, err := wsServer2.dialWebSocket("test-token")
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = conn1.Close(websocket.StatusNormalClosure, "test done")
		_ = conn2.Close(websocket.StatusNormalClosure, "test done")
	})

	require.NoError(t, waitForRegistration(env.manager, userID1, 500*time.Millisecond))
	require.NoError(t, waitForRegistration(env.manager, userID2, 500*time.Millisecond))

	require.Equal(t, 2, env.manager.Count())

	ctx := context.Background()
	drainTimeoutMs := int64(100) // 100ms for fast test
	resp, err := env.client.DrainNotify(ctx, &pb.DrainNotifyReq{
		DrainTimeoutMs: drainTimeoutMs,
		GatewayNodeId:  "test-node-1",
	})
	require.NoError(t, err)
	require.Equal(t, int32(2), resp.GetAffectedCount())

	frame1, err := readFrame(ctx, conn1)
	require.NoError(t, err)
	require.Equal(t, wspb.FrameType_FRAME_TYPE_RECONNECT, frame1.GetType())

	frame2, err := readFrame(ctx, conn2)
	require.NoError(t, err)
	require.Equal(t, wspb.FrameType_FRAME_TYPE_RECONNECT, frame2.GetType())

	payload1, err := DecodePayload(frame1)
	require.NoError(t, err)

	reconnect1, ok := payload1.(*wspb.ReconnectPayload)
	require.True(t, ok)
	require.Equal(t, drainTimeoutMs, reconnect1.GetReconnectDelayMs())
	require.Equal(t, "test-node-1", reconnect1.GetGatewayNodeId())

	// DrainNotify schedules a close after drainTimeoutMs; wait for the manager to
	// observe the cleanup instead of sleeping past it.
	waitForManagerEmpty(env.manager, 5*time.Second)

	_, _, err = conn1.Read(ctx)
	require.Error(t, err) // should be closed after drain timeout

	_, _, err = conn2.Read(ctx)
	require.Error(t, err) // should be closed after drain timeout
}

func TestGatewayServerPushMessageUserNotFound(t *testing.T) {
	t.Parallel()

	env := setupGatewayTest(t)
	t.Cleanup(env.cleanup)

	ctx := context.Background()
	resp, err := env.client.PushMessage(ctx, &pb.PushMessageReq{
		MessageId:        888,
		ConversationId:   200,
		ConversationType: "single",
		MessageType:      "text",
		Content:          "message for nobody",
		SenderId:         111,
		SentAt:           time.Now().UnixMilli(),
		ClientMsgId:      "client-msg-456",
		TargetUserId:     99999, // user that doesn't exist
	})
	require.NoError(t, err)
	require.True(t, resp.Success)
}

func TestGatewayServerPushMessageInvalidArgument(t *testing.T) {
	t.Parallel()

	env := setupGatewayTest(t)
	t.Cleanup(env.cleanup)

	ctx := context.Background()

	_, err := env.client.PushMessage(ctx, &pb.PushMessageReq{
		MessageId:    1,
		TargetUserId: 0,
	})
	require.Error(t, err)
}

func TestGatewayServerPushPresenceInvalidArgument(t *testing.T) {
	t.Parallel()

	env := setupGatewayTest(t)
	t.Cleanup(env.cleanup)

	ctx := context.Background()

	_, err := env.client.PushPresence(ctx, &pb.PushPresenceReq{
		TargetUserId: 0,
	})
	require.Error(t, err)
}

func TestGatewayServerKickUserInvalidArgument(t *testing.T) {
	t.Parallel()

	env := setupGatewayTest(t)
	t.Cleanup(env.cleanup)

	ctx := context.Background()

	_, err := env.client.KickUser(ctx, &pb.KickUserReq{
		UserId: 0,
	})
	require.Error(t, err)
}

func TestGatewayServerDrainNotifyInvalidArgument(t *testing.T) {
	t.Parallel()

	env := setupGatewayTest(t)
	t.Cleanup(env.cleanup)

	ctx := context.Background()

	_, err := env.client.DrainNotify(ctx, &pb.DrainNotifyReq{
		DrainTimeoutMs: 0,
	})
	require.Error(t, err)

	_, err = env.client.DrainNotify(ctx, &pb.DrainNotifyReq{
		DrainTimeoutMs: -100,
	})
	require.Error(t, err)
}

func TestGatewayServerPushMessageMultiDevice(t *testing.T) {
	t.Parallel()

	env := setupGatewayTest(t)
	t.Cleanup(env.cleanup)

	userID := int64(12351)

	wsServer1 := newWSTestServer(t, env.manager, userID, "multi-device-1")
	wsServer2 := newWSTestServer(t, env.manager, userID, "multi-device-2")
	t.Cleanup(func() { wsServer1.close(); wsServer2.close() })

	conn1, err := wsServer1.dialWebSocket("test-token")
	require.NoError(t, err)
	conn2, err := wsServer2.dialWebSocket("test-token")
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = conn1.Close(websocket.StatusNormalClosure, "test done")
		_ = conn2.Close(websocket.StatusNormalClosure, "test done")
	})

	require.NoError(t, waitForRegistrationCount(env.manager, userID, 2, 500*time.Millisecond))

	require.Equal(t, 2, env.manager.CountByUser(userID))

	ctx := context.Background()
	resp, err := env.client.PushMessage(ctx, &pb.PushMessageReq{
		MessageId:        777,
		ConversationId:   300,
		ConversationType: "single",
		MessageType:      "text",
		Content:          "hello to all devices",
		SenderId:         111,
		SentAt:           time.Now().UnixMilli(),
		ClientMsgId:      "multi-device-msg",
		TargetUserId:     userID,
	})
	require.NoError(t, err)
	require.True(t, resp.Success)

	frame1, err := readFrame(ctx, conn1)
	require.NoError(t, err)
	require.Equal(t, wspb.FrameType_FRAME_TYPE_PUSH_MESSAGE, frame1.GetType())
	require.Equal(t, int64(1), frame1.GetSeq())

	frame2, err := readFrame(ctx, conn2)
	require.NoError(t, err)
	require.Equal(t, wspb.FrameType_FRAME_TYPE_PUSH_MESSAGE, frame2.GetType())
	require.Equal(t, int64(1), frame2.GetSeq())

	payload1, _ := DecodePayload(frame1)
	pushMsg1 := payload1.(*wspb.PushMessagePayload)
	payload2, _ := DecodePayload(frame2)
	pushMsg2 := payload2.(*wspb.PushMessagePayload)
	assert.Equal(t, pushMsg1.GetContent(), pushMsg2.GetContent())
	assert.Equal(t, int64(777), pushMsg1.GetMessageId())
}

func TestGatewayServerPushMessageSkipsSourceDeviceForSender(t *testing.T) {
	t.Parallel()

	env := setupGatewayTest(t)
	t.Cleanup(env.cleanup)

	userID := int64(12352)

	wsServer1 := newWSTestServer(t, env.manager, userID, "source-device")
	wsServer2 := newWSTestServer(t, env.manager, userID, "sync-device")
	t.Cleanup(func() { wsServer1.close(); wsServer2.close() })

	conn1, err := wsServer1.dialWebSocket("test-token")
	require.NoError(t, err)
	conn2, err := wsServer2.dialWebSocket("test-token")
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = conn1.Close(websocket.StatusNormalClosure, "test done")
		_ = conn2.Close(websocket.StatusNormalClosure, "test done")
	})

	require.NoError(t, waitForRegistrationCount(env.manager, userID, 2, 500*time.Millisecond))

	ctx := context.Background()
	resp, err := env.client.PushMessage(ctx, &pb.PushMessageReq{
		MessageId:        778,
		ConversationId:   301,
		ConversationType: "direct",
		MessageType:      "text",
		Content:          "sync to other devices",
		SenderId:         userID,
		SentAt:           time.Now().UnixMilli(),
		ClientMsgId:      "skip-source-msg",
		TargetUserId:     userID,
		SourceDeviceId:   "source-device",
	})
	require.NoError(t, err)
	require.True(t, resp.Success)

	frame2, err := readFrame(ctx, conn2)
	require.NoError(t, err)
	require.Equal(t, wspb.FrameType_FRAME_TYPE_PUSH_MESSAGE, frame2.GetType())
	require.Equal(t, int64(1), frame2.GetSeq())

	readCtx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err = readFrame(readCtx, conn1)
	require.Error(t, err)
}

func TestGatewayServerPushMessageDoesNotSkipSameDeviceIDForOtherUser(t *testing.T) {
	t.Parallel()

	env := setupGatewayTest(t)
	t.Cleanup(env.cleanup)

	senderID := int64(12353)
	targetUserID := int64(12354)
	sharedDeviceID := "same-device-id"

	wsServer := newWSTestServer(t, env.manager, targetUserID, sharedDeviceID)
	t.Cleanup(wsServer.close)

	conn, err := wsServer.dialWebSocket("test-token")
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(websocket.StatusNormalClosure, "test done") })

	require.NoError(t, waitForRegistration(env.manager, targetUserID, 500*time.Millisecond))

	ctx := context.Background()
	resp, err := env.client.PushMessage(ctx, &pb.PushMessageReq{
		MessageId:        779,
		ConversationId:   302,
		ConversationType: "direct",
		MessageType:      "text",
		Content:          "deliver to other user same device id",
		SenderId:         senderID,
		SentAt:           time.Now().UnixMilli(),
		ClientMsgId:      "same-device-other-user",
		TargetUserId:     targetUserID,
		SourceDeviceId:   sharedDeviceID,
	})
	require.NoError(t, err)
	require.True(t, resp.Success)

	frame, err := readFrame(ctx, conn)
	require.NoError(t, err)
	require.Equal(t, wspb.FrameType_FRAME_TYPE_PUSH_MESSAGE, frame.GetType())
}

// waitForManagerEmpty blocks until the manager has no registered connections or
// the timeout elapses, so tests observe real cleanup instead of fixed sleeps.
func waitForManagerEmpty(manager *Manager, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if manager.Count() == 0 {
			return
		}

		time.Sleep(2 * time.Millisecond)
	}
}

func TestDeliveryErrorOnlyWhenEveryWriteFailed(t *testing.T) {
	t.Parallel()

	writeErr := errors.New("write failed")

	require.ErrorIs(t, deliveryError(0, writeErr), writeErr)
	require.NoError(t, deliveryError(1, writeErr))
	require.NoError(t, deliveryError(0, nil))
}

func TestDeliverLocalWithoutLocalConnectionsIsNotAnError(t *testing.T) {
	t.Parallel()

	server := NewGatewayServer(NewManager())

	require.NoError(t, server.DeliverLocal(context.Background(), &pb.PushMessageReq{TargetUserId: 42}))
	require.NoError(t, server.DeliverLocalMembers(context.Background(), &pb.PushMessageReq{ConversationId: 1}, []int64{42}))
}

func TestDeliverLocalCursorSkipsSourceDevice(t *testing.T) {
	t.Parallel()

	env := setupGatewayTest(t)
	t.Cleanup(env.cleanup)

	senderID := int64(12401)
	recipientID := int64(12402)

	source := newWSTestServer(t, env.manager, senderID, "source-device")
	syncDevice := newWSTestServer(t, env.manager, senderID, "sync-device")
	recipient := newWSTestServer(t, env.manager, recipientID, "recipient-device")
	t.Cleanup(func() { source.close(); syncDevice.close(); recipient.close() })

	sourceConn, err := source.dialWebSocket("test-token")
	require.NoError(t, err)
	syncConn, err := syncDevice.dialWebSocket("test-token")
	require.NoError(t, err)
	recipientConn, err := recipient.dialWebSocket("test-token")
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = sourceConn.Close(websocket.StatusNormalClosure, "test done")
		_ = syncConn.Close(websocket.StatusNormalClosure, "test done")
		_ = recipientConn.Close(websocket.StatusNormalClosure, "test done")
	})

	require.NoError(t, waitForRegistrationCount(env.manager, senderID, 2, 500*time.Millisecond))
	require.NoError(t, waitForRegistrationCount(env.manager, recipientID, 1, 500*time.Millisecond))

	server := NewGatewayServer(env.manager)
	payload := &wspb.PushTimelineCursorPayload{
		ConversationId: 900,
		TimelineCursor: 7,
		MessageId:      555,
		SenderId:       senderID,
		MessageType:    "text",
		SentAt:         1700000000000,
	}

	require.NoError(t, server.DeliverLocalCursor(context.Background(), payload, []int64{senderID, recipientID}, senderID, "source-device"))

	ctx := context.Background()
	for name, conn := range map[string]*websocket.Conn{"sync device": syncConn, "recipient": recipientConn} {
		frame, err := readFrame(ctx, conn)
		require.NoError(t, err, name)
		require.Equal(t, wspb.FrameType_FRAME_TYPE_PUSH_TIMELINE_CURSOR, frame.GetType(), name)

		decoded, err := DecodePayload(frame)
		require.NoError(t, err, name)
		cursor, ok := decoded.(*wspb.PushTimelineCursorPayload)
		require.True(t, ok, name)
		require.Equal(t, int64(7), cursor.GetTimelineCursor(), name)
		require.Equal(t, int64(555), cursor.GetMessageId(), name)
	}

	readCtx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err = readFrame(readCtx, sourceConn)
	require.Error(t, err, "the source device already holds the message and is not written to")
}

func TestDeliverLocalCursorWithoutLocalConnectionsIsNotAnError(t *testing.T) {
	t.Parallel()

	server := NewGatewayServer(NewManager())

	err := server.DeliverLocalCursor(context.Background(), &wspb.PushTimelineCursorPayload{ConversationId: 1}, []int64{42}, 7, "device-a")
	require.NoError(t, err)
}

func TestConnectionWriteFrameCarriesConnectionIDAndTraceID(t *testing.T) {
	t.Parallel()

	env := setupGatewayTest(t)
	t.Cleanup(env.cleanup)

	userID := int64(32345)
	deviceID := "trace-device"
	wsServer := newWSTestServer(t, env.manager, userID, deviceID)
	t.Cleanup(wsServer.close)

	conn, err := wsServer.dialWebSocket("test-token")
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(websocket.StatusNormalClosure, "test done") })

	require.NoError(t, waitForRegistration(env.manager, userID, 500*time.Millisecond))

	entry, err := env.manager.Get(authctx.Identity{UserID: userID, DeviceID: deviceID})
	require.NoError(t, err)
	require.NotEmpty(t, entry.ID)

	traceID, err := trace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
	require.NoError(t, err)
	spanID, err := trace.SpanIDFromHex("00f067aa0ba902b7")
	require.NoError(t, err)

	ctx := trace.ContextWithSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    traceID,
		SpanID:     spanID,
		TraceFlags: trace.FlagsSampled,
	}))

	require.NoError(t, entry.WriteFrame(ctx, wspb.FrameType_FRAME_TYPE_PUSH_PRESENCE, &wspb.PushPresencePayload{
		UserId: userID,
		Status: "online",
	}))

	frame, err := readFrame(context.Background(), conn)
	require.NoError(t, err)
	require.Equal(t, wspb.FrameType_FRAME_TYPE_PUSH_PRESENCE, frame.GetType())
	require.Equal(t, "4bf92f3577b34da6a3ce929d0e0e4736", frame.GetTraceId())
}

func TestGatewayServerPushMessageCarriesOriginTraceID(t *testing.T) {
	t.Parallel()

	env := setupGatewayTest(t)
	t.Cleanup(env.cleanup)

	userID := int64(42345)
	wsServer := newWSTestServer(t, env.manager, userID, "origin-trace-device")
	t.Cleanup(wsServer.close)

	conn, err := wsServer.dialWebSocket("test-token")
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(websocket.StatusNormalClosure, "test done") })

	require.NoError(t, waitForRegistration(env.manager, userID, 500*time.Millisecond))

	const originTraceID = "4bf92f3577b34da6a3ce929d0e0e4736"

	resp, err := env.client.PushMessage(context.Background(), &pb.PushMessageReq{
		MessageId:        1001,
		ConversationId:   100,
		ConversationType: "direct",
		MessageType:      "text",
		Content:          "hello",
		SenderId:         111,
		SentAt:           time.Now().UnixMilli(),
		ClientMsgId:      "cid-origin",
		TargetUserId:     userID,
		OriginTraceId:    originTraceID,
	})
	require.NoError(t, err)
	require.True(t, resp.Success)

	frame, err := readFrame(context.Background(), conn)
	require.NoError(t, err)
	require.Equal(t, wspb.FrameType_FRAME_TYPE_PUSH_MESSAGE, frame.GetType())

	payload, err := DecodePayload(frame)
	require.NoError(t, err)

	pushMsg, ok := payload.(*wspb.PushMessagePayload)
	require.True(t, ok)
	require.Equal(t, originTraceID, pushMsg.GetOriginTraceId())
}

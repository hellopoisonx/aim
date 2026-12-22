package ws

import (
	"context"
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
	"google.golang.org/protobuf/proto"
)

// pair is an accepted server-side connection next to its dialled client, with
// a Connection whose write queue exists but whose writer is not started, so
// a test controls exactly what flush() sees.
type pair struct {
	server *websocket.Conn
	client *websocket.Conn
	conn   *Connection
	done   chan struct{}
}

// newPair accepts one WebSocket connection and builds a Connection around the
// server side with the given batching limits. The writer loop is not started.
func newPair(t *testing.T, batch FrameBatchConf) *pair {
	t.Helper()

	p := &pair{done: make(chan struct{})}
	accepted := make(chan *websocket.Conn, 1)

	mux := http.NewServeMux()
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			CompressionMode: websocket.CompressionDisabled,
			Subprotocols:    []string{SubprotocolFrameBatch},
		})
		if err != nil {
			return
		}
		accepted <- c
		<-p.done
		_ = c.CloseNow()
	})

	server := httptest.NewServer(mux)
	t.Cleanup(func() {
		close(p.done)
		server.Close()
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)

	client, _, err := websocket.Dial(ctx, "ws"+server.URL[len("http"):]+"/ws", &websocket.DialOptions{
		Subprotocols: []string{SubprotocolFrameBatch},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.CloseNow() })

	select {
	case p.server = <-accepted:
	case <-ctx.Done():
		t.Fatal("server never accepted the connection")
	}

	p.client = client
	p.conn = newConnection(authctx.Identity{UserID: 1, DeviceID: "d"}, p.server, func() {}, time.Now().UnixMilli())
	p.conn.batchConf = batch

	return p
}

func pushFrame(content string) *wspb.WsFrame {
	payload, err := EncodePayload(&wspb.PushMessagePayload{MessageId: 1, Content: content})
	if err != nil {
		panic(err)
	}
	return BuildFrame(wspb.FrameType_FRAME_TYPE_PUSH_MESSAGE, 0, payload)
}

func queued(frame *wspb.WsFrame, skipReplay bool) writeRequest {
	return writeRequest{
		ctx:        context.Background(),
		frame:      shallowCopyFrame(frame),
		result:     make(chan error, 1),
		skipReplay: skipReplay,
	}
}

// readAllMessages drains every message the client received so far.
func readAllMessages(t *testing.T, client *websocket.Conn) []*wspb.WsFrame {
	t.Helper()

	var frames []*wspb.WsFrame
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		_, data, err := client.Read(ctx)
		cancel()
		if err != nil {
			break
		}
		frame, err := DecodeFrame(data)
		require.NoError(t, err)
		frames = append(frames, frame)
	}
	return frames
}

func innerFrames(t *testing.T, envelope *wspb.WsFrame) []*wspb.WsFrame {
	t.Helper()
	require.Equal(t, wspb.FrameType_FRAME_TYPE_FRAME_BATCH, envelope.GetType())
	require.Equal(t, int64(0), envelope.GetSeq(), "envelope must not carry a seq")
	require.Empty(t, envelope.GetTraceId(), "envelope must not carry a trace id")

	var batch wspb.FrameBatch
	require.NoError(t, proto.Unmarshal(envelope.GetPayload(), &batch))
	return batch.GetFrames()
}

func TestFlushCoalescesQueuedFramesWhenNegotiated(t *testing.T) {
	t.Parallel()

	p := newPair(t, FrameBatchConf{MaxFrames: 8, MaxBytes: 64 * 1024})
	conn := p.conn
	conn.replay = mustNewReplayStore()

	var reqs []writeRequest
	for i := 0; i < 4; i++ {
		req := queued(pushFrame("m"+string(rune('1'+i))), false)
		reqs = append(reqs, req)
		conn.writeCh <- req
	}
	first := queued(pushFrame("m0"), false)
	reqs = append([]writeRequest{first}, reqs...)

	conn.flush(first)

	for i, req := range reqs {
		select {
		case err := <-req.result:
			require.NoError(t, err, "request %d", i)
		default:
			t.Fatalf("request %d was never completed", i)
		}
	}

	messages := readAllMessages(t, p.client)
	require.Len(t, messages, 1, "five queued frames must share one WebSocket message")

	inner := innerFrames(t, messages[0])
	require.Len(t, inner, 5)
	for i, frame := range inner {
		require.Equal(t, wspb.FrameType_FRAME_TYPE_PUSH_MESSAGE, frame.GetType())
		require.Equal(t, int64(i+1), frame.GetSeq(), "inner seq must be assigned in queue order")
	}
	var payload wspb.PushMessagePayload
	require.NoError(t, proto.Unmarshal(inner[0].GetPayload(), &payload))
	require.Equal(t, "m0", payload.GetContent())

	// Written replayable frames join the pending queue one by one.
	require.Len(t, conn.replay.PendingAfter(conn.Identity, 0), 5)
}

func TestFlushWithoutNegotiationWritesOneFramePerMessage(t *testing.T) {
	t.Parallel()

	p := newPair(t, FrameBatchConf{})
	conn := p.conn

	for i := 0; i < 3; i++ {
		conn.writeCh <- queued(pushFrame("queued"), false)
	}
	first := queued(pushFrame("first"), false)

	conn.flush(first)

	require.NoError(t, <-first.result)
	assert.Len(t, conn.writeCh, 3, "queued frames stay queued when batching is off")

	messages := readAllMessages(t, p.client)
	require.Len(t, messages, 1)
	require.Equal(t, wspb.FrameType_FRAME_TYPE_PUSH_MESSAGE, messages[0].GetType())
	require.Equal(t, int64(1), messages[0].GetSeq())
}

func TestFlushHonoursMaxFrames(t *testing.T) {
	t.Parallel()

	p := newPair(t, FrameBatchConf{MaxFrames: 4, MaxBytes: 64 * 1024})
	conn := p.conn
	conn.replay = mustNewReplayStore()

	for i := 0; i < 4; i++ {
		conn.writeCh <- queued(pushFrame("q"), false)
	}

	var reqs []writeRequest
	for round := 0; round < 2; round++ {
		first := queued(pushFrame("first"), false)
		reqs = append(reqs, first)
		conn.flush(first)
	}
	for _, req := range reqs {
		require.NoError(t, <-req.result)
	}
	assert.Empty(t, conn.writeCh, "every queued frame was written")

	messages := readAllMessages(t, p.client)
	require.Len(t, messages, 2)
	require.Len(t, innerFrames(t, messages[0]), 4, "the batch stops at MaxFrames")
	require.Len(t, innerFrames(t, messages[1]), 2, "the remainder forms the last batch")

	var seqs []int64
	for _, message := range messages {
		for _, frame := range innerFrames(t, message) {
			seqs = append(seqs, frame.GetSeq())
		}
	}
	require.Equal(t, []int64{1, 2, 3, 4, 5, 6}, seqs, "seq stays contiguous across batches")
}

func TestFlushHonoursMaxBytes(t *testing.T) {
	t.Parallel()

	// Each frame carries ~300 bytes of content, so a 700-byte cap fits two.
	p := newPair(t, FrameBatchConf{MaxFrames: 16, MaxBytes: 700})
	conn := p.conn

	for i := 0; i < 4; i++ {
		conn.writeCh <- queued(pushFrame(string(make([]byte, 300))), false)
	}
	first := queued(pushFrame(string(make([]byte, 300))), false)
	conn.flush(first)
	require.NoError(t, <-first.result)

	messages := readAllMessages(t, p.client)
	require.Len(t, messages, 1)
	assert.Len(t, innerFrames(t, messages[0]), 3, "two queued frames fit under the cap, the third does not")
}

func TestFlushBatchKeepsReplayFramesSkipReplay(t *testing.T) {
	t.Parallel()

	p := newPair(t, FrameBatchConf{MaxFrames: 8, MaxBytes: 64 * 1024})
	conn := p.conn
	conn.replay = mustNewReplayStore()
	identity := conn.Identity

	// A replayed frame carries its original seq and must not re-enter pending.
	replayed := pushFrame("replay")
	replayed.Seq = 7
	replayReq := queued(replayed, true)
	fresh := queued(pushFrame("fresh"), false)
	conn.writeCh <- fresh

	conn.flush(replayReq)
	require.NoError(t, <-replayReq.result)
	require.NoError(t, <-fresh.result)

	pending := conn.replay.PendingAfter(identity, 0)
	require.Len(t, pending, 1, "only the fresh frame is pending")
	require.Equal(t, int64(1), pending[0].GetSeq(), "the fresh frame gets the connection's next seq")
}

func TestFlushFailsEveryFrameWhenSocketIsClosed(t *testing.T) {
	t.Parallel()

	p := newPair(t, FrameBatchConf{MaxFrames: 8, MaxBytes: 64 * 1024})
	conn := p.conn

	// Close both ends without the close handshake: the pair's server side has
	// no reader, so a graceful Close would only wait out its timeout.
	require.NoError(t, p.client.CloseNow())
	_ = p.server.CloseNow()

	var reqs []writeRequest
	for i := 0; i < 3; i++ {
		req := queued(pushFrame("x"), false)
		reqs = append(reqs, req)
		conn.writeCh <- req
	}
	first := queued(pushFrame("first"), false)
	reqs = append([]writeRequest{first}, reqs...)
	conn.flush(first)

	for i, req := range reqs {
		require.Error(t, <-req.result, "request %d must report the write failure", i)
	}
}

func TestEnqueueLocalMembersFansOutToEveryMemberInParallel(t *testing.T) {
	t.Parallel()

	env := setupGatewayTest(t)
	t.Cleanup(env.cleanup)

	const members = 16
	memberIDs := make([]int64, 0, members)
	clients := make([]*websocket.Conn, 0, members)
	for i := 0; i < members; i++ {
		userID := int64(500 + i)
		memberIDs = append(memberIDs, userID)
		server := newWSTestServer(t, env.manager, userID, "device")
		t.Cleanup(server.close)

		client, err := server.dialWebSocket("test-token")
		require.NoError(t, err)
		t.Cleanup(func() { _ = client.CloseNow() })
		clients = append(clients, client)
	}
	for i := range clients {
		require.NoError(t, waitForRegistrationCount(env.manager, int64(500+i), 1, 2*time.Second))
	}

	gateway := NewGatewayServer(env.manager)
	var pending PendingWrites
	require.NoError(t, gateway.EnqueueLocalMembers(context.Background(), &pb.PushMessageReq{
		MessageId:      42,
		ConversationId: 7,
		Content:        "hello",
		SenderId:       999,
	}, memberIDs, &pending))
	assert.Equal(t, members, pending.Len())

	written, inflight, err := gateway.Await(context.Background(), "test", &pending, 0)
	require.NoError(t, err)
	assert.Equal(t, int32(members), written)
	assert.Equal(t, int32(0), inflight)

	for i, client := range clients {
		frame, err := readFrame(context.Background(), client)
		require.NoError(t, err, "client %d", i)
		require.Equal(t, wspb.FrameType_FRAME_TYPE_PUSH_MESSAGE, frame.GetType())
		require.Equal(t, int64(1), frame.GetSeq(), "each connection has its own seq space")
	}
}

func TestEnqueueLocalMembersSkipsSourceDevice(t *testing.T) {
	t.Parallel()

	env := setupGatewayTest(t)
	t.Cleanup(env.cleanup)

	sender := newWSTestServer(t, env.manager, 700, "source-device")
	t.Cleanup(sender.close)
	senderClient, err := sender.dialWebSocket("test-token")
	require.NoError(t, err)
	t.Cleanup(func() { _ = senderClient.CloseNow() })

	other := newWSTestServer(t, env.manager, 701, "other-device")
	t.Cleanup(other.close)
	otherClient, err := other.dialWebSocket("test-token")
	require.NoError(t, err)
	t.Cleanup(func() { _ = otherClient.CloseNow() })

	require.NoError(t, waitForRegistrationCount(env.manager, 700, 1, 2*time.Second))
	require.NoError(t, waitForRegistrationCount(env.manager, 701, 1, 2*time.Second))

	gateway := NewGatewayServer(env.manager)
	var pending PendingWrites
	require.NoError(t, gateway.EnqueueLocalMembers(context.Background(), &pb.PushMessageReq{
		MessageId:      43,
		SenderId:       700,
		SourceDeviceId: "source-device",
	}, []int64{700, 701}, &pending))
	assert.Equal(t, 1, pending.Len(), "the source device is not queued")

	written, _, err := gateway.Await(context.Background(), "test", &pending, 0)
	require.NoError(t, err)
	assert.Equal(t, int32(1), written)

	frame, err := readFrame(context.Background(), otherClient)
	require.NoError(t, err)
	require.Equal(t, wspb.FrameType_FRAME_TYPE_PUSH_MESSAGE, frame.GetType())

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, _, err = senderClient.Read(ctx)
	require.Error(t, err, "the source device must not receive the frame")
}

func TestAwaitTimesOutAndLeavesFramesInFlight(t *testing.T) {
	t.Parallel()

	p := newPair(t, FrameBatchConf{MaxFrames: 8, MaxBytes: 64 * 1024})
	// No writer loop runs for the pair, so the queued frame is never written.

	var pending PendingWrites
	write, err := p.conn.enqueueFrame(context.Background(), pushFrame("stuck"), nil, false)
	require.NoError(t, err)
	pending.Add(write)

	gateway := NewGatewayServer(NewManager())
	written, inflight, err := gateway.Await(context.Background(), "test", &pending, 30*time.Millisecond)
	require.NoError(t, err, "in-flight frames are not a delivery failure")
	assert.Equal(t, int32(0), written)
	assert.Equal(t, int32(1), inflight)

	// Without a timeout the wait blocks until the writer reports; a closed
	// writer reports errConnectionWriterClosed for everything it queued.
	closed := newPair(t, FrameBatchConf{})
	var closedPending PendingWrites
	for i := 0; i < 2; i++ {
		w, err := closed.conn.enqueueFrame(context.Background(), pushFrame("x"), nil, false)
		require.NoError(t, err)
		closedPending.Add(w)
	}
	close(closed.conn.writerStop)
	close(closed.conn.writerDone)

	_, _, err = gateway.Await(context.Background(), "test", &closedPending, 0)
	require.Error(t, err, "every write failed, so the delivery is a failure")
}

func TestEnqueueFrameRejectsWhenWriterIsGone(t *testing.T) {
	t.Parallel()

	p := newPair(t, FrameBatchConf{})
	close(p.conn.writerStop)
	close(p.conn.writerDone)

	_, err := p.conn.enqueueFrame(context.Background(), pushFrame("x"), nil, false)
	require.ErrorIs(t, err, errConnectionWriterClosed)
}

func TestEnqueueFrameTimesOutWhenQueueIsFull(t *testing.T) {
	t.Parallel()

	p := newPair(t, FrameBatchConf{})
	for len(p.conn.writeCh) < cap(p.conn.writeCh) {
		p.conn.writeCh <- queued(pushFrame("fill"), false)
	}

	old := enqueueTimeout
	enqueueTimeout = 20 * time.Millisecond
	t.Cleanup(func() { enqueueTimeout = old })

	start := time.Now()
	_, err := p.conn.enqueueFrame(context.Background(), pushFrame("overflow"), nil, false)
	require.ErrorIs(t, err, errWriteQueueFull)
	assert.Less(t, time.Since(start), time.Second)
}

func TestShallowCopyFrameSharesPayloadButNotHeader(t *testing.T) {
	t.Parallel()

	frame := pushFrame("body")
	frame.Seq = 9
	frame.TraceId = "trace"

	copied := shallowCopyFrame(frame)
	assert.Equal(t, int64(9), copied.GetSeq(), "an already assigned seq (replay) is kept")
	assert.Equal(t, "trace", copied.GetTraceId())
	assert.Same(t, &frame.Payload[0], &copied.Payload[0], "payload bytes are shared, not copied")

	copied.Seq = 10
	copied.TraceId = "other"
	assert.Equal(t, int64(9), frame.GetSeq())
	assert.Equal(t, "trace", frame.GetTraceId())
}

func TestReplayStoreShardsDoNotShareOneLock(t *testing.T) {
	t.Parallel()

	store, err := NewReplayStore()
	require.NoError(t, err)

	identities := []authctx.Identity{
		{UserID: 1, DeviceID: "a"}, {UserID: 2, DeviceID: "b"},
		{UserID: 3, DeviceID: "c"}, {UserID: 4, DeviceID: "d"},
	}
	shards := map[*replayShard]struct{}{}
	for _, identity := range identities {
		shards[store.shard(identity)] = struct{}{}
	}
	require.Greater(t, len(shards), 1, "the sample must span more than one shard")

	var wg sync.WaitGroup
	for _, identity := range identities {
		wg.Add(1)
		go func(identity authctx.Identity) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				frame := pushFrame("x")
				frame.Seq = int64(i + 1)
				store.Append(identity, frame)
				store.Ack(identity, int64(i))
			}
		}(identity)
	}
	wg.Wait()
	for _, identity := range identities {
		assert.Equal(t, 1, store.Len(identity), "identity %+v keeps only its last frame", identity)
	}
}

package ws

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/authctx"

	"github.com/coder/websocket"
	pb "github.com/hellopoisonx/aim/shared/proto/gateway/pb"
	wspb "github.com/hellopoisonx/aim/shared/proto/ws/pb"
	"google.golang.org/protobuf/proto"
)

// benchFanout builds n live connections that negotiated aim.batch on one
// manager, each with a client reader that counts inner frames, and returns
// the gateway, the member ids and the frame counter.
func benchFanout(b *testing.B, n int, batch FrameBatchConf) (*GatewayServer, []int64, *atomic.Int64) {
	b.Helper()

	manager := NewManager()
	var received atomic.Int64

	mux := http.NewServeMux()
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		var userID int64
		if _, err := fmt.Sscanf(r.URL.Query().Get("u"), "%d", &userID); err != nil {
			return
		}
		server, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			CompressionMode: websocket.CompressionDisabled,
			Subprotocols:    []string{SubprotocolFrameBatch},
		})
		if err != nil {
			return
		}
		ctx, cancel := context.WithCancel(context.Background())
		identity := authctx.Identity{UserID: userID, DeviceID: fmt.Sprintf("d%d", userID)}
		_, _ = manager.Register(ctx, identity, server, cancel, WithFrameBatching(batch))
		// Keep the server side reading so close handshakes complete.
		// Keep the server side reading so close handshakes complete, and stop
		// the writer once the socket is gone so the benchmark leaks nothing.
		go func() {
			defer cancel()
			defer manager.Unregister(context.WithoutCancel(ctx), identity)
			for {
				if _, _, err := server.Read(ctx); err != nil {
					return
				}
			}
		}()
	})
	httpServer := httptest.NewServer(mux)
	b.Cleanup(httpServer.Close)

	memberIDs := make([]int64, 0, n)
	for i := 0; i < n; i++ {
		userID := int64(1000 + i)
		memberIDs = append(memberIDs, userID)

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		client, _, err := websocket.Dial(ctx, fmt.Sprintf("ws%s/ws?u=%d", httpServer.URL[len("http"):], userID), &websocket.DialOptions{
			Subprotocols: []string{SubprotocolFrameBatch},
		})
		cancel()
		if err != nil {
			b.Fatalf("dial %d: %v", i, err)
		}
		b.Cleanup(func() { _ = client.CloseNow() })

		go func() {
			for {
				_, data, err := client.Read(context.Background())
				if err != nil {
					return
				}
				frame, err := DecodeFrame(data)
				if err != nil {
					continue
				}
				if frame.GetType() == wspb.FrameType_FRAME_TYPE_FRAME_BATCH {
					var envelope wspb.FrameBatch
					if proto.Unmarshal(frame.GetPayload(), &envelope) == nil {
						received.Add(int64(len(envelope.GetFrames())))
					}
					continue
				}
				received.Add(1)
			}
		}()
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if manager.Count() == n {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if manager.Count() != n {
		b.Fatalf("registered %d of %d connections", manager.Count(), n)
	}

	return NewGatewayServer(manager), memberIDs, &received
}

// BenchmarkFanoutToMembers measures one group fan-out to n local connections,
// end to end: DeliverLocalMembers returns after every socket write finished,
// and the loop then waits for the client readers to see every frame so TCP
// buffers never hide a stalled writer. Run with -benchtime to scale.
func BenchmarkFanoutToMembers(b *testing.B) {
	content := make([]byte, 200)
	for i := range content {
		content[i] = 'x'
	}
	req := &pb.PushMessageReq{
		MessageId:        1,
		ConversationId:   7,
		ConversationType: "group",
		MessageType:      "text",
		Content:          string(content),
		SenderId:         999,
	}

	for _, n := range []int{50, 200} {
		for _, mode := range []struct {
			name     string
			batch    FrameBatchConf
			pipeline int // events queued before one Await; 1 = synchronous per event
		}{
			{"sync", FrameBatchConf{}, 1},
			{"pipeline", FrameBatchConf{}, 8},
			{"pipeline+batch", FrameBatchConf{MaxFrames: 64, MaxBytes: 24576}, 8},
		} {
			b.Run(fmt.Sprintf("members=%d/%s", n, mode.name), func(b *testing.B) {
				gateway, memberIDs, received := benchFanout(b, n, mode.batch)

				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i += mode.pipeline {
					var pending PendingWrites
					for j := 0; j < mode.pipeline && i+j < b.N; j++ {
						req.MessageId = int64(i + j + 1)
						if err := gateway.EnqueueLocalMembers(context.Background(), req, memberIDs, &pending); err != nil {
							b.Fatal(err)
						}
					}
					if _, _, err := gateway.Await(context.Background(), "bench", &pending, 0); err != nil {
						b.Fatal(err)
					}
				}
				b.StopTimer()

				want := int64(b.N) * int64(n)
				deadline := time.Now().Add(30 * time.Second)
				for received.Load() < want && time.Now().Before(deadline) {
					time.Sleep(time.Millisecond)
				}
				if got := received.Load(); got != want {
					b.Fatalf("clients received %d of %d frames", got, want)
				}
				b.ReportMetric(float64(want)/b.Elapsed().Seconds(), "frames/s")
			})
		}
	}
}

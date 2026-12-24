package rocketmq

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// fakeRemotingServer speaks just enough of the remoting protocol for
// AdminClient tests: it decodes each request and hands it to handle.
func fakeRemotingServer(t *testing.T, handle func(code int16, body []byte) (int16, string, any)) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				var total int32
				if err := binary.Read(conn, binary.BigEndian, &total); err != nil {
					return
				}
				frame := make([]byte, total)
				if _, err := io.ReadFull(conn, frame); err != nil {
					return
				}
				headerLen := int(binary.BigEndian.Uint32(frame[:4]) & 0xFFFFFF)
				var request remotingCommand
				if err := json.Unmarshal(frame[4:4+headerLen], &request); err != nil {
					return
				}
				code, remark, responseBody := handle(request.Code, frame[4+headerLen:])

				var encodedBody []byte
				if responseBody != nil {
					encodedBody, _ = json.Marshal(responseBody)
				}
				header, _ := json.Marshal(remotingCommand{Code: code, Remark: remark, Opaque: request.Opaque})
				out := make([]byte, 8+len(header)+len(encodedBody))
				binary.BigEndian.PutUint32(out[:4], uint32(4+len(header)+len(encodedBody)))
				binary.BigEndian.PutUint32(out[4:8], uint32(len(header)))
				copy(out[8:], header)
				copy(out[8+len(header):], encodedBody)
				conn.Write(out)
			}(conn)
		}
	}()
	return listener.Addr().String()
}

func TestEnsureTopicsAndGroups(t *testing.T) {
	var addr string
	var topicCalls, groupCalls atomic.Int32
	addr = fakeRemotingServer(t, func(code int16, body []byte) (int16, string, any) {
		switch code {
		case opGetBrokerClusterInfo:
			return 0, "", map[string]any{
				"brokerAddrTable": map[string]any{
					"broker-a": map[string]any{
						"cluster":     "DefaultCluster",
						"brokerAddrs": map[string]string{"0": addr},
					},
					"broker-b": map[string]any{
						"cluster":     "DefaultCluster",
						"brokerAddrs": map[string]string{"1": "127.0.0.1:1"},
					},
					"broker-c": map[string]any{
						"cluster":     "OtherCluster",
						"brokerAddrs": map[string]string{"0": "127.0.0.1:2"},
					},
				},
			}
		case opUpdateAndCreateTopicList:
			topicCalls.Add(1)
			var req struct {
				TopicConfigList []map[string]any `json:"topicConfigList"`
			}
			if err := json.Unmarshal(body, &req); err != nil {
				t.Errorf("decode topic list: %v", err)
			}
			if len(req.TopicConfigList) != 2 {
				t.Errorf("topic list len = %d, want 2", len(req.TopicConfigList))
			}
			for _, tc := range req.TopicConfigList {
				attrs, _ := tc["attributes"].(map[string]any)
				switch tc["topicName"] {
				case "fifo-topic":
					if attrs["+message.type"] != "FIFO" {
						t.Errorf("fifo attributes = %v, want +message.type=FIFO", attrs)
					}
				case "normal-topic":
					if len(attrs) != 0 {
						t.Errorf("normal attributes = %v, want empty", attrs)
					}
				}
				if tc["readQueueNums"] != float64(8) || tc["writeQueueNums"] != float64(8) {
					t.Errorf("queue nums = %v/%v, want 8/8", tc["readQueueNums"], tc["writeQueueNums"])
				}
			}
			return 0, "", nil
		case opUpdateAndCreateSubscriptionList:
			groupCalls.Add(1)
			var req struct {
				GroupConfigList []map[string]any `json:"groupConfigList"`
			}
			if err := json.Unmarshal(body, &req); err != nil {
				t.Errorf("decode group list: %v", err)
			}
			if len(req.GroupConfigList) != 2 {
				t.Errorf("group list len = %d, want 2", len(req.GroupConfigList))
			}
			for _, gc := range req.GroupConfigList {
				want := gc["groupName"] == "ordered-group"
				if gc["consumeMessageOrderly"] != want {
					t.Errorf("group %v orderly = %v, want %v", gc["groupName"], gc["consumeMessageOrderly"], want)
				}
			}
			return 0, "", nil
		default:
			t.Errorf("unexpected request code %d", code)
			return 1, "unexpected", nil
		}
	})

	client := NewAdminClient(addr)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := client.EnsureTopicsAndGroups(ctx, "DefaultCluster", 8,
		[]TopicSpec{{Name: "fifo-topic", MessageType: "FIFO"}, {Name: "normal-topic"}},
		[]GroupSpec{{Name: "ordered-group", Orderly: true}, {Name: "plain-group"}},
	)
	if err != nil {
		t.Fatalf("EnsureTopicsAndGroups: %v", err)
	}
	if topicCalls.Load() != 1 || groupCalls.Load() != 1 {
		t.Errorf("topicCalls=%d groupCalls=%d, want 1/1", topicCalls.Load(), groupCalls.Load())
	}
}

func TestNormalizeNumericKeys(t *testing.T) {
	raw := []byte(`{"brokerAddrTable":{"broker-a":{"brokerAddrs":{0:"rocketmq-broker:10911"},"cluster":"DefaultCluster"}}}`)
	body := normalizeNumericKeys(raw)
	var info struct {
		BrokerAddrTable map[string]struct {
			Cluster     string            `json:"cluster"`
			BrokerAddrs map[string]string `json:"brokerAddrs"`
		} `json:"brokerAddrTable"`
	}
	if err := json.Unmarshal(body, &info); err != nil {
		t.Fatalf("unmarshal normalized cluster info: %v (%s)", err, body)
	}
	if got := info.BrokerAddrTable["broker-a"].BrokerAddrs["0"]; got != "rocketmq-broker:10911" {
		t.Fatalf("master addr = %q, want rocketmq-broker:10911", got)
	}
}

func TestEnsureReturnsBrokerError(t *testing.T) {
	var addr string
	addr = fakeRemotingServer(t, func(code int16, _ []byte) (int16, string, any) {
		if code == opGetBrokerClusterInfo {
			return 0, "", map[string]any{
				"brokerAddrTable": map[string]any{
					"broker-a": map[string]any{
						"cluster":     "DefaultCluster",
						"brokerAddrs": map[string]string{"0": addr},
					},
				},
			}
		}
		return 1, "topic name is illegal", nil
	})
	client := NewAdminClient(addr)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := client.EnsureTopicsAndGroups(ctx, "DefaultCluster", 4, []TopicSpec{{Name: "bad"}}, nil)
	if err == nil || !strings.Contains(err.Error(), "topic name is illegal") {
		t.Fatalf("EnsureTopicsAndGroups error = %v, want broker remark", err)
	}
}

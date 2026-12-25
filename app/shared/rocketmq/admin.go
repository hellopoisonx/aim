package rocketmq

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"regexp"
	"sort"
	"sync/atomic"
	"time"
)

// The v5 Go SDK only covers produce/consume over the gRPC proxy: its protocol
// Admin service exposes ChangeLogLevel alone. Topic and subscription-group
// bootstrap therefore speaks the broker's remoting protocol directly, issuing
// the same batch RPCs as mqadmin's updateTopicList/updateSubGroupList.
const (
	opGetBrokerClusterInfo            = 106
	opUpdateAndCreateTopicList        = 18
	opUpdateAndCreateSubscriptionList = 225
	remotingVersion                   = 317
	remotingTimeout                   = 10 * time.Second
	waitAttempts                      = 60
	waitInterval                      = 2 * time.Second
)

// TopicSpec is one topic to create or update.
type TopicSpec struct {
	Name        string
	MessageType string // "FIFO", "TRANSACTION", or "" for NORMAL
}

// GroupSpec is one subscription group to create or update.
type GroupSpec struct {
	Name    string
	Orderly bool
}

// AdminClient creates and updates topics and subscription groups on a broker
// cluster. It is safe for concurrent use.
type AdminClient struct {
	namesrv string
	opaque  atomic.Int32
}

func NewAdminClient(namesrv string) *AdminClient {
	return &AdminClient{namesrv: namesrv}
}

// EnsureTopicsAndGroups waits for a master broker of cluster to register with
// the name server, then creates/updates every topic and group on each master.
func (c *AdminClient) EnsureTopicsAndGroups(ctx context.Context, cluster string, queues int, topics []TopicSpec, groups []GroupSpec) error {
	masters, err := c.waitForMasters(ctx, cluster)
	if err != nil {
		return err
	}
	topicsBody := struct {
		TopicConfigList []topicConfig `json:"topicConfigList"`
	}{TopicConfigList: make([]topicConfig, 0, len(topics))}
	for _, spec := range topics {
		config := topicConfig{
			Attributes:      map[string]string{},
			Perm:            6,
			ReadQueueNums:   queues,
			TopicFilterType: "SINGLE_TAG",
			TopicName:       spec.Name,
			WriteQueueNums:  queues,
		}
		if spec.MessageType != "" {
			// The broker only accepts attribute addition on create, spelled
			// with a leading "+" the broker strips before persisting.
			config.Attributes["+message.type"] = spec.MessageType
		}
		topicsBody.TopicConfigList = append(topicsBody.TopicConfigList, config)
	}
	groupsBody := struct {
		GroupConfigList []subscriptionGroupConfig `json:"groupConfigList"`
	}{GroupConfigList: make([]subscriptionGroupConfig, 0, len(groups))}
	for _, spec := range groups {
		groupsBody.GroupConfigList = append(groupsBody.GroupConfigList, subscriptionGroupConfig{
			Attributes:                     map[string]string{},
			ConsumeEnable:                  true,
			ConsumeMessageOrderly:          spec.Orderly,
			ConsumeTimeoutMinute:           15,
			GroupName:                      spec.Name,
			GroupRetryPolicy:               map[string]string{"type": "CUSTOMIZED"},
			NotifyConsumerIDsChangedEnable: true,
			RetryMaxTimes:                  16,
			RetryQueueNums:                 1,
			WhichBrokerWhenConsumeSlowly:   1,
		})
	}
	for _, addr := range masters {
		if len(topics) > 0 {
			if _, err := c.rpc(ctx, addr, opUpdateAndCreateTopicList, topicsBody); err != nil {
				return fmt.Errorf("ensure topics on %s: %w", addr, err)
			}
		}
		if len(groups) > 0 {
			if _, err := c.rpc(ctx, addr, opUpdateAndCreateSubscriptionList, groupsBody); err != nil {
				return fmt.Errorf("ensure subscription groups on %s: %w", addr, err)
			}
		}
	}
	return nil
}

// errBadResponse marks a non-transient protocol failure, so the wait loop does
// not keep polling for a broker that will never answer differently.
var errBadResponse = errors.New("bad response")

// waitForMasters polls until at least one master broker in cluster is visible.
func (c *AdminClient) waitForMasters(ctx context.Context, cluster string) ([]string, error) {
	var lastErr error
	for attempt := 1; attempt <= waitAttempts; attempt++ {
		masters, err := c.masters(ctx, cluster)
		if err == nil && len(masters) > 0 {
			return masters, nil
		}
		if err == nil {
			err = fmt.Errorf("no master broker registered in cluster %q", cluster)
		}
		if errors.Is(err, errBadResponse) {
			return nil, err
		}
		lastErr = err
		if attempt == waitAttempts {
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(waitInterval):
		}
	}
	return nil, fmt.Errorf("rocketmq broker did not come up in time: %w", lastErr)
}

// fastjson encodes long-keyed maps without quoting the key, e.g.
// "brokerAddrs":{0:"host:10911"}, which is not valid JSON.
var numericMapKey = regexp.MustCompile(`([{,]\s*)(\d+)(\s*:)`)

func normalizeNumericKeys(data []byte) []byte {
	return numericMapKey.ReplaceAll(data, []byte(`$1"$2"$3`))
}

func (c *AdminClient) masters(ctx context.Context, cluster string) ([]string, error) {
	body, err := c.rpc(ctx, c.namesrv, opGetBrokerClusterInfo, nil)
	if err != nil {
		return nil, err
	}
	var info struct {
		BrokerAddrTable map[string]struct {
			Cluster     string            `json:"cluster"`
			BrokerAddrs map[string]string `json:"brokerAddrs"`
		} `json:"brokerAddrTable"`
	}
	if err := json.Unmarshal(normalizeNumericKeys(body), &info); err != nil {
		return nil, fmt.Errorf("%w: decode broker cluster info: %w", errBadResponse, err)
	}
	var masters []string
	for _, broker := range info.BrokerAddrTable {
		if broker.Cluster != cluster {
			continue
		}
		if addr := broker.BrokerAddrs["0"]; addr != "" {
			masters = append(masters, addr)
		}
	}
	sort.Strings(masters)
	return masters, nil
}

type remotingCommand struct {
	Code      int16             `json:"code"`
	Language  string            `json:"language,omitempty"`
	Version   int16             `json:"version"`
	Opaque    int32             `json:"opaque"`
	Flag      int32             `json:"flag"`
	Remark    string            `json:"remark,omitempty"`
	ExtFields map[string]string `json:"extFields,omitempty"`
}

type topicConfig struct {
	Attributes      map[string]string `json:"attributes"`
	Order           bool              `json:"order"`
	Perm            int               `json:"perm"`
	ReadQueueNums   int               `json:"readQueueNums"`
	TopicFilterType string            `json:"topicFilterType"`
	TopicName       string            `json:"topicName"`
	TopicSysFlag    int               `json:"topicSysFlag"`
	WriteQueueNums  int               `json:"writeQueueNums"`
}

type subscriptionGroupConfig struct {
	Attributes                     map[string]string `json:"attributes"`
	BrokerID                       int64             `json:"brokerId"`
	ConsumeBroadcastEnable         bool              `json:"consumeBroadcastEnable"`
	ConsumeEnable                  bool              `json:"consumeEnable"`
	ConsumeFromMinEnable           bool              `json:"consumeFromMinEnable"`
	ConsumeMessageOrderly          bool              `json:"consumeMessageOrderly"`
	ConsumeTimeoutMinute           int               `json:"consumeTimeoutMinute"`
	GroupName                      string            `json:"groupName"`
	GroupRetryPolicy               map[string]string `json:"groupRetryPolicy"`
	GroupSysFlag                   int               `json:"groupSysFlag"`
	NotifyConsumerIDsChangedEnable bool              `json:"notifyConsumerIdsChangedEnable"`
	RetryMaxTimes                  int               `json:"retryMaxTimes"`
	RetryQueueNums                 int               `json:"retryQueueNums"`
	WhichBrokerWhenConsumeSlowly   int64             `json:"whichBrokerWhenConsumeSlowly"`
}

// rpc sends one remoting request over a fresh connection and returns the
// response body, failing on any non-zero response code.
func (c *AdminClient) rpc(ctx context.Context, addr string, code int16, body any) ([]byte, error) {
	var payload []byte
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encode request body: %w", err)
		}
		payload = encoded
	}
	header, err := json.Marshal(remotingCommand{
		Code:     code,
		Language: "GO",
		Version:  remotingVersion,
		Opaque:   c.opaque.Add(1),
	})
	if err != nil {
		return nil, fmt.Errorf("encode request header: %w", err)
	}

	// Frame: 4-byte total length | 4-byte (codec<<24 | header length) | header | body.
	frameLen := 4 + len(header) + len(payload)
	if frameLen > math.MaxUint32 || len(header) > math.MaxUint32 {
		return nil, fmt.Errorf("rocketmq frame too large: header=%d payload=%d", len(header), len(payload))
	}
	frame := make([]byte, 8+len(header)+len(payload))
	binary.BigEndian.PutUint32(frame[0:4], uint32(frameLen))    //nolint:gosec // bounded above.
	binary.BigEndian.PutUint32(frame[4:8], uint32(len(header))) //nolint:gosec // bounded above. top byte 0 = JSON codec
	copy(frame[8:], header)
	copy(frame[8+len(header):], payload)

	ctx, cancel := context.WithTimeout(ctx, remotingTimeout)
	defer cancel()
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			return nil, err
		}
	}
	if _, err := conn.Write(frame); err != nil {
		return nil, err
	}

	var total int32
	if err := binary.Read(conn, binary.BigEndian, &total); err != nil {
		return nil, err
	}
	if total < 4 || total > 64<<20 {
		return nil, fmt.Errorf("invalid response frame length %d", total)
	}
	resp := make([]byte, total)
	if _, err := io.ReadFull(conn, resp); err != nil {
		return nil, err
	}
	headerLen := int(binary.BigEndian.Uint32(resp[:4]) & 0xFFFFFF)
	if headerLen > len(resp)-4 {
		return nil, fmt.Errorf("invalid response header length %d", headerLen)
	}
	var decoded remotingCommand
	if err := json.Unmarshal(resp[4:4+headerLen], &decoded); err != nil {
		return nil, fmt.Errorf("decode response header: %w", err)
	}
	if decoded.Code != 0 {
		return nil, fmt.Errorf("rocketmq code %d: %s", decoded.Code, decoded.Remark)
	}
	return resp[4+headerLen:], nil
}

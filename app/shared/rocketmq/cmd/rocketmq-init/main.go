// Command rocketmq-init creates the AIM topics, their message types and the
// producer/consumer groups. Safe to re-run: updates existing configs in place.
//
// Message types matter:
//
//	FIFO        - ordered delivery per message group (chat delivery, read receipts)
//	TRANSACTION - half message + local transaction + check-back (outbox replacement)
//	NORMAL      - fire-and-forget notifications
package main

import (
	"context"
	"os"
	"strconv"

	"github.com/hellopoisonx/aim/app/shared/rocketmq"

	"github.com/zeromicro/go-zero/core/logc"
)

const (
	messageTypeFIFO        = "FIFO"
	messageTypeTransaction = "TRANSACTION"
)

var (
	topics = []rocketmq.TopicSpec{
		// Ordered topics: chat delivery, gateway push and read receipts.
		{Name: "aim-message-transfer", MessageType: messageTypeFIFO},
		// Gateway 推送：core 按目标节点打包并带 node id tag 发布；每个网关节点用独立消费组
		// （aim-gateway-push-<node id>）并按自己的 tag 过滤，broker 只投递目标节点。
		{Name: "aim-gateway-push", MessageType: messageTypeFIFO},
		{Name: "aim-read-receipt-events", MessageType: messageTypeFIFO},

		// Transactional topics: events published with a local transaction.
		{Name: "aim-user-events", MessageType: messageTypeTransaction},
		{Name: "aim-conversation-events", MessageType: messageTypeTransaction},
		{Name: "aim-attachment-uploaded", MessageType: messageTypeTransaction},
		{Name: "aim-search-source-events", MessageType: messageTypeTransaction},

		// Normal topics.
		{Name: "aim-presence-events"},
		{Name: "aim-typing-events"},
		{Name: "aim-friend-application-events"},
		{Name: "aim-attachment-parsed", MessageType: messageTypeTransaction},
		// 时间线事件：logic 归档群消息后发布，core 对成员数 >= GroupFanoutThreshold 的群推游标。
		// 每条事件自带已归档的 seq，消费者不需要保序，用 NORMAL 类型。
		{Name: "aim-timeline-events"},
		// 离线推送：core 对无在线连接的成员发布，不走 WS 链路。
		{Name: "aim-offline-push"},
		// 死信队列：消费者放弃的消息（如投递失败的群系统消息）原样搬到这里供排查/重放。
		// NORMAL 类型，绝不进入源 topic 的 FIFO 消息组。暂无消费者。
		{Name: "aim-dead-letter"},
	}

	consumerGroups = []string{
		"aim-core-delivery",
		"aim-core-presence",
		"aim-core-typing",
		"aim-core-read-receipt",
		"aim-core-conversation-events",
		"aim-core-attachment-parsed",
		"aim-core-friend-application",
		"aim-core-timeline",
		"aim-logic-archive",
		"aim-logic-system-message",
		"aim-logic-user-created",
		"aim-logic-bot-webhook",
		"aim-openapi-message-transfer",
		"aim-openapi-conversation-events",
		"aim-data-parsing-uploaded",
		"aim-search-message-transfer",
		"aim-search-system-messages",
		"aim-search-user-events",
		"aim-search-friend-applications",
		"aim-search-source-events",
	}

	// Groups that consume FIFO topics must consume in order.
	orderedGroups = map[string]bool{
		"aim-core-delivery":            true,
		"aim-core-read-receipt":        true,
		"aim-logic-archive":            true,
		"aim-logic-bot-webhook":        true,
		"aim-openapi-message-transfer": true,
		"aim-search-message-transfer":  true,
	}

	producerGroups = []string{
		"aim-gateway-producer",
		"aim-core-push",
		"aim-logic-producer",
		"aim-logic-transfer",
		"aim-logic-timeline",
		"aim-auth-producer",
		"aim-attachment-producer",
		"aim-data-parsing-producer",
	}
)

func main() {
	ctx := context.Background()
	namesrv := envOr("ROCKETMQ_NAMESRV", "rocketmq-namesrv:9876")
	cluster := envOr("ROCKETMQ_CLUSTER", "DefaultCluster")
	queues := 4
	if raw := envOr("ROCKETMQ_QUEUES", ""); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil {
			logc.Errorf(ctx, "invalid ROCKETMQ_QUEUES=%q: %v", raw, err)
			os.Exit(1)
		}
		queues = parsed
	}

	groups := make([]rocketmq.GroupSpec, 0, len(consumerGroups)+len(producerGroups))
	for _, name := range consumerGroups {
		groups = append(groups, rocketmq.GroupSpec{Name: name, Orderly: orderedGroups[name]})
	}
	for _, name := range producerGroups {
		groups = append(groups, rocketmq.GroupSpec{Name: name})
	}

	if err := rocketmq.NewAdminClient(namesrv).EnsureTopicsAndGroups(ctx, cluster, queues, topics, groups); err != nil {
		logc.Errorf(ctx, "init rocketmq topics/groups failed: %v", err)
		os.Exit(1)
	}
	logc.Infof(ctx, "rocketmq topics and groups are ready: topics=%d groups=%d", len(topics), len(groups))
}

func envOr(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

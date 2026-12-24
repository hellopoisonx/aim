// Code scaffolded by goctl. Safe to edit.
package config

import (
	"strconv"
	"strings"

	"github.com/hellopoisonx/aim/app/shared/rocketmq"
	"github.com/zeromicro/go-zero/rest"
	"github.com/zeromicro/go-zero/zrpc"
)

//lint:file-ignore SA5008 go-zero conf uses json tag options for defaults.

type Config struct {
	rest.RestConf
	Postgres PostgresConf       `json:",optional"`
	Redis    RedisConf          `json:",optional"`
	Auth     AuthConf           `json:",optional"`
	LogicRpc zrpc.RpcClientConf `json:",optional"`
	// AttachmentRpc authorizes direct attachment downloads for external apps.
	AttachmentRpc zrpc.RpcClientConf `json:",optional"`
	// MachineID must be unique among all openapi instances; env
	// AIM_OPENAPI_MACHINE_ID overrides the YAML value at startup.
	MachineID int64 `json:",default=7"`

	MessageTransferConsumerConf    rocketmq.ConsumerConf `json:",optional"`
	ConversationEventsConsumerConf rocketmq.ConsumerConf `json:",optional"`
	Webhook                        WebhookConf           `json:",optional"`
	Reconcile                      ReconcileConf         `json:",optional"`

	UserRateLimitQuota    RateLimitQuotaConf `json:",optional"`
	OpenAPIRateLimitQuota RateLimitQuotaConf `json:",optional"`
}

type PostgresConf struct {
	DataSource string `json:",optional"`
}

type RedisConf struct {
	Addr     string `json:",default=127.0.0.1:6379"`
	Password string `json:",optional"`
	DB       int    `json:",default=0"`
}

type AuthConf struct {
	AccessSecret string `json:",optional"`
}

type RateLimitQuotaConf struct {
	WindowSeconds int   `json:",default=60"`
	MaxRequests   int64 `json:",default=100"`
}

type WebhookConf struct {
	// Disabled stops the delivery worker; events still persist as deliveries.
	Disabled       bool  `json:",default=false"`
	PollIntervalMs int   `json:",default=1000"`
	BatchSize      int   `json:",default=20"`
	LockSeconds    int   `json:",default=30"`
	TimeoutMs      int   `json:",default=5000"`
	MaxAttempts    int32 `json:",default=8"`
	BaseBackoffMs  int   `json:",default=1000"`
	MaxBackoffMs   int   `json:",default=300000"`
}

type ReconcileConf struct {
	Enabled         bool `json:",default=true"`
	IntervalSeconds int  `json:",default=30"`
	BatchSize       int  `json:",default=100"`
}

// ApplyEnv resolves instance identity from deployment environment.
func (c *Config) ApplyEnv(getenv func(string) string) {
	if getenv == nil {
		return
	}
	if raw := strings.TrimSpace(getenv("AIM_OPENAPI_MACHINE_ID")); raw != "" {
		if id, err := strconv.ParseInt(raw, 10, 64); err == nil {
			c.MachineID = id
		}
	}
}

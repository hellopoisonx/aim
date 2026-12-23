package config

import (
	"github.com/zeromicro/go-zero/zrpc"
)

//lint:file-ignore SA5008 go-zero conf uses json tag options for defaults.

type Config struct {
	zrpc.RpcServerConf
	Postgres  PostgresConf       `json:",optional"`
	LogicRpc  zrpc.RpcClientConf `json:",optional"`
	MachineID int64              `json:",default=3"`
	LiveKit   LiveKitConf        `json:",optional"`
	Reconcile ReconcileConf      `json:",optional"`
}

type PostgresConf struct {
	DataSource string `json:",optional"`
}

type LiveKitConf struct {
	// InternalURL is the cluster-internal LiveKit Twirp endpoint.
	InternalURL string `json:",default=http://livekit:7880"`
	// PublicWSURL is returned to clients (wss:// in production).
	PublicWSURL string `json:",default=ws://127.0.0.1:7880"`
	APIKey      string `json:",optional"`
	APISecret   string `json:",optional"`

	TokenTTLSeconds         int `json:",default=300"`
	EmptyTimeoutSeconds     int `json:",default=300"`
	DepartureTimeoutSeconds int `json:",default=20"`
	MaxParticipants         int `json:",default=50"`
	RequestTimeoutMs        int `json:",default=3000"`
}

type ReconcileConf struct {
	Enabled                bool `json:",default=true"`
	IntervalSeconds        int  `json:",default=30"`
	StartingTimeoutSeconds int  `json:",default=30"`
	JoiningTimeoutSeconds  int  `json:",default=120"`
}

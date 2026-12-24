package config

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zeromicro/go-zero/core/conf"
)

func TestOpenAPIYAMLAndEnv(t *testing.T) {
	var c Config
	require.NoError(t, conf.Load("../../etc/openapi.yaml", &c))
	require.Equal(t, "openapi-api", c.Name)
	require.Equal(t, 8890, c.Port)
	require.Equal(t, "aim-openapi-message-transfer", c.MessageTransferConsumerConf.Group)
	require.Equal(t, "aim-message-transfer", c.MessageTransferConsumerConf.Topic)
	require.Equal(t, "aim-openapi-conversation-events", c.ConversationEventsConsumerConf.Group)
	require.NotEqual(t, c.MessageTransferConsumerConf.Group, c.ConversationEventsConsumerConf.Group)

	c.ApplyEnv(func(key string) string {
		if key == "AIM_OPENAPI_MACHINE_ID" {
			return "321"
		}
		return ""
	})
	require.Equal(t, int64(321), c.MachineID)
}

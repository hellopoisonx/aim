package service

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/authz"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/config"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/types"
	"github.com/hellopoisonx/aim/app/openapi/api/model/dao"
	"github.com/hellopoisonx/aim/app/openapi/api/model/orm"
	"github.com/hellopoisonx/aim/app/shared/events"
	"github.com/stretchr/testify/require"
)

func TestNormalizeWebhookConditions(t *testing.T) {
	in := types.WebhookConditions{
		ConversationIds: []string{" 42 ", "42", "7"},
		MessageTypes:    []string{"text", " text ", "image"},
		Keywords:        []string{"Order", "order", " 告警 "},
		MentionMe:       true,
	}
	out, err := normalizeWebhookConditions(in)
	require.NoError(t, err)
	require.Equal(t, []string{"42", "7"}, out.ConversationIds)
	require.Equal(t, []string{"text", "image"}, out.MessageTypes)
	require.Equal(t, []string{"Order", "告警"}, out.Keywords)
	require.True(t, out.MentionMe)

	for _, invalid := range []types.WebhookConditions{
		{ConversationIds: []string{"abc"}},
		{ConversationIds: []string{"0"}},
		{MessageTypes: []string{" "}},
		{Keywords: []string{""}},
	} {
		_, err := normalizeWebhookConditions(invalid)
		require.Error(t, err)
	}
}

func TestWebhookConditionsMatch(t *testing.T) {
	target := dao.WebhookTarget{ShadowUserID: 101}
	event := events.TransferEvent{
		ConversationID: 77, MessageType: "text", Content: "New ORDER arrived", Mentions: []string{"999", "101"},
	}
	conditions := func(c types.WebhookConditions) dao.WebhookTarget {
		raw, err := json.Marshal(c)
		require.NoError(t, err)
		target.Conditions = raw
		return target
	}

	require.True(t, webhookConditionsMatch(dao.WebhookTarget{}, event))
	require.True(t, webhookConditionsMatch(conditions(types.WebhookConditions{}), event))
	require.True(t, webhookConditionsMatch(conditions(types.WebhookConditions{
		ConversationIds: []string{"77"}, MessageTypes: []string{"text"}, Keywords: []string{"order"}, MentionMe: true,
	}), event))
	require.False(t, webhookConditionsMatch(conditions(types.WebhookConditions{ConversationIds: []string{"78"}}), event))
	require.False(t, webhookConditionsMatch(conditions(types.WebhookConditions{MessageTypes: []string{"image"}}), event))
	require.False(t, webhookConditionsMatch(conditions(types.WebhookConditions{Keywords: []string{"refund"}}), event))
	require.False(t, webhookConditionsMatch(conditions(types.WebhookConditions{MentionMe: true}), events.TransferEvent{
		ConversationID: 77, MessageType: "text", Content: "ORDER", Mentions: []string{"999"},
	}))
	require.False(t, webhookConditionsMatch(dao.WebhookTarget{Conditions: []byte("not-json")}, event))
}

func TestHandleTransferEventAppliesConditionsPerTarget(t *testing.T) {
	st := newFakeDeliveryStore()
	now := time.UnixMilli(1_700_000_000_000)
	for id := int64(1); id <= 3; id++ {
		st.apps[id] = orm.OpenAPIApp{AppID: id, OwnerUserID: id * 10, Kind: orm.KindService, Status: orm.AppStatusActive, ShadowUserID: 100 + id}
		st.policies[id] = encodePolicy(authz.DefaultPolicies(id, id*10, orm.KindService))
	}
	conditions := func(c types.WebhookConditions) []byte {
		raw, err := json.Marshal(c)
		require.NoError(t, err)
		return raw
	}
	st.targets = []dao.WebhookTarget{
		{AppID: 1, ShadowUserID: 101, URL: "https://one.example/hook", SecretHash: "h1", Events: []byte(`["message.created"]`),
			Conditions: conditions(types.WebhookConditions{Keywords: []string{"order"}}), InstalledAt: now.Add(-time.Hour)},
		{AppID: 2, ShadowUserID: 102, URL: "https://two.example/hook", SecretHash: "h2", Events: []byte(`["message.created"]`),
			Conditions: conditions(types.WebhookConditions{MessageTypes: []string{"image"}}), InstalledAt: now.Add(-time.Hour)},
		{AppID: 3, ShadowUserID: 101, URL: "https://three.example/hook", SecretHash: "h3", Events: []byte(`["message.created"]`),
			Conditions: conditions(types.WebhookConditions{MentionMe: true}), InstalledAt: now.Add(-time.Hour)},
	}
	svc := NewDeliveryService(st, authz.NewEngine(st, nil), config.WebhookConf{})
	svc.SetClock(func() time.Time { return now })
	ev := events.TransferEvent{
		MessageID: 88, ConversationID: 77, SenderID: 999, MessageType: "text", Content: "ORDER ready",
		Mentions: []string{strconv.FormatInt(101, 10)}, Timestamp: now.UnixMilli(),
	}
	body, _ := json.Marshal(ev)
	require.NoError(t, svc.HandleTransferEvent(context.Background(), "77", string(body)))
	require.Len(t, st.deliveries, 2)
	require.Equal(t, int64(1), st.deliveries[0].AppID)
	require.Equal(t, int64(3), st.deliveries[1].AppID)
}

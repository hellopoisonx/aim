package rtc

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zeromicro/go-zero/rest/pathvar"
	"google.golang.org/grpc"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/authctx"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/httperr"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/svc"
	rtcservice "github.com/hellopoisonx/aim/app/rtc/rpc/client/rtcservice"
)

type webhookFakeRtcClient struct {
	hookReq  *rtcservice.HandleWebhookReq
	leaveReq *rtcservice.LeaveCallReq
	calls    int
}

func (f *webhookFakeRtcClient) StartCall(context.Context, *rtcservice.StartCallReq, ...grpc.CallOption) (*rtcservice.CallResp, error) {
	return nil, nil
}
func (f *webhookFakeRtcClient) GetCurrentCall(context.Context, *rtcservice.GetCurrentCallReq, ...grpc.CallOption) (*rtcservice.CallResp, error) {
	return nil, nil
}
func (f *webhookFakeRtcClient) JoinCall(context.Context, *rtcservice.JoinCallReq, ...grpc.CallOption) (*rtcservice.JoinCallResp, error) {
	return nil, nil
}
func (f *webhookFakeRtcClient) LeaveCall(_ context.Context, in *rtcservice.LeaveCallReq, _ ...grpc.CallOption) (*rtcservice.LeaveCallResp, error) {
	f.leaveReq = in
	return &rtcservice.LeaveCallResp{CallId: in.GetCallId(), ParticipantId: in.GetParticipantId(), LeftAt: 1700000000000}, nil
}
func (f *webhookFakeRtcClient) EndCall(context.Context, *rtcservice.EndCallReq, ...grpc.CallOption) (*rtcservice.EndCallResp, error) {
	return nil, nil
}
func (f *webhookFakeRtcClient) HandleWebhook(_ context.Context, in *rtcservice.HandleWebhookReq, _ ...grpc.CallOption) (*rtcservice.HandleWebhookResp, error) {
	f.calls++
	f.hookReq = in
	return &rtcservice.HandleWebhookResp{EventId: "evt-1", EventType: "room_started"}, nil
}

func TestHandleRTCWebhookHandlerPreservesRawBody(t *testing.T) {
	httperr.Register()
	fake := &webhookFakeRtcClient{}
	handler := HandleRTCWebhookHandler(&svc.ServiceContext{RtcClient: fake})
	raw := []byte("{\n  \"event\": \"room_started\" \n}\t")
	req := httptest.NewRequest(http.MethodPost, "/api/rtc/webhooks/livekit", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/webhook+json")
	req.Header.Set("Authorization", "signed-jwt")
	rec := httptest.NewRecorder()

	handler(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, raw, fake.hookReq.GetRawBody())
	require.Equal(t, "signed-jwt", fake.hookReq.GetAuthorization())
	var envelope struct {
		Code int `json:"code"`
		Body struct {
			Received bool `json:"received"`
		} `json:"body"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &envelope))
	require.Equal(t, 0, envelope.Code)
	require.True(t, envelope.Body.Received)
}

func TestHandleRTCWebhookHandlerRejectsOversizedBody(t *testing.T) {
	httperr.Register()
	fake := &webhookFakeRtcClient{}
	handler := HandleRTCWebhookHandler(&svc.ServiceContext{RtcClient: fake})
	body := bytes.Repeat([]byte("a"), maxWebhookBodyBytes+1)
	req := httptest.NewRequest(http.MethodPost, "/api/rtc/webhooks/livekit", bytes.NewReader(body))
	req.Header.Set("Authorization", "signed-jwt")
	rec := httptest.NewRecorder()

	handler(rec, req)

	require.Equal(t, http.StatusUnauthorized, rec.Code)
	require.Zero(t, fake.calls)
	var envelope struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &envelope))
	require.Equal(t, 40130, envelope.Code)
}

func TestLeaveCallHandlerParsesPathAndJSONBody(t *testing.T) {
	httperr.Register()
	fake := &webhookFakeRtcClient{}
	handler := LeaveCallHandler(&svc.ServiceContext{RtcClient: fake})
	req := httptest.NewRequest(http.MethodPost, "/api/rtc/calls/100/leave", bytes.NewReader([]byte(`{"participant_id":501}`)))
	req.Header.Set("Content-Type", "application/json")
	req = pathvar.WithVars(req, map[string]string{"id": "100"})
	req = req.WithContext(authctx.WithIdentity(req.Context(), authctx.Identity{UserID: 42, DeviceID: "device-1"}))
	rec := httptest.NewRecorder()

	handler(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, int64(100), fake.leaveReq.GetCallId())
	require.Equal(t, int64(42), fake.leaveReq.GetUserId())
	require.Equal(t, int64(501), fake.leaveReq.GetParticipantId())
}

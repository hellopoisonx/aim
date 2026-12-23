package rtc

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/authctx"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/svc"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/types"
	rtcservice "github.com/hellopoisonx/aim/app/rtc/rpc/client/rtcservice"
	rtcpb "github.com/hellopoisonx/aim/app/rtc/rpc/pb"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

type fakeRtcClient struct {
	startReq *rtcservice.StartCallReq
	getReq   *rtcservice.GetCurrentCallReq
	joinReq  *rtcservice.JoinCallReq
	leaveReq *rtcservice.LeaveCallReq
	endReq   *rtcservice.EndCallReq
	hookReq  *rtcservice.HandleWebhookReq

	callResp  *rtcservice.CallResp
	joinResp  *rtcservice.JoinCallResp
	leaveResp *rtcservice.LeaveCallResp
	endResp   *rtcservice.EndCallResp
	hookResp  *rtcservice.HandleWebhookResp
	err       error
	hookErr   error
}

func (f *fakeRtcClient) StartCall(_ context.Context, in *rtcservice.StartCallReq, _ ...grpc.CallOption) (*rtcservice.CallResp, error) {
	f.startReq = in
	if f.err != nil {
		return nil, f.err
	}
	if f.callResp == nil {
		return &rtcservice.CallResp{}, nil
	}
	return f.callResp, nil
}

func (f *fakeRtcClient) GetCurrentCall(_ context.Context, in *rtcservice.GetCurrentCallReq, _ ...grpc.CallOption) (*rtcservice.CallResp, error) {
	f.getReq = in
	if f.err != nil {
		return nil, f.err
	}
	if f.callResp == nil {
		return &rtcservice.CallResp{}, nil
	}
	return f.callResp, nil
}

func (f *fakeRtcClient) JoinCall(_ context.Context, in *rtcservice.JoinCallReq, _ ...grpc.CallOption) (*rtcservice.JoinCallResp, error) {
	f.joinReq = in
	if f.err != nil {
		return nil, f.err
	}
	if f.joinResp == nil {
		return &rtcservice.JoinCallResp{}, nil
	}
	return f.joinResp, nil
}

func (f *fakeRtcClient) LeaveCall(_ context.Context, in *rtcservice.LeaveCallReq, _ ...grpc.CallOption) (*rtcservice.LeaveCallResp, error) {
	f.leaveReq = in
	if f.err != nil {
		return nil, f.err
	}
	if f.leaveResp == nil {
		return &rtcservice.LeaveCallResp{}, nil
	}
	return f.leaveResp, nil
}

func (f *fakeRtcClient) EndCall(_ context.Context, in *rtcservice.EndCallReq, _ ...grpc.CallOption) (*rtcservice.EndCallResp, error) {
	f.endReq = in
	if f.err != nil {
		return nil, f.err
	}
	if f.endResp == nil {
		return &rtcservice.EndCallResp{}, nil
	}
	return f.endResp, nil
}

func (f *fakeRtcClient) HandleWebhook(_ context.Context, in *rtcservice.HandleWebhookReq, _ ...grpc.CallOption) (*rtcservice.HandleWebhookResp, error) {
	f.hookReq = in
	if f.hookErr != nil {
		return nil, f.hookErr
	}
	if f.hookResp == nil {
		return &rtcservice.HandleWebhookResp{}, nil
	}
	return f.hookResp, nil
}

func requireLogicCode(t *testing.T, err error, code int) {
	t.Helper()
	require.Error(t, err)
	var ce *errorx.CodeError
	require.True(t, errors.As(err, &ce), "expected *errorx.CodeError, got %T", err)
	require.Equal(t, code, ce.Code)
}

func TestRtcLogicRequiresAuth(t *testing.T) {
	fake := &fakeRtcClient{}
	svcCtx := &svc.ServiceContext{RtcClient: fake}
	ctx := context.Background()

	_, err := NewStartCallLogic(ctx, svcCtx).StartCall(&types.StartCallRequest{ConversationId: 1})
	requireLogicCode(t, err, errorx.CodeAuth)
	_, err = NewGetCurrentCallLogic(ctx, svcCtx).GetCurrentCall(&types.GetCurrentCallRequest{ConversationId: 1})
	requireLogicCode(t, err, errorx.CodeAuth)
	_, err = NewJoinCallLogic(ctx, svcCtx).JoinCall(&types.JoinCallRequest{CallId: 1})
	requireLogicCode(t, err, errorx.CodeAuth)
	_, err = NewLeaveCallLogic(ctx, svcCtx).LeaveCall(&types.LeaveCallRequest{CallId: 1, ParticipantId: 2})
	requireLogicCode(t, err, errorx.CodeAuth)
	_, err = NewEndCallLogic(ctx, svcCtx).EndCall(&types.EndCallRequest{CallId: 1})
	requireLogicCode(t, err, errorx.CodeAuth)
	require.Nil(t, fake.startReq)
	require.Nil(t, fake.getReq)
	require.Nil(t, fake.joinReq)
	require.Nil(t, fake.leaveReq)
	require.Nil(t, fake.endReq)
}

func TestRtcLogicMapsIdentityAndResponses(t *testing.T) {
	fake := &fakeRtcClient{
		callResp: &rtcservice.CallResp{Call: &rtcpb.RtcCall{
			Id: 100, ConversationId: 7, RoomName: "aim-call-100", CreatedBy: 42,
			Status: "active", CreatedAt: 1700000000000, StartedAt: 1700000001000,
			EndedAt: 0, EndedReason: "", MaxParticipants: 50,
			Participants: []*rtcpb.RtcParticipant{{
				Id: 501, UserId: 42, Status: "joined", JoinedAt: 1700000002000,
			}},
		}},
		joinResp:  &rtcservice.JoinCallResp{CallId: 100, ParticipantId: 501, LivekitUrl: "ws://livekit:7880", RoomName: "aim-call-100", Token: "jwt-token", ExpiresAt: 1700000300000},
		leaveResp: &rtcservice.LeaveCallResp{CallId: 100, ParticipantId: 501, LeftAt: 1700000100000},
		endResp:   &rtcservice.EndCallResp{CallId: 100, Status: "ended", EndedAt: 1700000200000, EndedReason: "creator_ended"},
	}
	svcCtx := &svc.ServiceContext{RtcClient: fake}
	ctx := authctx.WithIdentity(context.Background(), authctx.Identity{UserID: 42, DeviceID: "device-1"})

	startResp, err := NewStartCallLogic(ctx, svcCtx).StartCall(&types.StartCallRequest{ConversationId: 7})
	require.NoError(t, err)
	require.Equal(t, int64(7), fake.startReq.GetConversationId())
	require.Equal(t, int64(42), fake.startReq.GetUserId())
	require.Equal(t, int64(100), startResp.Call.CallId)
	require.Equal(t, int64(501), startResp.Call.Participants[0].ParticipantId)
	require.Equal(t, int64(1700000002000), startResp.Call.Participants[0].JoinedAt)

	_, err = NewGetCurrentCallLogic(ctx, svcCtx).GetCurrentCall(&types.GetCurrentCallRequest{ConversationId: 7})
	require.NoError(t, err)
	require.Equal(t, int64(7), fake.getReq.GetConversationId())
	require.Equal(t, int64(42), fake.getReq.GetUserId())

	joinResp, err := NewJoinCallLogic(ctx, svcCtx).JoinCall(&types.JoinCallRequest{CallId: 100})
	require.NoError(t, err)
	require.Equal(t, int64(100), fake.joinReq.GetCallId())
	require.Equal(t, int64(42), fake.joinReq.GetUserId())
	require.Equal(t, "device-1", fake.joinReq.GetDeviceId())
	require.Equal(t, "jwt-token", joinResp.Token)
	require.Equal(t, "ws://livekit:7880", joinResp.LivekitUrl)

	leaveResp, err := NewLeaveCallLogic(ctx, svcCtx).LeaveCall(&types.LeaveCallRequest{CallId: 100, ParticipantId: 501})
	require.NoError(t, err)
	require.Equal(t, int64(42), fake.leaveReq.GetUserId())
	require.Equal(t, int64(501), fake.leaveReq.GetParticipantId())
	require.Equal(t, int64(1700000100000), leaveResp.LeftAt)

	endResp, err := NewEndCallLogic(ctx, svcCtx).EndCall(&types.EndCallRequest{CallId: 100})
	require.NoError(t, err)
	require.Equal(t, int64(42), fake.endReq.GetUserId())
	require.Equal(t, "creator_ended", endResp.EndedReason)
}

func TestRtcLogicPreservesBizErrorsAndSanitizesUpstream(t *testing.T) {
	fake := &fakeRtcClient{}
	svcCtx := &svc.ServiceContext{RtcClient: fake}
	ctx := authctx.WithIdentity(context.Background(), authctx.Identity{UserID: 42, DeviceID: "device-1"})

	fake.err = errorx.NewCodeError(errorx.CodeRTCCallAlreadyActive, "call already active").GRPCStatus().Err()
	_, err := NewStartCallLogic(ctx, svcCtx).StartCall(&types.StartCallRequest{ConversationId: 7})
	requireLogicCode(t, err, errorx.CodeRTCCallAlreadyActive)

	fake.err = errorx.NewCodeError(errorx.CodeRTCNotMember, "not a conversation member")
	_, err = NewJoinCallLogic(ctx, svcCtx).JoinCall(&types.JoinCallRequest{CallId: 100})
	requireLogicCode(t, err, errorx.CodeRTCNotMember)

	fake.err = status.Error(codes.Unavailable, "postgres password leaked")
	_, err = NewGetCurrentCallLogic(ctx, svcCtx).GetCurrentCall(&types.GetCurrentCallRequest{ConversationId: 7})
	requireLogicCode(t, err, errorx.CodeInternal)
	var ce *errorx.CodeError
	require.ErrorAs(t, err, &ce)
	require.Equal(t, "internal error", ce.Message)
	require.NotContains(t, ce.Message, "postgres")

	fake.err = nil
	fake.hookErr = errorx.NewCodeError(errorx.CodeRTCWebhookInvalid, "invalid livekit webhook").GRPCStatus().Err()
	_, err = NewHandleRTCWebhookLogic(ctx, svcCtx).HandleRTCWebhook([]byte("body"), "jwt")
	requireLogicCode(t, err, errorx.CodeRTCWebhookInvalid)
}

func TestHandleRTCWebhookLogicForwardsExactRawBody(t *testing.T) {
	fake := &fakeRtcClient{hookResp: &rtcservice.HandleWebhookResp{EventId: "evt-1", EventType: "room_started"}}
	svcCtx := &svc.ServiceContext{RtcClient: fake}
	ctx := context.Background()
	raw := []byte("{\n  \"event\": \"room_started\" \n}\t")
	resp, err := NewHandleRTCWebhookLogic(ctx, svcCtx).HandleRTCWebhook(raw, "signed-jwt")
	require.NoError(t, err)
	require.True(t, resp.Received)
	require.Equal(t, raw, fake.hookReq.GetRawBody())
	require.Equal(t, "signed-jwt", fake.hookReq.GetAuthorization())

	_, err = NewHandleRTCWebhookLogic(ctx, svcCtx).HandleRTCWebhook(nil, "signed-jwt")
	requireLogicCode(t, err, errorx.CodeRTCWebhookInvalid)
	_, err = NewHandleRTCWebhookLogic(ctx, svcCtx).HandleRTCWebhook([]byte("body"), "")
	requireLogicCode(t, err, errorx.CodeRTCWebhookInvalid)
}

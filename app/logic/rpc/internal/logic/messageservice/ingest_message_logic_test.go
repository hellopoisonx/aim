package messageservicelogic

import (
	"context"
	"testing"

	"github.com/hellopoisonx/aim/app/logic/rpc/internal/service"
	"github.com/hellopoisonx/aim/app/logic/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/logic/rpc/pb"
	"github.com/hellopoisonx/aim/app/shared/errorx"

	"github.com/stretchr/testify/require"
)

type fakeIngestor struct {
	got    service.IngestMessageInput
	result service.IngestMessageResult
	err    error
}

func (f *fakeIngestor) IngestMessage(ctx context.Context, in service.IngestMessageInput) (service.IngestMessageResult, error) {
	f.got = in
	return f.result, f.err
}

func TestIngestMessageDelegatesToService(t *testing.T) {
	ingestor := &fakeIngestor{result: service.IngestMessageResult{MessageID: 42, ClientMsgID: "c1", AcceptedAt: 1700000000000}}
	l := NewIngestMessageLogic(context.Background(), &svc.ServiceContext{MessageService: ingestor})

	resp, err := l.IngestMessage(&pb.IngestMessageReq{
		SenderId:       7,
		DeviceId:       "dev-1",
		ConversationId: 9,
		MessageType:    "text",
		Content:        "hello",
		ClientMsgId:    "c1",
		Mentions:       []string{"8"},
	})

	require.NoError(t, err)
	require.Equal(t, int64(42), resp.GetMessageId())
	require.Equal(t, "c1", resp.GetClientMsgId())
	require.Equal(t, int64(1700000000000), resp.GetAcceptedAt())
	require.Equal(t, service.IngestMessageInput{
		SenderID:       7,
		DeviceID:       "dev-1",
		ConversationID: 9,
		MessageType:    "text",
		Content:        "hello",
		ClientMsgID:    "c1",
		Mentions:       []string{"8"},
	}, ingestor.got)
}

func TestIngestMessagePropagatesServiceError(t *testing.T) {
	l := NewIngestMessageLogic(context.Background(), &svc.ServiceContext{
		MessageService: &fakeIngestor{err: errorx.NewCodeError(errorx.CodeForbidden, "denied")},
	})

	_, err := l.IngestMessage(&pb.IngestMessageReq{})
	require.Error(t, err)
}

func TestIngestMessageWithoutServiceIsInternal(t *testing.T) {
	l := NewIngestMessageLogic(context.Background(), &svc.ServiceContext{})

	_, err := l.IngestMessage(&pb.IngestMessageReq{})
	require.Error(t, err)
	require.Equal(t, errorx.CodeInternal, errorx.FromGRPCError(err).Code)
}

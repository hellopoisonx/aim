package searchprojectionservicelogic

import (
	"context"

	"github.com/hellopoisonx/aim/app/logic/rpc/internal/service"
	"github.com/hellopoisonx/aim/app/logic/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/logic/rpc/pb"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

type GetSearchProjectionLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewGetSearchProjectionLogic(ctx context.Context, svcCtx *svc.ServiceContext) *GetSearchProjectionLogic {
	return &GetSearchProjectionLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *GetSearchProjectionLogic) GetSearchProjection(in *pb.GetSearchProjectionReq) (*pb.GetSearchProjectionResp, error) {
	if l.svcCtx.SearchProjectionService == nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "search projection service not configured")
	}
	projection, err := l.svcCtx.SearchProjectionService.Get(l.ctx, in.GetSourceType(), in.GetSourceId())
	if err != nil {
		return nil, err
	}
	return &pb.GetSearchProjectionResp{Projection: searchProjectionToPB(projection)}, nil
}

func searchProjectionToPB(p service.SearchProjection) *pb.SearchProjection {
	return &pb.SearchProjection{
		SourceType:      p.SourceType,
		SourceId:        p.SourceID,
		UserId:          p.UserID,
		FriendId:        p.FriendID,
		ConversationId:  p.ConversationID,
		MessageId:       p.MessageID,
		VisibleUserIds:  p.VisibleUserIDs,
		IsPublic:        p.IsPublic,
		TextFields:      p.TextFields,
		ContentType:     p.ContentType,
		SourceCreatedAt: p.SourceCreatedAt,
		SourceUpdatedAt: p.SourceUpdatedAt,
		LastEventId:     p.LastEventID,
		Deleted:         p.Deleted,
	}
}

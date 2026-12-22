package searchprojectionservicelogic

import (
	"context"

	"github.com/hellopoisonx/aim/app/logic/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/logic/rpc/pb"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

type ListSearchProjectionsLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewListSearchProjectionsLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ListSearchProjectionsLogic {
	return &ListSearchProjectionsLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *ListSearchProjectionsLogic) ListSearchProjections(in *pb.ListSearchProjectionsReq) (*pb.ListSearchProjectionsResp, error) {
	if l.svcCtx.SearchProjectionService == nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "search projection service not configured")
	}
	rows, nextCursor, hasMore, err := l.svcCtx.SearchProjectionService.List(
		l.ctx, in.GetSourceType(), in.GetCursor(), in.GetLimit(),
	)
	if err != nil {
		return nil, err
	}
	projections := make([]*pb.SearchProjection, 0, len(rows))
	for _, row := range rows {
		projections = append(projections, searchProjectionToPB(row))
	}
	return &pb.ListSearchProjectionsResp{
		Projections: projections,
		NextCursor:  nextCursor,
		HasMore:     hasMore,
	}, nil
}

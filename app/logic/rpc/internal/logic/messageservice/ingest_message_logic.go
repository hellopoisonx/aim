package messageservicelogic

import (
	"context"

	"github.com/hellopoisonx/aim/app/logic/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/logic/rpc/pb"

	"github.com/zeromicro/go-zero/core/logx"
)

type IngestMessageLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
	logx.Logger
}

func NewIngestMessageLogic(ctx context.Context, svcCtx *svc.ServiceContext) *IngestMessageLogic {
	return &IngestMessageLogic{
		ctx:    ctx,
		svcCtx: svcCtx,
		Logger: logx.WithContext(ctx),
	}
}

func (l *IngestMessageLogic) IngestMessage(in *pb.IngestMessageReq) (*pb.IngestMessageResp, error) {
	// todo: add your logic here and delete this line

	return &pb.IngestMessageResp{}, nil
}

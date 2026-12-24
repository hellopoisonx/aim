package runtime

import (
	"context"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/svc"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/types"
)

type DownloadAttachmentLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewDownloadAttachmentLogic(ctx context.Context, svcCtx *svc.ServiceContext) *DownloadAttachmentLogic {
	return &DownloadAttachmentLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *DownloadAttachmentLogic) DownloadAttachment(req *types.DownloadAttachmentRequest) (resp *types.DownloadAttachmentResponse, err error) {
	return l.svcCtx.OpenAPI.DownloadAttachment(l.ctx, req.Id)
}

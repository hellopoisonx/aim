package userservicelogic

import (
	"context"

	"github.com/hellopoisonx/aim/app/logic/rpc/internal/pbconv"
	"github.com/hellopoisonx/aim/app/logic/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/logic/rpc/pb"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

type SearchUserInfoByNicknameLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewSearchUserInfoByNicknameLogic(ctx context.Context, svcCtx *svc.ServiceContext) *SearchUserInfoByNicknameLogic {
	return &SearchUserInfoByNicknameLogic{
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// SearchUserInfoByNickname searches user profiles by nickname substring.
func (l *SearchUserInfoByNicknameLogic) SearchUserInfoByNickname(in *pb.SearchUserInfoByNicknameReq) (*pb.SearchUserInfoByNicknameResp, error) {
	if in.GetNickname() == "" {
		return nil, errorx.NewCodeError(errorx.CodeBadInput, "nickname is required")
	}

	limit := in.GetLimit()
	if limit <= 0 {
		limit = 20
	}

	if limit > 100 {
		limit = 100
	}

	userSvc, err := requireUserService(l.svcCtx)
	if err != nil {
		return nil, err
	}

	infos, err := userSvc.SearchUserInfoByNickname(l.ctx, in.GetNickname(), limit)
	if err != nil {
		return nil, err
	}

	users := make([]*pb.UserInfoResponse, 0, len(infos))
	for _, info := range infos {
		users = append(users, pbconv.User(info))
	}

	return &pb.SearchUserInfoByNicknameResp{
		Users: users,
	}, nil
}

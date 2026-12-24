package openapibridgeservicelogic

import (
	"context"
	"errors"
	"testing"

	"github.com/hellopoisonx/aim/app/logic/rpc/internal/service"
	"github.com/hellopoisonx/aim/app/logic/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/logic/rpc/model/orm"
	"github.com/hellopoisonx/aim/app/shared/errorx"
	shareduser "github.com/hellopoisonx/aim/app/shared/user"
	"github.com/stretchr/testify/require"
)

type fakeUserStore struct {
	user orm.UserInfo
	err  error
}

func (f fakeUserStore) CreateUserInfo(context.Context, int64, string, string, string) (orm.UserInfo, error) {
	return orm.UserInfo{}, f.err
}
func (f fakeUserStore) GetUserInfoByID(context.Context, int64) (orm.UserInfo, error) {
	return f.user, f.err
}
func (f fakeUserStore) GetUserInfoByEmail(context.Context, string) (orm.UserInfo, error) {
	return f.user, f.err
}
func (f fakeUserStore) GetUserInfoByNickname(context.Context, string) (orm.UserInfo, error) {
	return f.user, f.err
}
func (f fakeUserStore) UpdateUserInfoProfile(context.Context, int64, string, string) (orm.UserInfo, error) {
	return f.user, f.err
}
func (f fakeUserStore) UpdateUserInfoStatus(context.Context, int64, int16) (orm.UserInfo, error) {
	return f.user, f.err
}
func (f fakeUserStore) SearchUserInfoByNickname(context.Context, string, int32) ([]orm.UserInfo, error) {
	return nil, f.err
}

func bridgeContext(store fakeUserStore) *svc.ServiceContext {
	return &svc.ServiceContext{UserInfoService: service.NewUserInfoService(store)}
}

func TestRequireExternalShadowEnforcesTypeAndStatus(t *testing.T) {
	ctx := context.Background()
	enabled := orm.UserInfo{ID: 7, UserType: shareduser.TypeExternal, Status: shareduser.StatusEnabled, Nickname: "svc"}
	info, err := requireExternalShadow(ctx, bridgeContext(fakeUserStore{user: enabled}), 7, true)
	require.NoError(t, err)
	require.Equal(t, int64(7), info.ID)

	disabled := enabled
	disabled.Status = shareduser.StatusDisabled
	_, err = requireExternalShadow(ctx, bridgeContext(fakeUserStore{user: disabled}), 7, true)
	require.Error(t, err)
	var ce *errorx.CodeError
	require.ErrorAs(t, err, &ce)
	require.Equal(t, errorx.CodeOpenAPIAppDisabled, ce.Code)

	human := enabled
	human.UserType = shareduser.TypeHuman
	_, err = requireExternalShadow(ctx, bridgeContext(fakeUserStore{user: human}), 7, true)
	require.Error(t, err)
	require.ErrorAs(t, err, &ce)
	require.Equal(t, errorx.CodeForbidden, ce.Code)

	_, err = requireExternalShadow(ctx, bridgeContext(fakeUserStore{err: errors.New("not found")}), 7, true)
	require.Error(t, err)
}

func TestRequireConversationMemberFailsClosedWhenServiceMissing(t *testing.T) {
	err := requireConversationMember(context.Background(), &svc.ServiceContext{}, 1, 2)
	require.Error(t, err)
}

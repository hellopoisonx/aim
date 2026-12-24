package svc

import (
	"context"
	"testing"

	"github.com/hellopoisonx/aim/app/auth/rpc/internal/config"
	"github.com/hellopoisonx/aim/app/auth/rpc/internal/service"
	"github.com/hellopoisonx/aim/app/auth/rpc/model/dao"
	"github.com/stretchr/testify/require"
)

type seedFakeUserStore struct {
	created []string
	emails  []string
	hashes  []string
}

func (f *seedFakeUserStore) CreateUser(_ context.Context, email, passwordHash, name string) (service.UserCredential, error) {
	f.created = append(f.created, name)
	f.emails = append(f.emails, email)
	f.hashes = append(f.hashes, passwordHash)
	if name == "test-user-2" {
		return service.UserCredential{}, dao.ErrDuplicateKey
	}
	return service.UserCredential{ID: int64(len(f.created)), Email: email, Name: name}, nil
}

func (f *seedFakeUserStore) GetUserByEmail(context.Context, string) (service.UserCredential, error) {
	return service.UserCredential{}, dao.ErrNotFound
}

func TestSeedDevUsersCreatesFixedAccounts(t *testing.T) {
	t.Parallel()

	fake := &seedFakeUserStore{}
	ctx := &ServiceContext{Config: config.Config{DevMode: true}, Users: fake}
	ctx.SeedDevUsers(context.Background())

	require.Equal(t, []string{"test-user-1", "test-user-2", "test-user-3", "test-user-4"}, fake.created)
	require.Equal(t, []string{"test-user-1@aim.dev", "test-user-2@aim.dev", "test-user-3@aim.dev", "test-user-4@aim.dev"}, fake.emails)
	for _, hash := range fake.hashes {
		require.True(t, service.CheckPassword(hash, devSeedPassword))
	}
}

func TestSeedDevUsersSkippedOutsideDevMode(t *testing.T) {
	t.Parallel()

	fake := &seedFakeUserStore{}
	ctx := &ServiceContext{Config: config.Config{}, Users: fake}
	ctx.SeedDevUsers(context.Background())

	require.Empty(t, fake.created)
}

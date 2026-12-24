package svc

import (
	"context"
	"fmt"

	"github.com/hellopoisonx/aim/app/auth/rpc/internal/service"
	"github.com/zeromicro/go-zero/core/logc"
)

const (
	devSeedUserCount = 4
	devSeedPassword  = "test-password"
)

// SeedDevUsers registers the fixed dev test accounts when DevMode is enabled.
// Existing accounts are left untouched so restarts stay idempotent.
func (s *ServiceContext) SeedDevUsers(ctx context.Context) {
	if s == nil || !s.Config.DevMode {
		return
	}

	passwordHash, err := service.HashPassword(devSeedPassword)
	if err != nil {
		logc.Errorf(ctx, "dev seed: hash password failed: %v", err)
		return
	}

	var creator service.UserRegistrarStore = s.Users
	if s.Registrar != nil {
		creator = s.Registrar
	}

	created := 0
	for i := 1; i <= devSeedUserCount; i++ {
		name := fmt.Sprintf("test-user-%d", i)
		email := name + "@aim.dev"
		if _, err := creator.CreateUser(ctx, email, passwordHash, name); err != nil {
			if service.IsDuplicateEmail(err) {
				continue
			}
			logc.Errorf(ctx, "dev seed: create %s failed: %v", name, err)
			continue
		}
		created++
	}
	logc.Infof(ctx, "dev seed users ready: created=%d", created)
}

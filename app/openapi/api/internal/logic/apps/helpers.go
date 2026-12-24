package apps

import (
	"context"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/identity"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

func requireOwner(ctx context.Context) (int64, error) {
	id, ok := identity.UserFromContext(ctx)
	if !ok || id.UserID <= 0 {
		return 0, errorx.NewCodeError(errorx.CodeTokenInvalid, "missing user identity")
	}
	return id.UserID, nil
}

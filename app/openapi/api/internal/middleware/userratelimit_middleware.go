package middleware

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/httperr"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/identity"
	"github.com/hellopoisonx/aim/app/shared/errorx"
	"github.com/hellopoisonx/aim/app/shared/quota"
	"github.com/zeromicro/go-zero/core/logc"
)

type UserRateLimitMiddleware struct {
	store *quota.QuotaStore
}

func NewUserRateLimitMiddleware(store *quota.QuotaStore) *UserRateLimitMiddleware {
	return &UserRateLimitMiddleware{store: store}
}

func (m *UserRateLimitMiddleware) Handle(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if m.store == nil {
			next(w, r)
			return
		}
		id, ok := identity.UserFromContext(r.Context())
		if !ok {
			next(w, r)
			return
		}
		allowed, _, err := m.store.Allow(r.Context(), strconv.FormatInt(id.UserID, 10))
		if err != nil {
			logc.Alert(r.Context(), fmt.Sprintf("openapi user quota failed for user=%d: %v", id.UserID, err))
			next(w, r)
			return
		}
		if !allowed {
			httperr.Write(w, errorx.NewCodeError(errorx.CodeRateLimit, "rate limit"))
			return
		}
		next(w, r)
	}
}

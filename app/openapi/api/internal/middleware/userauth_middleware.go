package middleware

import (
	"errors"
	"net/http"
	"strings"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/httperr"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/identity"
	"github.com/hellopoisonx/aim/app/shared/errorx"
	"github.com/hellopoisonx/aim/app/shared/jwt"
)

type UserAuthMiddleware struct {
	manager *jwt.Manager
}

func NewUserAuthMiddleware(secretKey string) *UserAuthMiddleware {
	return &UserAuthMiddleware{manager: jwt.NewManager(secretKey)}
}

func (m *UserAuthMiddleware) Handle(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		header := strings.TrimSpace(r.Header.Get("Authorization"))
		parts := strings.SplitN(header, " ", 2)
		if len(parts) != 2 || !strings.EqualFold(parts[0], "bearer") || strings.TrimSpace(parts[1]) == "" {
			httperr.Write(w, errorx.NewCodeError(errorx.CodeTokenInvalid, "invalid authorization"))
			return
		}
		claims, err := m.manager.ValidateAccessToken(strings.TrimSpace(parts[1]))
		if err != nil {
			if errors.Is(err, jwt.ErrTokenExpired) {
				httperr.Write(w, errorx.NewCodeError(errorx.CodeTokenExpired, "token expired"))
				return
			}
			httperr.Write(w, errorx.NewCodeError(errorx.CodeTokenInvalid, "invalid token"))
			return
		}
		ctx := identity.WithUser(r.Context(), identity.UserIdentity{UserID: claims.UserID, DeviceID: claims.DeviceID})
		next(w, r.WithContext(ctx))
	}
}

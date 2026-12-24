package middleware

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/credential"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/httperr"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/identity"
	"github.com/hellopoisonx/aim/app/openapi/api/model/dao"
	"github.com/hellopoisonx/aim/app/openapi/api/model/orm"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

type credentialStore interface {
	GetCredentialByHash(ctx context.Context, hash string) (orm.OpenAPICredential, error)
	GetApp(ctx context.Context, appID int64) (orm.OpenAPIApp, error)
}

type OpenAPIAuthMiddleware struct {
	store credentialStore
	now   func() time.Time
}

func NewOpenAPIAuthMiddleware(store credentialStore) *OpenAPIAuthMiddleware {
	return &OpenAPIAuthMiddleware{store: store, now: time.Now}
}

func (m *OpenAPIAuthMiddleware) Handle(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		raw, err := extractOpenAPICredential(r.Header.Get("Authorization"))
		if err != nil {
			httperr.Write(w, err)
			return
		}
		if m.store == nil {
			httperr.Write(w, errorx.NewCodeError(errorx.CodeInternal, "openapi auth not configured"))
			return
		}
		row, err := m.store.GetCredentialByHash(r.Context(), credential.Hash(raw))
		if err != nil {
			if errors.Is(err, dao.ErrNotFound) {
				httperr.Write(w, errorx.NewCodeError(errorx.CodeOpenAPICredentialInvalid, "invalid openapi credential"))
				return
			}
			httperr.Write(w, errorx.NewCodeError(errorx.CodeInternal, "internal error"))
			return
		}
		if row.RevokedAt != nil {
			httperr.Write(w, errorx.NewCodeError(errorx.CodeOpenAPICredentialRevoked, "credential revoked"))
			return
		}
		if row.ExpiresAt != nil && !row.ExpiresAt.After(m.now()) {
			httperr.Write(w, errorx.NewCodeError(errorx.CodeOpenAPICredentialRevoked, "credential expired"))
			return
		}
		app, err := m.store.GetApp(r.Context(), row.AppID)
		if err != nil || app.Status != orm.AppStatusActive {
			httperr.Write(w, errorx.NewCodeError(errorx.CodeOpenAPIAppDisabled, "application is not active"))
			return
		}
		var scopes []string
		if len(row.Scopes) > 0 {
			if err := json.Unmarshal(row.Scopes, &scopes); err != nil {
				httperr.Write(w, errorx.NewCodeError(errorx.CodeInternal, "invalid credential scopes"))
				return
			}
		}
		ctx := identity.WithApp(r.Context(), identity.AppIdentity{
			AppID: app.AppID, ShadowUserID: app.ShadowUserID, Kind: app.Kind,
			CredentialID: row.CredentialID, Scopes: scopes, Status: app.Status,
		})
		next(w, r.WithContext(ctx))
	}
}

func extractOpenAPICredential(header string) (string, error) {
	header = strings.TrimSpace(header)
	if header == "" {
		return "", errorx.NewCodeError(errorx.CodeOpenAPICredentialInvalid, "missing Authorization header")
	}
	parts := strings.SplitN(header, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "OpenAPI") {
		return "", errorx.NewCodeError(errorx.CodeOpenAPICredentialInvalid, "Authorization scheme must be 'OpenAPI'")
	}
	token := strings.TrimSpace(parts[1])
	if token == "" {
		return "", errorx.NewCodeError(errorx.CodeOpenAPICredentialInvalid, "empty openapi credential")
	}
	if _, err := credential.ParsePlaintext(token); err != nil {
		return "", errorx.NewCodeError(errorx.CodeOpenAPICredentialInvalid, "invalid openapi credential")
	}
	return token, nil
}

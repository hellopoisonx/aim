package middleware

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v4"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/credential"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/identity"
	"github.com/hellopoisonx/aim/app/openapi/api/model/dao"
	"github.com/hellopoisonx/aim/app/openapi/api/model/orm"
	sharedjwt "github.com/hellopoisonx/aim/app/shared/jwt"
	"github.com/stretchr/testify/require"
)

type credFake struct {
	cred orm.OpenAPICredential
	app  orm.OpenAPIApp
	err  error
}

func (f *credFake) GetCredentialByHash(context.Context, string) (orm.OpenAPICredential, error) {
	return f.cred, f.err
}
func (f *credFake) GetApp(context.Context, int64) (orm.OpenAPIApp, error) { return f.app, f.err }

func TestOpenAPIAuthSuccessAndFailures(t *testing.T) {
	c, err := credential.Generate()
	require.NoError(t, err)
	now := time.Now()
	f := &credFake{
		cred: orm.OpenAPICredential{CredentialID: 2, AppID: 5, CredentialHash: credential.Hash(c), Scopes: []byte(`["message.send"]`)},
		app:  orm.OpenAPIApp{AppID: 5, ShadowUserID: 9, Kind: orm.KindService, Status: orm.AppStatusActive},
	}
	m := NewOpenAPIAuthMiddleware(f)
	var got identity.AppIdentity
	h := m.Handle(func(w http.ResponseWriter, r *http.Request) {
		got, _ = identity.AppFromContext(r.Context())
		w.WriteHeader(http.StatusNoContent)
	})
	req := httptest.NewRequest(http.MethodGet, "/me", nil)
	req.Header.Set("Authorization", "OpenAPI "+c)
	rec := httptest.NewRecorder()
	h(rec, req)
	require.Equal(t, http.StatusNoContent, rec.Code)
	require.Equal(t, int64(5), got.AppID)
	require.Equal(t, []string{"message.send"}, got.Scopes)

	// revoked
	f.cred.RevokedAt = &now
	rec = httptest.NewRecorder()
	h(rec, req)
	require.Equal(t, http.StatusUnauthorized, rec.Code)
	require.Contains(t, rec.Body.String(), "40121")

	// expired
	f.cred.RevokedAt = nil
	f.cred.ExpiresAt = &now
	rec = httptest.NewRecorder()
	h(rec, req)
	require.Equal(t, http.StatusUnauthorized, rec.Code)

	// disabled app
	f.cred.ExpiresAt = nil
	f.app.Status = orm.AppStatusDisabled
	rec = httptest.NewRecorder()
	h(rec, req)
	require.Equal(t, http.StatusUnauthorized, rec.Code)
	require.Contains(t, rec.Body.String(), "40122")

	// unknown hash maps to 40120
	f.err = dao.ErrNotFound
	rec = httptest.NewRecorder()
	h(rec, req)
	require.Equal(t, http.StatusUnauthorized, rec.Code)
	require.Contains(t, rec.Body.String(), "40120")
}

func TestUserAuthValidatesBearerJWT(t *testing.T) {
	const secret = "test-secret"
	mgr := sharedjwt.NewManager(secret)
	tok, _, err := mgr.GenerateAccessToken(42, "dev-1")
	require.NoError(t, err)
	m := NewUserAuthMiddleware(secret)
	h := m.Handle(func(w http.ResponseWriter, r *http.Request) {
		id, ok := identity.UserFromContext(r.Context())
		require.True(t, ok)
		require.Equal(t, int64(42), id.UserID)
		w.WriteHeader(http.StatusNoContent)
	})
	req := httptest.NewRequest(http.MethodGet, "/apps", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	h(rec, req)
	require.Equal(t, http.StatusNoContent, rec.Code)

	bad := httptest.NewRequest(http.MethodGet, "/apps", nil)
	bad.Header.Set("Authorization", "Bearer invalid")
	rec = httptest.NewRecorder()
	h(rec, bad)
	require.Equal(t, http.StatusUnauthorized, rec.Code)

	_ = errors.New("")
	_ = jwt.SigningMethodHS256
}

// Package identity carries authenticated user and external-app identities in
// request contexts.
package identity

import "context"

type UserIdentity struct {
	UserID   int64
	DeviceID string
}

type AppIdentity struct {
	AppID        int64
	ShadowUserID int64
	Kind         string
	CredentialID int64
	Scopes       []string
	Status       string
}

type userKey struct{}
type appKey struct{}

func WithUser(ctx context.Context, v UserIdentity) context.Context {
	return context.WithValue(ctx, userKey{}, v)
}

func UserFromContext(ctx context.Context) (UserIdentity, bool) {
	v, ok := ctx.Value(userKey{}).(UserIdentity)
	return v, ok
}

func WithApp(ctx context.Context, v AppIdentity) context.Context {
	return context.WithValue(ctx, appKey{}, v)
}

func AppFromContext(ctx context.Context) (AppIdentity, bool) {
	v, ok := ctx.Value(appKey{}).(AppIdentity)
	return v, ok
}

package service

import (
	"context"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
)

func TestLiveKitTokenIssuerMinimalGrant(t *testing.T) {
	const apiKey = "test-key"
	const apiSecret = "test-secret-must-be-long-enough-for-hs256"
	issuer := NewLiveKitTokenIssuer(apiKey, apiSecret)
	before := time.Now()
	tokenString, expiresAt, err := issuer.IssueJoinToken(context.Background(), "aim-call-123", "participant-uuid", 5*time.Minute)
	after := time.Now()
	require.NoError(t, err)
	require.NotEmpty(t, tokenString)
	require.False(t, expiresAt.Before(before.Add(5*time.Minute)))
	require.False(t, expiresAt.After(after.Add(5*time.Minute)))

	parsed, err := jwt.Parse(tokenString, func(tok *jwt.Token) (any, error) {
		require.Equal(t, jwt.SigningMethodHS256.Alg(), tok.Method.Alg())
		return []byte(apiSecret), nil
	})
	require.NoError(t, err)
	require.True(t, parsed.Valid)

	claims, ok := parsed.Claims.(jwt.MapClaims)
	require.True(t, ok)
	require.Equal(t, apiKey, claims["iss"])
	require.Equal(t, "participant-uuid", claims["identity"])
	require.Equal(t, "participant-uuid", claims["sub"])

	video, ok := claims["video"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, true, video["roomJoin"])
	require.Equal(t, "aim-call-123", video["room"])
	require.Equal(t, true, video["canPublish"])
	require.Equal(t, true, video["canSubscribe"])
	require.Equal(t, false, video["canPublishData"])
	require.Equal(t, false, video["canUpdateOwnMetadata"])
	require.Equal(t, false, video["canSubscribeMetrics"])
	for _, forbidden := range []string{"roomCreate", "roomList", "roomAdmin", "roomRecord", "ingressAdmin", "hidden", "recorder", "agent"} {
		_, exists := video[forbidden]
		require.False(t, exists, "video grant must not contain %s", forbidden)
	}

	exp, err := claims.GetExpirationTime()
	require.NoError(t, err)
	require.NotNil(t, exp)
	delta := exp.Time.Sub(before.Add(5 * time.Minute))
	require.LessOrEqual(t, delta, time.Second)
	require.GreaterOrEqual(t, delta, -2*time.Second)

	// A token signed with a different secret fails verification.
	_, err = jwt.Parse(tokenString, func(tok *jwt.Token) (any, error) {
		return []byte("a-different-secret"), nil
	})
	require.Error(t, err)
}

func TestLiveKitTokenIssuerRequiresKeys(t *testing.T) {
	issuer := NewLiveKitTokenIssuer("", "")
	_, _, err := issuer.IssueJoinToken(context.Background(), "room", "identity", time.Minute)
	require.Error(t, err)
}

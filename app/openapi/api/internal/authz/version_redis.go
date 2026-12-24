package authz

import (
	"context"
	"errors"
	"strconv"

	"github.com/redis/go-redis/v9"
)

// RedisVersionReader reads the shared per-app policy version. A missing key
// returns an error so the engine can fall back to the DB row version.
type RedisVersionReader struct {
	client *redis.Client
	prefix string
}

func NewRedisVersionReader(client *redis.Client, prefix string) *RedisVersionReader {
	if prefix == "" {
		prefix = "aim:openapi:policy_version:"
	}
	return &RedisVersionReader{client: client, prefix: prefix}
}

func (r *RedisVersionReader) Get(ctx context.Context, appID int64) (int64, error) {
	if r == nil || r.client == nil {
		return 0, errors.New("authz: redis version reader is not configured")
	}
	raw, err := r.client.Get(ctx, r.prefix+strconv.FormatInt(appID, 10)).Result()
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(raw, 10, 64)
}

func (r *RedisVersionReader) Set(ctx context.Context, appID, version int64) error {
	if r == nil || r.client == nil {
		return nil
	}
	return r.client.Set(ctx, r.prefix+strconv.FormatInt(appID, 10), strconv.FormatInt(version, 10), 0).Err()
}

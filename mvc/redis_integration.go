package mvc

import (
	"context"
	"io"
	"time"

	"github.com/ericsonweah/rawgo/primitives/cache"
	"github.com/ericsonweah/rawgo/primitives/redis"
	"github.com/ericsonweah/rawgo/primitives/session"
)

// RedisCacheBackend adapts a standalone *redis.Client into cache.DistributedBackend
// for L2 persistence and wire Pub/Sub L1 invalidation coherence across MVC nodes.
type RedisCacheBackend struct {
	client *redis.Client
}

// NewRedisCacheBackend wraps client as a cache.DistributedBackend without coupling
// primitives/cache and primitives/redis to each other.
func NewRedisCacheBackend(client *redis.Client) *RedisCacheBackend {
	return &RedisCacheBackend{client: client}
}

func (b *RedisCacheBackend) Get(ctx context.Context, key string) (string, bool, error) {
	return b.client.GetFound(ctx, key)
}

func (b *RedisCacheBackend) PTTL(ctx context.Context, key string) (time.Duration, error) {
	return b.client.PTTL(ctx, key)
}

func (b *RedisCacheBackend) Set(ctx context.Context, key, value string, ttl time.Duration) error {
	return b.client.Set(ctx, key, value, ttl)
}

func (b *RedisCacheBackend) Del(ctx context.Context, keys ...string) (int64, error) {
	return b.client.Del(ctx, keys...)
}

func (b *RedisCacheBackend) Publish(ctx context.Context, channel, payload string) error {
	_, err := b.client.Publish(ctx, channel, payload)
	return err
}

func (b *RedisCacheBackend) Subscribe(ctx context.Context, channel string, onMessage func(payload string)) (io.Closer, error) {
	ps, err := b.client.NewPubSub(ctx, redis.PubSubOptions{ChannelBufferSize: 256})
	if err != nil {
		return nil, err
	}
	if err := ps.Subscribe(ctx, channel); err != nil {
		_ = ps.Close()
		return nil, err
	}
	go func() {
		for msg := range ps.Channel() {
			if onMessage != nil {
				onMessage(msg.Payload)
			}
		}
	}()
	return ps, nil
}

var _ cache.DistributedBackend = (*RedisCacheBackend)(nil)

// RedisSessionBackend adapts any redis.Executor (*redis.Client, *redis.SentinelClient,
// or *redis.ClusterClient) into session.KVBackend for distributed session persistence.
type RedisSessionBackend struct {
	cmds    redis.Commands
	timeout time.Duration
}

// NewRedisSessionBackend wraps exec as a session.KVBackend.
func NewRedisSessionBackend(exec redis.Executor) *RedisSessionBackend {
	return &RedisSessionBackend{
		cmds:    redis.NewCommands(exec),
		timeout: 3 * time.Second,
	}
}

func (b *RedisSessionBackend) Get(key string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), b.timeout)
	defer cancel()
	v, found, err := b.cmds.GetFound(ctx, key)
	if err != nil || !found {
		return "", false
	}
	return v, true
}

func (b *RedisSessionBackend) Set(key, val string, ttl time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), b.timeout)
	defer cancel()
	_ = b.cmds.Set(ctx, key, val, ttl)
}

func (b *RedisSessionBackend) Del(keys ...string) int {
	ctx, cancel := context.WithTimeout(context.Background(), b.timeout)
	defer cancel()
	n, err := b.cmds.Del(ctx, keys...)
	if err != nil {
		return 0
	}
	return int(n)
}

func (b *RedisSessionBackend) GetContext(ctx context.Context, key string) (string, bool, error) {
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), b.timeout)
		defer cancel()
	}
	return b.cmds.GetFound(ctx, key)
}

func (b *RedisSessionBackend) SetContext(ctx context.Context, key, val string, ttl time.Duration) error {
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), b.timeout)
		defer cancel()
	}
	return b.cmds.Set(ctx, key, val, ttl)
}

func (b *RedisSessionBackend) DelContext(ctx context.Context, keys ...string) (int, error) {
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), b.timeout)
		defer cancel()
	}
	n, err := b.cmds.Del(ctx, keys...)
	return int(n), err
}

var (
	_ session.KVBackend        = (*RedisSessionBackend)(nil)
	_ session.ContextKVBackend = (*RedisSessionBackend)(nil)
)

// NewRedisClientTrackingCache constructs a RESP3 Push-invalidated L1 ClientTrackingCache (redis v0.2.0).
func (app *App) NewRedisClientTrackingCache(client *redis.Client, capacity int, defaultTTL time.Duration) *redis.ClientTrackingCache {
	return redis.NewClientTrackingCache(client, capacity, defaultTTL)
}

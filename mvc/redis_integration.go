package mvc

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/ericsonweah/rawgo/primitives/cache"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/redis"
	"github.com/ericsonweah/rawgo/primitives/scheduler"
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
// or *redis.ClusterClient) into session.KVBackend, session.ContextKVBackend, and
// session.AtomicKVBackend for multi-node distributed session persistence and Lua-free
// WATCH/MULTI/EXEC optimistic concurrency control.
type RedisSessionBackend struct {
	exec    redis.Executor
	cmds    redis.Commands
	timeout time.Duration
}

// NewRedisSessionBackend wraps exec as a session.AtomicKVBackend.
func NewRedisSessionBackend(exec redis.Executor) *RedisSessionBackend {
	return &RedisSessionBackend{
		exec:    exec,
		cmds:    redis.NewCommands(exec),
		timeout: 3 * time.Second,
	}
}

func (b *RedisSessionBackend) ensureCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		return context.WithTimeout(context.Background(), b.timeout)
	}
	return ctx, func() {}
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
	ctx, cancel := b.ensureCtx(ctx)
	defer cancel()
	return b.cmds.GetFound(ctx, key)
}

func (b *RedisSessionBackend) SetContext(ctx context.Context, key, val string, ttl time.Duration) error {
	ctx, cancel := b.ensureCtx(ctx)
	defer cancel()
	return b.cmds.Set(ctx, key, val, ttl)
}

func (b *RedisSessionBackend) DelContext(ctx context.Context, keys ...string) (int, error) {
	ctx, cancel := b.ensureCtx(ctx)
	defer cancel()
	n, err := b.cmds.Del(ctx, keys...)
	return int(n), err
}

func (b *RedisSessionBackend) SetNXContext(ctx context.Context, key, val string, ttl time.Duration) (bool, error) {
	ctx, cancel := b.ensureCtx(ctx)
	defer cancel()
	return b.cmds.SetNX(ctx, key, val, ttl)
}

func (b *RedisSessionBackend) CompareAndSwapContext(ctx context.Context, key, expectedVal, nextVal string, ttl time.Duration) (bool, error) {
	ctx, cancel := b.ensureCtx(ctx)
	defer cancel()

	switch ex := b.exec.(type) {
	case *redis.Client:
		swapped, err := ex.CompareAndSwapTx(ctx, key, expectedVal, nextVal, ttl)
		if errors.Is(err, redis.ErrWatchConflict) {
			return false, nil
		}
		return swapped, err

	case *redis.SentinelClient:
		primary, err := ex.PrimaryClient(ctx)
		if err != nil {
			return false, err
		}
		swapped, err := primary.CompareAndSwapTx(ctx, key, expectedVal, nextVal, ttl)
		if errors.Is(err, redis.ErrWatchConflict) {
			return false, nil
		}
		return swapped, err

	case *redis.ClusterClient:
		for attempt := 0; attempt < 8; attempt++ {
			swapped := false
			_, err := ex.Tx(ctx, []string{key}, func(conn *redis.PinnedConn, pipe *redis.Pipeline) error {
				swapped = false
				curVal, gErr := conn.Do(ctx, "GET", key)
				if gErr != nil {
					if errors.Is(gErr, redis.ErrNil) {
						return nil
					}
					return gErr
				}
				if curVal.IsNull() || curVal.String() != expectedVal {
					return nil
				}
				pipe.Set(key, nextVal, ttl)
				swapped = true
				return nil
			})
			if err == nil {
				return swapped, nil
			}
			if errors.Is(err, redis.ErrWatchConflict) {
				continue
			}
			return false, err
		}
		return false, nil

	default:
		cur, found, err := b.cmds.GetFound(ctx, key)
		if err != nil || !found || cur != expectedVal {
			return false, err
		}
		if err := b.cmds.Set(ctx, key, nextVal, ttl); err != nil {
			return false, err
		}
		return true, nil
	}
}

func (b *RedisSessionBackend) IncrContext(ctx context.Context, key string, ttl time.Duration) (uint64, error) {
	ctx, cancel := b.ensureCtx(ctx)
	defer cancel()
	n, err := b.cmds.Incr(ctx, key)
	if err != nil {
		return 0, err
	}
	if ttl > 0 {
		_, _ = b.cmds.Expire(ctx, key, ttl)
	}
	return uint64(n), nil
}

func (b *RedisSessionBackend) SetAddContext(ctx context.Context, key string, members []string, ttl time.Duration) error {
	if len(members) == 0 {
		return nil
	}
	ctx, cancel := b.ensureCtx(ctx)
	defer cancel()
	args := make([]any, len(members))
	for i, m := range members {
		args[i] = m
	}
	if _, err := b.cmds.SAdd(ctx, key, args...); err != nil {
		return err
	}
	if ttl > 0 {
		_, _ = b.cmds.Expire(ctx, key, ttl)
	}
	return nil
}

func (b *RedisSessionBackend) SetRemContext(ctx context.Context, key string, members ...string) error {
	if len(members) == 0 {
		return nil
	}
	ctx, cancel := b.ensureCtx(ctx)
	defer cancel()
	args := make([]any, len(members))
	for i, m := range members {
		args[i] = m
	}
	_, err := b.cmds.SRem(ctx, key, args...)
	return err
}

func (b *RedisSessionBackend) SetMembersContext(ctx context.Context, key string) ([]string, error) {
	ctx, cancel := b.ensureCtx(ctx)
	defer cancel()
	members, err := b.cmds.SMembers(ctx, key)
	if redis.IsNil(err) {
		return nil, nil
	}
	return members, err
}

var (
	_ session.KVBackend        = (*RedisSessionBackend)(nil)
	_ session.ContextKVBackend = (*RedisSessionBackend)(nil)
	_ session.AtomicKVBackend  = (*RedisSessionBackend)(nil)
	_ scheduler.AtomicLeaseKV  = (*RedisSessionBackend)(nil)
	_ queue.AtomicQueueKV      = (*RedisSessionBackend)(nil)
)

// NewRedisQueueBroker wraps exec (*redis.Client, *redis.SentinelClient, or *redis.ClusterClient)
// into a distributed *queue.KVBroker using Lua-free WATCH/MULTI/EXEC CAS, INCR, and Redis Sets
// without coupling primitives/queue and primitives/redis.
func NewRedisQueueBroker(exec redis.Executor, keyPrefix string) *queue.KVBroker {
	return queue.NewKVBroker(NewRedisSessionBackend(exec), queue.KVBrokerOptions{
		KeyPrefix: keyPrefix,
	})
}

// NewRedisSchedulerLeaseCoordinator wraps exec into a distributed *scheduler.KVLeaseCoordinator
// issuing monotonic FencingToken leases across nodes via WATCH/MULTI/EXEC CAS.
func NewRedisSchedulerLeaseCoordinator(exec redis.Executor, ownerID string, keyPrefix ...string) *scheduler.KVLeaseCoordinator {
	pfx := "rawgo:sched:lease:"
	if len(keyPrefix) > 0 && keyPrefix[0] != "" {
		pfx = keyPrefix[0]
	}
	return scheduler.NewKVLeaseCoordinator(NewRedisSessionBackend(exec), scheduler.KVLeaseOptions{
		KeyPrefix: pfx,
		OwnerID:   ownerID,
	})
}

// NewRedisClientTrackingCache constructs a RESP3 Push-invalidated L1 ClientTrackingCache (redis v0.2.0).
func (app *App) NewRedisClientTrackingCache(client *redis.Client, capacity int, defaultTTL time.Duration) *redis.ClientTrackingCache {
	return redis.NewClientTrackingCache(client, capacity, defaultTTL)
}

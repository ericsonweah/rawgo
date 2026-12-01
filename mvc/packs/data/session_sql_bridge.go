package data

import (
	"context"
	"errors"

	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/scheduler"
	"github.com/ericsonweah/rawgo/primitives/session"
)

// NewSQLiteSessionStore constructs a relational *session.SQLStore backed by the Data pack's
// pure-Go SQLite database (*sql.DB) without coupling primitives/session to primitives/sqlite.
// The Pack retains ownership of p.SQLiteDB and closes it when the owning core.App shuts down.
func (p *Pack) NewSQLiteSessionStore(ctx context.Context, tablePrefix string) (*session.SQLStore, error) {
	if p == nil || p.SQLiteDB == nil {
		return nil, errors.New("data: Pack SQLiteDB is not attached; attach Pack or open sqlite.DB first")
	}
	return session.NewSQLStore(ctx, p.SQLiteDB, session.SQLStoreOptions{
		TablePrefix: tablePrefix,
		Dialect:     session.SQLDialectQuestion,
	})
}

// NewSQLiteQueueBroker constructs a relational *queue.SQLBroker backed by p.SQLiteDB
// for multi-worker background job execution without coupling primitives/queue to primitives/sqlite.
func (p *Pack) NewSQLiteQueueBroker(ctx context.Context, tablePrefix string) (*queue.SQLBroker, error) {
	if p == nil || p.SQLiteDB == nil {
		return nil, errors.New("data: Pack SQLiteDB is not attached; attach Pack or open sqlite.DB first")
	}
	return queue.NewSQLBroker(ctx, p.SQLiteDB, queue.SQLBrokerOptions{
		TablePrefix: tablePrefix,
		Dialect:     queue.SQLDialectQuestion,
	})
}

// NewSQLiteSchedulerLeaseCoordinator constructs a fenced *scheduler.SQLLeaseCoordinator
// backed by p.SQLiteDB for multi-node OnOneServer cron execution without coupling primitives/scheduler to primitives/sqlite.
func (p *Pack) NewSQLiteSchedulerLeaseCoordinator(ctx context.Context, tablePrefix, ownerID string) (*scheduler.SQLLeaseCoordinator, error) {
	if p == nil || p.SQLiteDB == nil {
		return nil, errors.New("data: Pack SQLiteDB is not attached; attach Pack or open sqlite.DB first")
	}
	return scheduler.NewSQLLeaseCoordinator(ctx, p.SQLiteDB, scheduler.SQLLeaseOptions{
		TablePrefix: tablePrefix,
		Dialect:     scheduler.SQLDialectQuestion,
		OwnerID:     ownerID,
	})
}

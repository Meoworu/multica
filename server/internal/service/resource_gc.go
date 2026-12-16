package service

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Pinning locks subscriptions before reading the current snapshot. The table
// lock also fences insert-on-conflict blob deduplication by new subscriptions.
// A busy writer wins; collection retries on a later cycle.
func CollectResourceSnapshots(ctx context.Context, tx pgx.Tx, ws pgtype.UUID) error {
	if _, err := tx.Exec(ctx, `SELECT id FROM resource_subscription WHERE workspace_id=$1 ORDER BY id FOR NO KEY UPDATE NOWAIT`, ws); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `LOCK TABLE resource_blob IN SHARE ROW EXCLUSIVE MODE NOWAIT`); err != nil {
		return err
	}
	q := db.New(tx)
	if err := q.DeleteIdleResourceSnapshots(ctx, ws); err != nil {
		return err
	}
	return q.DeleteIdleResourceBlobs(ctx, ws)
}

func tryCollectResourceSnapshots(ctx context.Context, tx pgx.Tx, ws pgtype.UUID) {
	sp, err := tx.Begin(ctx)
	if err != nil {
		return
	}
	defer sp.Rollback(ctx)
	if err = CollectResourceSnapshots(ctx, sp, ws); err == nil {
		_ = sp.Commit(ctx)
	}
}

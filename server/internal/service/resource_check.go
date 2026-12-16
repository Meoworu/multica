package service

import (
	"context"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// LockCurrentResource prevents a stale candidate from committing after a
// concurrent pause, removal, or update. Do not wait behind a workspace edit.
func LockCurrentResource(ctx context.Context, tx pgx.Tx, ws, user, id pgtype.UUID, rev int64, auto, restore bool) (db.ResourceSubscription, error) {
	s, err := db.New(tx).LockResourceSubscription(ctx, db.LockResourceSubscriptionParams{WorkspaceID: ws, ID: id})
	if err != nil {
		return s, err
	}
	if s.Revision != rev || s.RemovedAt.Valid != restore || (!restore && s.AuthorizedBy != user) || auto && !s.AutoUpdate {
		return s, pgx.ErrNoRows
	}
	return s, nil
}

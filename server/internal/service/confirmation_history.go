package service

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
)

type ConfirmationEntry struct {
	Seq    int64           `json:"seq"`
	At     time.Time       `json:"at"`
	Detail json.RawMessage `json:"detail"`
}

func (s *TaskService) ConfirmationHistory(ctx context.Context, ws, issue, viewer pgtype.UUID, admin bool, cursor int64, access, eventID string) ([]ConfirmationEntry, error) {
	tx, e := s.TxStarter.Begin(ctx)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback(ctx)
	d, e := demandRead(ctx, tx, ws, issue, true, access != "")
	if e != nil {
		return nil, e
	}
	if d.WorkflowVersion != "direct" {
		return nil, ErrDemandForbidden
	}
	list := []ConfirmationEntry{}
	if access != "" {
		eventUUID, e := util.ParseUUID(eventID)
		if e != nil {
			return nil, ErrDemandInvalid
		}
		switch access {
		case "device_mismatch", "no_device", "load_failed":
		default:
			return nil, ErrDemandInvalid
		}
		prefix := "access:" + util.UUIDToString(viewer) + ":"
		var count, total int
		if e = tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE starts_with(event_key,$3)),count(*) FROM confirmation_event
 WHERE workspace_id=$1 AND demand_id=$2 AND created_at>now()-interval '1 minute' AND detail->>'event'='access'`, ws, d.ID, prefix).Scan(&count, &total); e != nil {
			return nil, e
		}
		key := prefix + util.UUIDToString(eventUUID)
		if seen, err := d.seenConfirmation(ctx, tx, key, access); err != nil {
			return nil, err
		} else if seen || count >= 20 || total >= 200 {
			return list, nil
		}
		if e = d.logConfirmation(ctx, tx, key, access, "access", d.Status, access); e != nil {
			return nil, e
		}
		return list, tx.Commit(ctx)
	}
	if d.ActorID != viewer && !admin {
		return nil, ErrDemandForbidden
	}
	rows, e := tx.Query(ctx, "SELECT seq,created_at,detail FROM confirmation_event WHERE workspace_id=$1 AND issue_id=$2 AND ($3::bigint=0 OR seq<$3) AND ($4 OR demand_id IN (SELECT id FROM demand_workspace WHERE workspace_id=$1 AND issue_id=$2 AND actor_id=$5)) ORDER BY seq DESC LIMIT 50", ws, issue, cursor, admin, viewer)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	for rows.Next() {
		var item ConfirmationEntry
		if e = rows.Scan(&item.Seq, &item.At, &item.Detail); e != nil {
			return nil, e
		}
		list = append(list, item)
	}
	return list, rows.Err()
}

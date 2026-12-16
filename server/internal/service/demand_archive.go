package service

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5"
)

// Match the daemon's canonical, bytewise path order and JSON field order.
// An attachment detached from the original issue invalidates the manifest.
type demandArchiveFile struct {
	Path string `json:"relative_path"`
	SHA  string `json:"sha256"`
	Size int64  `json:"size_bytes"`
}

func (d *demandRecord) archiveVerified(ctx context.Context, tx pgx.Tx, e demandEvidence) bool {
	if d.State.Receipt == nil || !demandDigest.MatchString(e.ManifestDigest) || e.FileCount < 1 {
		return false
	}
	rows, err := tx.Query(ctx, `SELECT x.relative_path,x.sha256,x.size_bytes FROM demand_archive x
 JOIN attachment a ON x.workspace_id=a.workspace_id AND x.attachment_id=a.id AND x.size_bytes=a.size_bytes
 WHERE x.workspace_id=$1 AND x.demand_id=$2 AND x.run_id=$3 AND x.manifest_digest=$4
 AND x.verified_at IS NOT NULL AND a.issue_id=$5 AND x.sha256 ~ '^[0-9a-f]{64}$'
 ORDER BY x.relative_path COLLATE "C"`, d.WorkspaceID, d.ID, d.RunID, e.ManifestDigest, d.IssueID)
	if err != nil {
		return false
	}
	entries, err := pgx.CollectRows(rows, pgx.RowToStructByPos[demandArchiveFile])
	if err != nil || len(entries) != e.FileCount {
		return false
	}
	raw, err := json.Marshal(entries)
	return err == nil && resourceBlobDigest(raw) == e.ManifestDigest
}

package handler

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"path"
	"strconv"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Only the desktop holds the persisted preference. Rotate this capability
// on each scan, including after a service restart or settings change.
type metricsScope struct {
	Target  string
	Since   int64
	Version string
}

var metricsScopes sync.Map

func (h *Handler) TaskMetrics(w http.ResponseWriter, r *http.Request) {
	secret := os.Getenv("JWT_SECRET")
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("local-task-metrics-v1"))
	if os.Getenv("MULTICA_LOCAL_MODE") != "1" || secret == "" || !hmac.Equal([]byte(r.Header.Get("X-Metrics-Local")), []byte(hex.EncodeToString(mac.Sum(nil)))) || isMachineCredentialActor(r) || isTaskTokenRequest(r) || middleware.IsPersonalAccessToken(r.Context()) || r.Header.Get("X-Agent-ID") != "" {
		writeError(w, 403, "local metrics unavailable")
		return
	}
	workspace := chi.URLParam(r, "id")
	ws, ok := parseUUIDOrBadRequest(w, workspace, "workspace")
	if !ok {
		return
	}
	ctx := r.Context()
	op := path.Base(r.URL.Path)
	var req protocol.TaskMetricsRequest
	if r.Method == "POST" {
		if !decodeDemand(w, r, &req) {
			return
		}
		if _, e := hex.DecodeString(req.Target); e != nil || len(req.Target) != 64 || req.Since < 0 {
			writeError(w, 422, "invalid target")
			return
		}
	}
	if op != "authorization" && op != "status" {
		scope, ok := metricsScopes.Load(ws)
		if !ok || scope != (metricsScope{req.Target, req.Since, req.Version}) {
			writeError(w, 409, "metrics authorization changed")
			return
		}
	}
	hidden, err := h.hiddenProjects(r, workspace)
	if err != nil {
		writeError(w, 403, "workspace unavailable")
		return
	}
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, 500, "metrics unavailable")
		return
	}
	defer tx.Rollback(ctx)
	var response any = map[string]bool{"ok": true}
	switch op {
	case "status":
		since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
		var pending, failed, uncertain int64
		var last *int64
		var reason *string
		err = tx.QueryRow(ctx, `SELECT count(*) FILTER(WHERE o.status IN ('pending','leased','reserved')), count(*) FILTER(WHERE o.status='retry'),
  count(*) FILTER(WHERE o.status IN ('writing','held','verify')), (extract(epoch from max(o.sent_at))*1000)::bigint,
  (array_agg(o.last_error ORDER BY o.lease_until DESC NULLS LAST) FILTER(WHERE o.last_error IS NOT NULL))[1]
  FROM task_metric_outbox o JOIN issue i ON i.id=o.issue_id AND i.workspace_id=o.workspace_id
  WHERE o.workspace_id=$1 AND NOT o.preview AND (o.sent_at IS NOT NULL OR o.intent IS NOT NULL OR o.ended_at >= $3) AND (i.project_id IS NULL OR NOT(i.project_id=ANY(coalesce($2::uuid[],'{}'))))`, ws, hidden.IDs(), time.UnixMilli(since)).Scan(&pending, &failed, &uncertain, &last, &reason)
		response = map[string]any{"pending": pending, "failed": failed, "uncertain": uncertain, "last": last, "reason": reason}
	case "authorization":
		version := uuid.NewString()
		metricsScopes.Store(ws, metricsScope{req.Target, req.Since, version})
		response = map[string]any{"version": version, "target": req.Target, "since": req.Since}
	case "claim":
		response, err = service.ClaimMetrics(ctx, tx, ws, hidden.IDs(), req)
	case "intent", "dispatch", "receipt", "recheck":
		id, valid := parseUUIDOrBadRequest(w, req.Issue, "issue")
		if !valid {
			return
		}
		i, e := db.New(tx).GetIssue(ctx, id)
		if e != nil || i.WorkspaceID != ws || !hidden.CanSeeProject(i.ProjectID) {
			writeError(w, 404, "issue unavailable")
			return
		}
		if op == "recheck" {
			tag, e := tx.Exec(ctx, `UPDATE task_metric_outbox SET status='verify',lease_until=NULL WHERE workspace_id=$1 AND issue_id=$2 AND status='held' AND target=$3 AND intent IS NOT NULL`, ws, id, req.Target)
			if e != nil || tag.RowsAffected() != 1 {
				err = service.ErrMetricConflict
			}
		} else {
			err = service.ApplyMetric(ctx, tx, ws, id, op, req)
		}
	default:
		writeError(w, 404, "unknown operation")
		return
	}
	if err != nil || tx.Commit(ctx) != nil {
		writeError(w, 409, "metrics state changed")
		return
	}
	writeJSON(w, 200, response)
}

package handler

import (
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// At most one preview per operator and workspace. A token can only shrink
// the set of rows at confirmation, never extend it.
type cleanupKey struct {
	Workspace pgtype.UUID
	Actor     string
}
type cleanupPreview struct {
	token   string
	items   []service.CleanupItem
	expires time.Time
}

var cleanupPreviews sync.Map

func (h *Handler) confirmMetricCleanup(w http.ResponseWriter, r *http.Request, ws pgtype.UUID, token string) {
	ctx := r.Context()
	key := cleanupKey{ws, requestUserID(r)}
	value, ok := cleanupPreviews.Load(key)
	preview, _ := value.(*cleanupPreview)
	if !ok || preview == nil || preview.token != token || time.Now().After(preview.expires) || !cleanupPreviews.CompareAndDelete(key, preview) {
		writeError(w, 409, "expired cleanup preview")
		return
	}
	user, err := util.ParseUUID(key.Actor)
	if err != nil {
		writeError(w, 403, "invalid operator")
		return
	}
	var removed int64
	for start := 0; start < len(preview.items); start += 100 {
		hidden, e := h.hiddenProjects(r, uuidToString(ws))
		if e != nil {
			writeError(w, 403, "workspace unavailable")
			return
		}
		tx, e := h.TxStarter.Begin(ctx)
		if e != nil {
			writeError(w, 500, "metrics unavailable")
			return
		}
		m, e := db.New(tx).GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{UserID: user, WorkspaceID: ws})
		if e != nil || (m.Role != "owner" && m.Role != "admin") {
			tx.Rollback(ctx)
			writeError(w, 403, "workspace unavailable")
			return
		}
		n, e := service.DiscardMetrics(ctx, tx, ws, hidden.IDs(), preview.items[start:min(start+100, len(preview.items))])
		if e != nil || tx.Commit(ctx) != nil {
			tx.Rollback(ctx)
			writeError(w, 409, "refresh cleanup preview")
			return
		}
		removed += n
	}
	writeJSON(w, 200, map[string]int64{"removed": removed, "skipped": int64(len(preview.items)) - removed})
}

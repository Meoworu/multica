package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

var demandHex = regexp.MustCompile("^[0-9a-f]{64}$")

func validArchivePath(s string) bool {
	if !fs.ValidPath(s) || s == "." || len(s) > 1024 || strings.ContainsAny(s, "\\:\x00\r\n") {
		return false
	}
	for _, part := range strings.Split(strings.ToLower(s), "/") {
		if part == ".git" || part == "node_modules" || strings.HasPrefix(part, ".env") || strings.HasSuffix(part, ".pem") || strings.HasSuffix(part, ".key") {
			return false
		}
	}
	return true
}

type demandStreamStore interface {
	UploadStream(context.Context, string, io.Reader, int64, string, string) (string, error)
}

// DaemonDemandArchive never accepts a user-supplied storage key or host path.
func (h *Handler) DaemonDemandArchive(w http.ResponseWriter, r *http.Request) {
	if isTaskTokenRequest(r) {
		demandFailure(w, service.ErrDemandForbidden)
		return
	}
	task, ws, ok := h.requireDaemonTaskAccessWithWorkspace(w, r, chi.URLParam(r, "taskId"))
	if !ok {
		return
	}
	ctx := r.Context()
	q := r.URL.Query()
	rel, manifest, hash := q.Get("relative_path"), q.Get("manifest_digest"), q.Get("sha256")
	if !validArchivePath(rel) || !demandHex.MatchString(manifest) || !demandHex.MatchString(hash) {
		demandFailure(w, service.ErrDemandInvalid)
		return
	}
	rt, err := h.Queries.GetAgentRuntime(ctx, task.RuntimeID)
	if err != nil || !rt.DaemonID.Valid || uuidToString(rt.WorkspaceID) != ws || !task.IssueID.Valid {
		demandFailure(w, service.ErrDemandForbidden)
		return
	}
	d, err := h.Queries.CurrentDemand(ctx, db.CurrentDemandParams{WorkspaceID: rt.WorkspaceID, IssueID: task.IssueID})
	if err != nil {
		demandFailure(w, err)
		return
	}
	if !d.RunID.Valid || d.DaemonID != rt.DaemonID.String || d.ActiveTaskID != task.ID || d.Preview || d.Status != "archiving" || d.Phase != "archive" ||
		q.Get("demand_id") != uuidToString(d.ID) || q.Get("epoch") != strconv.FormatInt(d.LeaseEpoch, 10) || q.Get("revision") != strconv.FormatInt(d.Revision, 10) || q.Get("run_id") != uuidToString(d.RunID) {
		demandFailure(w, service.ErrDemandConflict)
		return
	}
	store, ok := h.Storage.(demandStreamStore)
	if !ok {
		writeError(w, 503, "archive unavailable")
		return
	}
	var a db.Attachment
	err = h.DB.QueryRow(ctx, `SELECT a.id,a.url FROM demand_archive x JOIN attachment a ON x.attachment_id=a.id AND x.workspace_id=a.workspace_id WHERE x.workspace_id=$1 AND x.demand_id=$2 AND x.run_id=$3 AND x.manifest_digest=$4 AND x.relative_path=$5 AND x.sha256=$6 AND a.issue_id=$7 AND x.verified_at IS NOT NULL`, d.WorkspaceID, d.ID, d.RunID, manifest, rel, hash, d.IssueID).Scan(&a.ID, &a.Url)
	if err == nil {
		if r.Method == http.MethodGet {
			reader, err := h.Storage.GetReader(ctx, h.Storage.KeyFromURL(a.Url))
			if err != nil {
				demandFailure(w, err)
				return
			}
			defer reader.Close()
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			_, _ = io.Copy(w, reader)
			return
		}
		writeJSON(w, 200, map[string]string{"attachment_id": uuidToString(a.ID)})
		return
	}
	if !errors.Is(err, pgx.ErrNoRows) || r.Method != http.MethodPost {
		demandFailure(w, err)
		return
	}
	size := r.ContentLength
	if size < 0 || size > 100<<20 {
		writeError(w, 413, "archive size unavailable or exceeds limit")
		return
	}
	if err = h.storageQuota().Admit(ctx, d.WorkspaceID, size, service.StorageSourceUpload); err != nil {
		writeError(w, 413, "archive quota unavailable")
		return
	}
	id := resourceID()
	key := "workspaces/" + ws + "/" + uuidToString(id)
	const mime = "application/octet-stream"
	link, err := store.UploadStream(ctx, key, http.MaxBytesReader(w, r.Body, size), size, mime, path.Base(rel))
	if err != nil {
		demandFailure(w, err)
		return
	}
	cleanup := true
	defer func() {
		if cleanup {
			h.Storage.Delete(context.WithoutCancel(ctx), key)
		}
	}()
	reader, err := h.Storage.GetReader(ctx, key)
	if err != nil {
		demandFailure(w, err)
		return
	}
	digest := sha256.New()
	n, err := io.Copy(digest, io.LimitReader(reader, size+1))
	reader.Close()
	if err != nil || n != size || hex.EncodeToString(digest.Sum(nil)) != hash {
		writeError(w, 409, "archive_failed")
		return
	}
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		demandFailure(w, err)
		return
	}
	defer tx.Rollback(ctx)
	var valid bool
	err = tx.QueryRow(ctx, `SELECT true FROM demand_workspace d JOIN agent_task_queue t ON t.id=d.active_task_id WHERE d.workspace_id=$1 AND d.id=$2 AND d.revision=$3 AND d.active_task_id=$4 AND d.lease_epoch=$5 AND d.status='archiving' AND t.status IN ('dispatched','running') FOR NO KEY UPDATE OF d`, d.WorkspaceID, d.ID, d.Revision, task.ID, d.LeaseEpoch).Scan(&valid)
	if err != nil || !valid {
		demandFailure(w, service.ErrDemandConflict)
		return
	}
	queries := db.New(tx)
	_, err = queries.CreateAttachment(ctx, db.CreateAttachmentParams{ID: id, WorkspaceID: d.WorkspaceID, IssueID: d.IssueID, UploaderType: "agent", UploaderID: task.AgentID, Filename: path.Base(rel), Url: link, ContentType: mime, SizeBytes: size})
	if err == nil {
		_, err = queries.SaveDemandArchive(ctx, db.SaveDemandArchiveParams{WorkspaceID: d.WorkspaceID, DemandID: d.ID, RunID: d.RunID, ManifestDigest: manifest, RelativePath: rel, SizeBytes: size, Sha256: hash, AttachmentID: id})
	}
	if err != nil {
		demandFailure(w, err)
		return
	}
	// An ambiguous commit must never delete a potentially referenced object.
	cleanup = false
	if err = tx.Commit(ctx); err != nil {
		demandFailure(w, err)
		return
	}
	writeJSON(w, 201, map[string]string{"attachment_id": uuidToString(id)})
}

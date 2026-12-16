package handler

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func demandFailure(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrDemandInvalid):
		writeError(w, 422, err.Error())
	case errors.Is(err, service.ErrDemandForbidden):
		writeError(w, 403, "demand access denied")
	case errors.Is(err, service.ErrDemandConflict):
		writeError(w, 409, err.Error())
	case errors.Is(err, pgx.ErrNoRows):
		writeError(w, 404, "demand not found")
	default:
		writeError(w, 500, "demand operation failed")
	}
}

func decodeDemand(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if dec.Decode(v) != nil || dec.Decode(new(any)) != io.EOF {
		writeError(w, 422, "invalid demand payload")
		return false
	}
	return true
}

func (h *Handler) IssueDemand(w http.ResponseWriter, r *http.Request) {
	issue, ok := h.loadIssueForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	if os.Getenv("MULTICA_LOCAL_MODE") != "1" {
		writeError(w, 404, "demand not available")
		return
	}
	if isMachineCredentialActor(r) || isTaskTokenRequest(r) || middleware.IsPersonalAccessToken(r.Context()) || r.Header.Get("X-Agent-ID") != "" {
		demandFailure(w, service.ErrDemandForbidden)
		return
	}
	ws := issue.WorkspaceID
	member, ok := h.requireWorkspaceMember(w, r, uuidToString(ws), "issue not found")
	if !ok {
		return
	}
	ctx := r.Context()
	op := path.Base(r.URL.Path)
	launch := demandPreview(ws) || (h.FeatureFlags != nil && h.FeatureFlags.IsEnabled(ctx, featureflags.DemandWorkspace, false))
	if op == "start" && !launch {
		writeError(w, 409, "demand_workspace_disabled")
		return
	}
	if r.Method == http.MethodGet {
		if op == "archive" {
			run, ok := parseUUIDOrBadRequest(w, r.URL.Query().Get("run_id"), "run_id")
			if !ok {
				return
			}
			rows, err := h.Queries.ListDemandArchive(ctx, db.ListDemandArchiveParams{WorkspaceID: ws, IssueID: issue.ID, RunID: run, ManifestDigest: r.URL.Query().Get("manifest_digest")})
			if err != nil {
				demandFailure(w, err)
				return
			}
			writeJSON(w, 200, rows)
			return
		}
		data, err := h.TaskService.GetDemand(ctx, ws, issue.ID)
		if errors.Is(err, pgx.ErrNoRows) {
			if !launch {
				writeError(w, 404, "demand workspace disabled")
				return
			}
			writeJSON(w, 200, nil)
			return
		}
		if err != nil {
			demandFailure(w, err)
			return
		}
		writeJSON(w, 200, data)
		return
	}
	actor, _ := h.resolveActor(r, requestUserID(r), uuidToString(ws))
	if actor != "member" || member.Role == "guest" || isTaskTokenRequest(r) {
		demandFailure(w, service.ErrDemandForbidden)
		return
	}
	var req service.DemandRequest
	if !decodeDemand(w, r, &req) {
		return
	}
	data, err := h.TaskService.ChangeDemand(ctx, issue, member.UserID, op, req, demandPreview(ws))
	if err != nil {
		demandFailure(w, err)
		return
	}
	status := 200
	if op == "start" {
		status = 202
	}
	writeJSON(w, status, data)
}

func (h *Handler) ReportDemand(w http.ResponseWriter, r *http.Request) {
	if isTaskTokenRequest(r) {
		demandFailure(w, service.ErrDemandForbidden)
		return
	}
	task, ws, ok := h.requireDaemonTaskAccessWithWorkspace(w, r, chi.URLParam(r, "taskId"))
	if !ok {
		return
	}
	var report protocol.DemandReport
	if !decodeDemand(w, r, &report) {
		return
	}
	if !task.IssueID.Valid || report.TaskID != uuidToString(task.ID) {
		demandFailure(w, service.ErrDemandConflict)
		return
	}
	rt, err := h.Queries.GetAgentRuntime(r.Context(), task.RuntimeID)
	if err != nil || !rt.DaemonID.Valid || uuidToString(rt.WorkspaceID) != ws {
		demandFailure(w, service.ErrDemandForbidden)
		return
	}
	if err = h.TaskService.ReportDemand(r.Context(), rt.WorkspaceID, rt.DaemonID.String, report); err != nil {
		demandFailure(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

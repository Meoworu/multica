package handler

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/service"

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
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err != nil || rejectDuplicateJSONKeys(data) != nil || dec.Decode(v) != nil {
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
	if op == "history" || op == "access-event" {
		cursor := int64(0)
		var input struct {
			Reason string `json:"reason"`
			ID     string `json:"id"`
		}
		if op == "access-event" {
			if !decodeDemand(w, r, &input) {
				return
			}
			if input.Reason == "" {
				demandFailure(w, service.ErrDemandInvalid)
				return
			}
		} else if raw := r.URL.Query().Get("before"); raw != "" {
			n, e := strconv.ParseInt(raw, 10, 64)
			if e != nil || n < 1 {
				demandFailure(w, service.ErrDemandInvalid)
				return
			}
			cursor = n
		}
		items, e := h.TaskService.ConfirmationHistory(ctx, ws, issue.ID, member.UserID, roleAllowed(member.Role, "owner", "admin"), cursor, input.Reason, input.ID)
		if e != nil {
			demandFailure(w, e)
			return
		}
		writeJSON(w, 200, items)
		return
	}
	if r.Method == http.MethodGet {
		if op == "entry" {
			data, err := h.TaskService.GeneralEntry(ctx, issue, member.UserID)
			if err != nil {
				demandFailure(w, err)
				return
			}
			writeJSON(w, 200, data)
			return
		}
		data, err := h.TaskService.GetDemand(ctx, ws, issue.ID, member.UserID)
		if errors.Is(err, pgx.ErrNoRows) {
			writeJSON(w, 200, nil)
			return
		}
		if err != nil {
			demandFailure(w, err)
			return
		}
		writeJSON(w, 200, demandClientView(data, r.Header.Get("X-Multica-Interaction")))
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
	if req.Entry != "" && req.Entry != "direct" && req.Entry != "general" {
		demandFailure(w, service.ErrDemandInvalid)
		return
	}
	req.Interaction = r.Header.Get("X-Multica-Interaction") == protocol.InteractionCapability
	var data json.RawMessage
	var err error
	if req.Entry != "general" && (op == "start" || op == "edit" || op == "redevelop" || op == "resume" && req.Choice == "") {
		data, err = h.TaskService.RequestDevelopment(ctx, issue, member.UserID, op, req)
		if err == nil {
			h.notifyDevelopment(r, issue)
		}
	} else {
		data, err = h.TaskService.ChangeDemand(ctx, issue, member.UserID, op, req)
	}
	if err != nil {
		demandFailure(w, err)
		return
	}
	status := 200
	if op == "start" && req.Entry != "general" {
		status = 202
	}
	writeJSON(w, status, demandClientView(data, r.Header.Get("X-Multica-Interaction")))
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
	report.AppVersion = h.cfg.ServerVersion
	report.DaemonVersion = r.Header.Get("X-Client-Version")
	if err = h.TaskService.ReportDemand(r.Context(), rt.WorkspaceID, rt.DaemonID.String, report); err != nil {
		demandFailure(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// Legacy clients cannot submit the versioned decisions. Preserve progress and
// hide all actionable data, including a stale task's decision identifiers.
func demandClientView(raw json.RawMessage, capability string) json.RawMessage {
	if capability == protocol.InteractionCapability {
		return raw
	}
	var view map[string]json.RawMessage
	var state struct {
		Interaction bool `json:"interaction"`
	}
	if json.Unmarshal(raw, &view) != nil || json.Unmarshal(view["state"], &state) != nil || !state.Interaction {
		return raw
	}
	view["can_answer"] = json.RawMessage("false")
	view["status"] = json.RawMessage(`"blocked"`)
	view["blocked_reason"] = json.RawMessage(`"请升级本地应用后继续 / Update Multica to continue"`)
	view["state"] = json.RawMessage(`{"interaction":true,"upgrade_required":true}`)
	data, _ := json.Marshal(view)
	return data
}

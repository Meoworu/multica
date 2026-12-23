package handler

import (
	"encoding/json"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"net/http"
	"os"
	"path"
	"strings"
)

func (h *Handler) IssueQuestions(w http.ResponseWriter, r *http.Request) {
	issue, ok := h.loadIssueForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	ws := uuidToString(issue.WorkspaceID)
	if ctxWorkspaceID(r.Context()) != ws {
		writeError(w, 404, "issue not found")
		return
	}
	member, ok := h.requireWorkspaceMember(w, r, ws, "issue not found")
	if !ok {
		return
	}
	actor := member.UserID
	if member.Role == "guest" {
		actor = pgtype.UUID{}
	}
	if r.Method == http.MethodPost {
		if !actor.Valid || os.Getenv("MULTICA_LOCAL_MODE") != "1" || isMachineCredentialActor(r) || isTaskTokenRequest(r) || r.Header.Get("X-Agent-ID") != "" {
			writeError(w, 403, "forbidden")
			return
		}
		id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "questionID"), "question")
		if !ok {
			return
		}
		if path.Base(r.URL.Path) == "answer" {
			var comment, owner pgtype.UUID
			if err := h.DB.QueryRow(r.Context(), `SELECT comment_id,actor_id FROM issue_question WHERE workspace_id=$1 AND issue_id=$2 AND id=$3 AND kind='coordinator'`, issue.WorkspaceID, issue.ID, id).Scan(&comment, &owner); err != nil {
				writeError(w, 404, "question not found")
				return
			}
			if actor != owner {
				writeError(w, 403, "forbidden")
				return
			}
			h.answerCommentQuestion(w, r, id, comment)
			return
		}
		if path.Base(r.URL.Path) == "ui-action" {
			var a protocol.UIAction
			if !decodeDemand(w, r, &a) {
				return
			}
			data, err := h.TaskService.GetDemand(r.Context(), issue.WorkspaceID, issue.ID, actor)
			if err != nil {
				demandFailure(w, err)
				return
			}
			var d struct {
				ID  string `json:"id"`
				Run string `json:"run_id"`
			}
			if json.Unmarshal(data, &d) != nil {
				writeError(w, 409, "missing session")
				return
			}
			_, err = h.TaskService.ChangeDemand(r.Context(), issue, actor, "decision", service.DemandRequest{UI: &a, QuestionID: id.String(), Interaction: true, RequestID: a.ReplyID, ReplyID: a.ReplyID, Revision: a.Revision, DemandID: d.ID, RunID: d.Run, Choice: "ui:" + a.Action, Selected: a.Cases, ReportDigest: a.Report, Digest: a.Session, Round: a.Round, Phase: a.Step})
			if err != nil {
				demandFailure(w, err)
				return
			}
			writeJSON(w, 200, map[string]bool{"saved": true})
			return
		}
		var req protocol.QuestionRetry
		if !decodeDemand(w, r, &req) {
			return
		}
		handled, err := h.retryStagedQuestion(r, issue, id, actor, req)
		if !handled && err == nil {
			err = h.TaskService.RetryExecution(r.Context(), issue, id, actor, req)
		}
		if err != nil {
			demandFailure(w, err)
			return
		}
	}
	v := r.URL.Query()
	p := db.ListIssueQuestionsParams{WorkspaceID: issue.WorkspaceID, IssueID: issue.ID, Question: v.Get("question_id"), KeyFilter: v.Get("ask_key")}
	for key, dest := range map[string]*pgtype.UUID{"run_id": &p.Run, "before": &p.BeforeID} {
		if raw := v.Get(key); raw != "" {
			*dest, ok = parseUUIDOrBadRequest(w, raw, key)
			if !ok {
				return
			}
		}
	}
	if raw := v.Get("comment_ids"); raw != "" {
		ids := strings.Split(raw, ",")
		if len(ids) > 100 {
			writeError(w, 400, "too many comments")
			return
		}
		for _, id := range ids {
			cid, ok := parseUUIDOrBadRequest(w, id, "comment_id")
			if !ok {
				return
			}
			p.Comments = append(p.Comments, cid)
		}
	}
	page, err := h.TaskService.QuestionPage(r.Context(), p, actor)
	if err != nil {
		demandFailure(w, err)
		return
	}
	writeJSON(w, 200, page)
}

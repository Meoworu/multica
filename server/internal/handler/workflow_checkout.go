package handler

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/middleware"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type checkoutInput struct {
	Resource string `json:"resource_id"`
	Branch   string `json:"branch"`
}

func (h *Handler) resolveCheckout(w http.ResponseWriter, r *http.Request, ws, project pgtype.UUID, input *checkoutInput) (*protocol.WorkflowCheckout, bool) {
	if input == nil {
		return nil, true
	}
	if os.Getenv("MULTICA_LOCAL_MODE") != "1" || isMachineCredentialActor(r) || isTaskTokenRequest(r) || middleware.IsPersonalAccessToken(r.Context()) || r.Header.Get("X-Agent-ID") != "" {
		writeError(w, http.StatusForbidden, "local checkout requires a workspace member")
		return nil, false
	}
	member, ok := h.requireWorkspaceMember(w, r, uuidToString(ws), "workspace not found")
	if !ok {
		return nil, false
	}
	if member.Role == "guest" {
		writeError(w, http.StatusForbidden, "guests cannot select a local checkout")
		return nil, false
	}
	id, ok := parseUUIDOrBadRequest(w, input.Resource, "checkout.resource_id")
	if !ok {
		return nil, false
	}
	resource, err := h.Queries.GetProjectResourceInWorkspace(r.Context(), db.GetProjectResourceInWorkspaceParams{WorkspaceID: ws, ID: id})
	var ref localDirectoryRef
	if err != nil || !project.Valid || resource.ProjectID != project || resource.ResourceType != "local_directory" || json.Unmarshal(resource.ResourceRef, &ref) != nil || ref.DaemonID == "" {
		writeError(w, http.StatusBadRequest, "select a local directory from this project")
		return nil, false
	}
	branch := strings.TrimSpace(input.Branch)
	if branch == "" {
		writeError(w, http.StatusBadRequest, "missing checkout branch")
		return nil, false
	}
	return &protocol.WorkflowCheckout{Project: project.String(), Resource: id.String(), Device: ref.DaemonID, Branch: branch}, true
}

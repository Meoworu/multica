package handler

import (
	"errors"
	"net/http"
	"os"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/skill"
)

// requireResourceAdmin runs after Auth. Recheck membership for each operation,
// including evaluations resumed after the user chose a runtime.
func (h *Handler) requireResourceAdmin(w http.ResponseWriter, r *http.Request) (workspaceID, userID pgtype.UUID, ok bool) {
	if os.Getenv("MULTICA_LOCAL_MODE") != "1" {
		writeResourceError(w, http.StatusNotFound, "not_found")
		return
	}
	user := requestUserID(r)
	if user == "" || isMachineCredentialActor(r) || middleware.IsPersonalAccessToken(r.Context()) || r.Header.Get("X-Agent-ID") != "" {
		writeResourceError(w, http.StatusForbidden, "forbidden")
		return
	}
	workspace := r.Header.Get("X-Workspace-ID")
	if current := ctxWorkspaceID(r.Context()); current != "" && current != workspace {
		writeResourceError(w, http.StatusForbidden, "forbidden")
		return
	}
	workspaceID, ok = parseUUIDOrBadRequest(w, workspace, "workspace_id")
	if !ok {
		return
	}
	userID, ok = parseUUIDOrBadRequest(w, user, "user_id")
	if !ok {
		return
	}
	member, err := h.getWorkspaceMember(r.Context(), user, workspace)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		writeResourceError(w, http.StatusInternalServerError, "internal")
		return pgtype.UUID{}, pgtype.UUID{}, false
	}
	if err != nil || !roleAllowed(member.Role, "owner", "admin") {
		writeResourceError(w, http.StatusForbidden, "forbidden")
		return pgtype.UUID{}, pgtype.UUID{}, false
	}
	return workspaceID, userID, true
}

// Never include raw Git diagnostics, request fields or database errors.
var resourceErrors = map[string]struct{ reason, recovery string }{
	"forbidden":                {"Resource access denied", "Sign in as a workspace administrator."},
	"not_found":                {"Resource not found", "Refresh the subscription list in Multica Local."},
	"resource_binding_invalid": {"Resource binding unavailable", "Restore the original resource and its name or resolve its ownership before retrying."},
	"conflict":                 {"The candidate or local resource changed", "Check for updates and review the new differences."},
	"digest_mismatch":          {"Resource file digest mismatch", "Check the file and its SHA-256 entry in the manifest, then retry."},
	"invalid_package":          {"Invalid resource package", "Check the manifest, file digests and resource references."},
	"invalid_source":           {"Invalid Git source", "Check the repository, branch and directory."},
	"internal":                 {"Resource operation failed", "Refresh the subscription list and retry."},
}

func writeResourceError(w http.ResponseWriter, status int, code string) {
	writeResourcePathError(w, status, code, "")
}

func writeResourcePathError(w http.ResponseWriter, status int, code, path string) {
	detail, ok := resourceErrors[code]
	if !ok {
		code = "internal"
		detail = resourceErrors[code]
	}
	body := map[string]string{"code": code, "error": detail.reason, "reason": detail.reason, "recovery": detail.recovery}
	if skill.IsSafeFilePath(path) && !strings.ContainsAny(path, ":@?#%=") && strings.IndexFunc(path, unicode.IsControl) < 0 {
		body["path"] = path
	}
	writeJSON(w, status, body)
}

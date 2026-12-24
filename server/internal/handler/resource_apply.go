package handler

import (
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func (h *Handler) applyResourceUpdate(w http.ResponseWriter, r *http.Request, tx pgx.Tx, s db.ResourceSubscription, current db.ResourceInstall, user, op pgtype.UUID, source resourceRequest, req resourceCandidate, p *service.ResourcePackage, rt db.AgentRuntime) {
	ctx := r.Context()

	diff, err := service.ResourceChanges(current.Manifest, p)
	if err != nil {
		resourceFailure(w, err)
		return
	}
	if source.Branch != s.Branch {
		if current.ManifestSha256 == req.Digest {
			diff = nil
		}
		diff = append([]string{"Git · " + s.Branch + " → " + source.Branch}, diff...)
	}
	local, err := service.ReadLocalResources(ctx, tx, s.WorkspaceID, current, p)
	if err != nil {
		var binding service.ResourceBindingError
		if errors.As(err, &binding) {
			if e := finishCheck(ctx, tx, s.WorkspaceID, op, req.Commit, resourceResponse{"state": "failed", "code": "resource_binding_invalid"}); e != nil {
				resourceFailure(w, e)
				return
			}
			h.publishResourceCheck(s.WorkspaceID, user)
			writeResourcePathError(w, 409, "resource_binding_invalid", string(binding))
			return
		}
		resourceFailure(w, err)
		return
	}
	if req.Decision != "" && req.LocalDigest != local.Hash {
		writeResourceError(w, 409, "conflict")
		return
	}
	req.LocalDigest = local.Hash
	upstream, err := p.UpstreamObjects(local)
	if err != nil {
		resourceFailure(w, err)
		return
	}
	conflicts, err := local.Merge(ctx, tx, s.WorkspaceID, current, p, req.Decision == "apply")
	if err != nil {
		resourceFailure(w, err)
		return
	}
	confirm := len(conflicts) > 0 || (!source.Automatic && !source.Restore)
	for _, path := range conflicts {
		if !slices.Contains(diff, path) {
			diff = append(diff, path)
		}
	}
	if confirm && req.Decision == "" {
		details, err := resourceWorkflowChanges(ctx, db.New(tx), s.WorkspaceID, p, local.Objects)
		if err != nil {
			resourceFailure(w, err)
			return
		}
		diff = append(diff, details...)
		req.Candidate = uuid.NewString()
		response := resourceResponse{"state": "pending", "operation_id": op, "subscription_id": s.ID, "revision": s.Revision, "candidate_id": req.Candidate, "manifest_sha256": req.Digest, "git_commit": req.Commit, "changes": diff}
		if source.Branch != s.Branch {
			response["branch"] = source.Branch
		}
		_, err = tx.Exec(ctx, `UPDATE resource_check SET state='pending',source=$7,candidate=$3,result=$4,candidate_commit=$5,manifest_sha256=$6 WHERE workspace_id=$1 AND id=$2`, s.WorkspaceID, op, req, response, req.Commit, req.Digest, source)
		if err == nil {
			err = tx.Commit(ctx)
		}
		if err != nil {
			resourceFailure(w, err)
			return
		}
		h.publishResourceCheck(s.WorkspaceID, user)
		writeJSON(w, 200, response)
		return
	}
	changed := map[pgtype.UUID]struct{}{}
	response := resourceResponse{"state": "applied", "subscription_id": s.ID, "revision": s.Revision + 1}
	if req.Decision == "keep" && source.Branch != s.Branch {
		// Clients that only know the update preview send keep instead of cancel.
		response = resourceResponse{"state": "cancelled", "subscription_id": s.ID, "revision": s.Revision}
	} else if req.Decision == "keep" {
		_, err = tx.Exec(ctx, `UPDATE resource_subscription SET revision=revision+1,auto_update=false,authorized_by=$3,removed_at=NULL,checked_at=now(),check_result='idle' WHERE workspace_id=$1 AND id=$2`, s.WorkspaceID, s.ID, user)
	} else {
		if len(p.Warnings) > 0 {
			response["reason"] = strings.Join(p.Warnings, " · ")
		}
		var objects []service.ResourceObject
		objects, err = h.syncResourceObjects(ctx, tx, s.WorkspaceID, user, rt, p, local.Objects, s.ID, changed)
		install := resourceID()
		if err == nil {
			err = service.RecordResourceInstall(ctx, tx, s.WorkspaceID, s.ID, install, req.Commit, req.Manifest, p, objects, upstream)
		}
		if err == nil {
			_, err = tx.Exec(ctx, `UPDATE resource_subscription SET revision=revision+1,branch=$8,current_install_id=$3,authorized_by=$4,removed_at=NULL,auto_update=$5,runtime_id=$6,observed_commit=$7,checked_at=now(),check_result='applied' WHERE workspace_id=$1 AND id=$2`, s.WorkspaceID, s.ID, install, user, source.Auto, rt.ID, req.Commit, source.Branch)
		}
	}
	if err == nil {
		err = finishCheck(ctx, tx, s.WorkspaceID, op, req.Commit, response)
	}
	if err != nil {
		resourceFailure(w, err)
		return
	}
	for runtimeID := range changed {
		h.TaskService.NotifyRuntimeCapacityChanged(runtimeID)
	}
	if len(p.Workflows) > 0 && response["state"] == "applied" {
		h.publishIssueWorkflowChanged(uuidToString(s.WorkspaceID), db.Member{UserID: user}, "updated")
		h.publishIssueStatusChanged(uuidToString(s.WorkspaceID), db.Member{UserID: user}, "updated")
	}
	h.publish("resource_subscription:updated", uuidToString(s.WorkspaceID), "user", uuidToString(user), response)
	writeJSON(w, 200, response)
}

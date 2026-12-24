package handler

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func (h *Handler) prepareUpdate(w http.ResponseWriter, r *http.Request, ws, user pgtype.UUID, req resourceRequest, restore bool) {
	id, ok := parseUUIDOrBadRequest(w, req.Subscription, "subscription_id")
	if !ok {
		return
	}
	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		resourceFailure(w, err)
		return
	}
	defer tx.Rollback(ctx)
	s, err := service.LockCurrentResource(ctx, tx, ws, user, id, req.Revision, req.Automatic, restore)
	if err != nil {
		resourceFailure(w, err)
		return
	}
	target := service.ResourceSource{Repository: s.Repository, Branch: s.Branch, Directory: s.Directory}
	if req.Branch != "" && req.Branch != s.Branch {
		target.Branch = req.Branch
		if _, err := service.NormalizeResourceSource(target); err != nil || req.Automatic || restore {
			writeResourceError(w, 422, "invalid_source")
			return
		}
		var duplicate bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM resource_subscription WHERE workspace_id=$1 AND repository=$2 AND branch=$3 AND directory=$4)`, ws, s.Repository, target.Branch, s.Directory).Scan(&duplicate); err != nil {
			resourceFailure(w, err)
			return
		}
		if duplicate {
			writeResourceError(w, 409, "conflict")
			return
		}
	}
	req.ResourceSource = target
	req.Runtime = uuidToString(s.RuntimeID)
	req.Restore = restore
	if !restore {
		req.Auto = s.AutoUpdate
	}
	q := db.New(tx)
	if err = q.ExpireResourceChecks(ctx, ws); err != nil {
		resourceFailure(w, err)
		return
	}
	if _, err = tx.Exec(ctx, `UPDATE resource_check SET state='cancelled',candidate=NULL WHERE workspace_id=$1 AND subscription_id=$2 AND revision<>$3 AND state IN ('checking','runtime','pending')`, ws, id, s.Revision); err != nil {
		resourceFailure(w, err)
		return
	}
	if !req.Automatic {
		if err = q.CancelResourceChecks(ctx, db.CancelResourceChecksParams{SubscriptionID: id, WorkspaceID: ws}); err != nil {
			resourceFailure(w, err)
			return
		}
	}
	op, err := q.StartResourceCheck(ctx, db.StartResourceCheckParams{WorkspaceID: ws, ActorID: user, SubscriptionID: id, Source: resourceMetadata(req), Revision: s.Revision})
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		resourceFailure(w, err)
		return
	}
	writeJSON(w, 200, resourceResponse{"state": "prepared", "operation_id": op, "subscription_id": id, "revision": s.Revision, "repository": s.Repository, "branch": target.Branch, "directory": s.Directory})
}

func (h *Handler) ChangeResourceSubscription(w http.ResponseWriter, r *http.Request) {
	ws, user, ok := h.requireResourceAdmin(w, r)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "id")
	if !ok {
		return
	}
	var req resourceRequest
	if !decodeResource(w, r, &req) {
		return
	}
	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		resourceFailure(w, err)
		return
	}
	defer tx.Rollback(ctx)
	s, err := service.LockCurrentResource(ctx, tx, ws, user, id, req.Revision, false, false)
	if err != nil {
		resourceFailure(w, err)
		return
	}
	q := db.New(tx)
	state := "applied"
	if r.Method == http.MethodDelete {
		state = "removed"
		_, err = q.RemoveResourceSubscription(ctx, db.RemoveResourceSubscriptionParams{WorkspaceID: ws, ID: id, Revision: s.Revision})
	} else {
		_, err = q.SetResourceAutoUpdate(ctx, db.SetResourceAutoUpdateParams{WorkspaceID: ws, ID: id, Revision: s.Revision, AutoUpdate: req.Auto})
	}
	if err == nil {
		err = q.CancelResourceChecks(ctx, db.CancelResourceChecksParams{SubscriptionID: id, WorkspaceID: ws})
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		resourceFailure(w, err)
		return
	}
	result := resourceResponse{"state": state, "subscription_id": id, "revision": s.Revision + 1}
	h.publish("resource_subscription:updated", uuidToString(ws), "user", uuidToString(user), result)
	writeJSON(w, 200, result)
}

func (h *Handler) publishResourceCheck(ws, user pgtype.UUID) {
	h.publish("resource_subscription:updated", uuidToString(ws), "user", uuidToString(user), resourceResponse{})
}

func finishCheck(ctx context.Context, tx pgx.Tx, ws, id pgtype.UUID, commit string, result resourceResponse) error {
	_, err := tx.Exec(ctx, `WITH finished AS (
 UPDATE resource_check SET state=$3,result=$4,candidate=NULL WHERE workspace_id=$1 AND id=$2 RETURNING subscription_id,revision,source->>'branch' AS branch)
 UPDATE resource_subscription s SET check_result=COALESCE($4::jsonb->>'code',$3),checked_at=now(),observed_commit=COALESCE(NULLIF($5,''),s.observed_commit)
 FROM finished WHERE s.workspace_id=$1 AND s.id=finished.subscription_id AND s.revision=finished.revision AND s.branch=finished.branch`, ws, id, result["state"], result, commit)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Preview the same aliases used by installation without seeding the catalog.
func resourceWorkflowChanges(ctx context.Context, q *db.Queries, ws pgtype.UUID, p *service.ResourcePackage, old []service.ResourceObject) ([]string, error) {
	previous := map[string]bool{}
	for _, o := range old {
		if o.Kind == "workflow" {
			previous[o.Key] = true
		}
	}
	if len(p.Workflows)+len(previous) == 0 {
		return nil, nil
	}
	entries, err := q.ListIssueStatusEntries(ctx, db.ListIssueStatusEntriesParams{WorkspaceID: ws})
	if err != nil {
		return nil, err
	}
	var changes []string
	for _, key := range slices.Sorted(maps.Keys(p.Workflows)) {
		w := p.Workflows[key]
		action := "+"
		if previous[key] {
			action = "↻"
		}
		delete(previous, key)
		changes = append(changes, action+" "+w.Name+" · "+w.Version)
		for _, step := range w.Steps {
			name := step.StatusKey
			marker := "="
			if status := step.NewStatus; status != nil {
				name = strings.TrimSpace(status.Name)
				marker = "+"
				for _, existing := range entries {
					if strings.EqualFold(existing.Name, name) {
						marker = "="
						if existing.Category != status.Category {
							marker = "! " + existing.Category + " → " + status.Category
						}
						break
					}
				}
			}
			if step.Handler != nil {
				name += " → " + step.Handler.Name
			}
			changes = append(changes, marker+" "+key+"/"+step.StatusKey+" · "+name)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(previous)) {
		changes = append(changes, "− workflows/"+key+".json")
	}
	return changes, nil
}

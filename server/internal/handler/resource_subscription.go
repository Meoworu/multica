package handler

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type resourceRequest struct {
	service.ResourceSource
	Restore      bool   `json:"restore,omitempty"`
	Trusted      bool   `json:"trusted"`
	Auto         bool   `json:"auto_update"`
	Runtime      string `json:"runtime_id,omitempty"`
	Subscription string `json:"subscription_id,omitempty"`
	Revision     int64  `json:"revision,omitempty"`
	Automatic    bool   `json:"automatic,omitempty"`
}
type resourceCandidate struct {
	LocalDigest string                 `json:"local_digest"`
	Operation   string                 `json:"operation_id"`
	Candidate   string                 `json:"candidate_id"`
	Runtime     string                 `json:"runtime_id"`
	Commit      string                 `json:"git_commit"`
	Digest      string                 `json:"manifest_sha256"`
	Manifest    []byte                 `json:"manifest"`
	Files       []service.ResourceFile `json:"files"`
	Code        string                 `json:"code"`
	Decision    string                 `json:"decision"`
	Revision    int64                  `json:"revision"`
}
type resourceResponse map[string]any

func resourceID() pgtype.UUID { return pgtype.UUID{Bytes: uuid.New(), Valid: true} }
func resourceFailure(w http.ResponseWriter, err error) {
	var path service.ResourcePathError
	if errors.As(err, &path) {
		writeResourcePathError(w, 409, "conflict", string(path))
		return
	}
	var pgErr *pgconn.PgError
	if errors.Is(err, pgx.ErrNoRows) || errors.As(err, &pgErr) && (pgErr.Code == "23505" || pgErr.Code == "55P03" || pgErr.Code == "40001") {
		writeResourceError(w, 409, "conflict")
		return
	}
	writeResourceError(w, 500, "internal")
}
func decodeResource(w http.ResponseWriter, r *http.Request, target any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<20)).Decode(target); err != nil {
		writeResourceError(w, 422, "invalid_package")
		return false
	}
	return true
}

func (h *Handler) ListResourceSubscriptions(w http.ResponseWriter, r *http.Request) {
	ws, user, ok := h.requireResourceAdmin(w, r)
	if !ok {
		return
	}
	var id pgtype.UUID
	if val := chi.URLParam(r, "id"); val != "" {
		id, ok = parseUUIDOrBadRequest(w, val, "id")
		if !ok {
			return
		}
	}
	rows, err := h.DB.Query(r.Context(), `SELECT s.id,s.repository,s.branch,s.directory,s.auto_update,s.runtime_id,s.revision,s.checked_at,s.check_result,i.git_commit,i.manifest_sha256,i.manifest->>'qspecVersion',sn.resources->'bindings',s.authorized_by,
 CASE WHEN $2::uuid IS NOT NULL THEN (
  SELECT jsonb_object_agg(w.id::text, w.entries) FROM (
   SELECT wf.id, jsonb_agg(jsonb_build_object('role', mapping.key, 'agent_id', ab.object_id, 'name', COALESCE(a.name,'')) ORDER BY mapping.key) entries
   FROM resource_binding b
   JOIN issue_workflow wf ON wf.workspace_id=b.workspace_id AND wf.id=b.object_id
   CROSS JOIN LATERAL jsonb_each_text(b.upstream->'roles') mapping
   JOIN resource_binding ab ON ab.workspace_id=b.workspace_id AND ab.subscription_id=b.subscription_id AND ab.kind='agent' AND ab.package_key=mapping.value AND NOT ab.withdrawn
   LEFT JOIN agent a ON a.workspace_id=b.workspace_id AND a.id=ab.object_id
   WHERE b.workspace_id=s.workspace_id AND b.subscription_id=s.id AND b.kind='workflow' AND NOT b.withdrawn
   GROUP BY wf.id
  ) w
 ) END,
 (SELECT c.result FROM resource_check c WHERE c.workspace_id=s.workspace_id AND c.actor_id=$3 AND c.subscription_id=s.id AND c.state IN ('runtime','pending') AND c.expires_at>now() AND c.revision=s.revision LIMIT 1)
 FROM resource_subscription s JOIN resource_install i ON (i.workspace_id,i.subscription_id,i.id)=(s.workspace_id,s.id,s.current_install_id)
 JOIN resource_snapshot sn ON (sn.workspace_id,sn.subscription_id,sn.id)=(s.workspace_id,s.id,i.snapshot_id)
 WHERE s.workspace_id=$1 AND s.removed_at IS NULL AND ($2::uuid IS NULL OR s.id=$2) ORDER BY s.repository,s.branch,s.directory`, ws, id, user)
	if err != nil {
		resourceFailure(w, err)
		return
	}
	defer rows.Close()
	list := []resourceResponse{}
	for rows.Next() {
		var s db.ResourceSubscription
		var commit, digest string
		var version *string
		var pending json.RawMessage
		var roles map[string]json.RawMessage
		var objects []service.ResourceObject
		if err = rows.Scan(&s.ID, &s.Repository, &s.Branch, &s.Directory, &s.AutoUpdate, &s.RuntimeID, &s.Revision, &s.CheckedAt, &s.CheckResult, &commit, &digest, &version, &objects, &s.AuthorizedBy, &roles, &pending); err != nil {
			resourceFailure(w, err)
			return
		}
		counts := map[string]int{}
		for i, o := range objects {
			counts[o.Kind+"s"]++
			objects[i].Value = nil
		}
		name := strings.TrimSuffix(s.Repository[strings.LastIndex(s.Repository, "/")+1:], ".git")
		card := resourceResponse{"authorized": s.AuthorizedBy == user, "pending": pending, "id": s.ID, "revision": s.Revision, "repository": s.Repository, "name": name, "branch": s.Branch, "directory": s.Directory, "auto_update": s.AutoUpdate, "runtime_id": s.RuntimeID, "checked_at": s.CheckedAt, "check_result": s.CheckResult, "version": version, "git_commit": commit, "manifest_sha256": digest, "counts": counts}
		if id.Valid {
			card["resources"] = objects
			card["workflow_roles"] = roles
		}
		list = append(list, card)
	}
	if rows.Err() != nil {
		resourceFailure(w, rows.Err())
		return
	}
	if id.Valid {
		if len(list) == 0 {
			writeResourceError(w, 404, "not_found")
			return
		}
		writeJSON(w, 200, list[0])
		return
	}
	writeJSON(w, 200, list)
}

func (h *Handler) PrepareResourceSubscription(w http.ResponseWriter, r *http.Request) {
	ws, user, ok := h.requireResourceAdmin(w, r)
	if !ok {
		return
	}
	var req resourceRequest
	if !decodeResource(w, r, &req) {
		return
	}
	ctx := r.Context()
	if req.Subscription != "" {
		h.prepareUpdate(w, r, ws, user, req, false)
		return
	}
	req.Restore = false
	req.Automatic = false
	req.Revision = 0
	source, err := service.NormalizeResourceSource(req.ResourceSource)
	if err != nil || !req.Trusted {
		writeResourceError(w, 422, "invalid_source")
		return
	}
	req.ResourceSource = source
	existing, err := h.Queries.FindResourceSource(ctx, db.FindResourceSourceParams{WorkspaceID: ws, Repository: req.Repository, Branch: req.Branch, Directory: req.Directory})
	if err == nil {
		if existing.RemovedAt.Valid {
			req.Subscription = uuidToString(existing.ID)
			req.Revision = existing.Revision
			h.prepareUpdate(w, r, ws, user, req, true)
			return
		}
		writeJSON(w, 200, resourceResponse{"state": "duplicate", "subscription_id": existing.ID})
		return
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		resourceFailure(w, err)
		return
	}
	var operation pgtype.UUID
	err = h.DB.QueryRow(ctx, `INSERT INTO resource_check(workspace_id,actor_id,source,revision,state,expires_at) VALUES($1,$2,$3,0,'checking',now()+interval '15 minutes') RETURNING id`, ws, user, req).Scan(&operation)
	if err != nil {
		resourceFailure(w, err)
		return
	}
	writeJSON(w, 200, resourceResponse{"state": "prepared", "operation_id": operation})
}

func (h *Handler) ResourceResult(w http.ResponseWriter, r *http.Request) {
	ws, user, ok := h.requireResourceAdmin(w, r)
	if !ok {
		return
	}
	var req resourceCandidate
	if !decodeResource(w, r, &req) {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, req.Operation, "operation_id")
	if !ok {
		return
	}
	state := "failed"
	if req.Code == "cancelled" {
		state = "cancelled"
	}
	result := state
	if req.Code == "git_failed" || req.Code == "source_changed" {
		result = req.Code
	}
	_, err := h.DB.Exec(r.Context(), `WITH ended AS (UPDATE resource_check SET state=$4,candidate=NULL WHERE id=$1 AND workspace_id=$2 AND actor_id=$3 AND state IN ('checking','runtime','pending') RETURNING subscription_id,revision,source->>'branch' AS branch)
UPDATE resource_subscription s SET check_result=$5,checked_at=now() FROM ended e WHERE s.workspace_id=$2 AND s.id=e.subscription_id AND s.revision=e.revision AND s.branch=e.branch`, id, ws, user, state, result)
	if err != nil {
		resourceFailure(w, err)
		return
	}
	h.publishResourceCheck(ws, user)
	writeJSON(w, 200, resourceResponse{"state": state})
}

var resourceCommit = regexp.MustCompile("^[0-9a-f]{40}([0-9a-f]{24})?$")

func (h *Handler) EvaluateResourceSubscription(w http.ResponseWriter, r *http.Request) {
	ws, user, ok := h.requireResourceAdmin(w, r)
	if !ok {
		return
	}
	var req resourceCandidate
	if !decodeResource(w, r, &req) {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, req.Operation, "operation_id")
	if !ok {
		return
	}
	ctx := r.Context()
	var source resourceRequest
	var state string
	var saved, result []byte
	var expires time.Time
	err := h.DB.QueryRow(ctx, `SELECT source,state,candidate,result,expires_at FROM resource_check WHERE workspace_id=$1 AND actor_id=$2 AND id=$3`, ws, user, id).Scan(&source, &state, &saved, &result, &expires)
	if err != nil {
		resourceFailure(w, err)
		return
	}
	if state == "applied" || state == "unchanged" {
		writeJSON(w, 200, json.RawMessage(result))
		return
	}
	if time.Now().After(expires) || state != "checking" && state != "runtime" && state != "pending" {
		writeResourceError(w, 409, "conflict")
		return
	}
	if pathID := chi.URLParam(r, "id"); pathID != "" && pathID != source.Subscription {
		writeResourceError(w, 409, "conflict")
		return
	}
	if state == "checking" && (req.Decision != "" || req.Candidate != "") {
		writeResourceError(w, 409, "conflict")
		return
	}
	if state == "runtime" || state == "pending" {
		var prev resourceCandidate
		if json.Unmarshal(saved, &prev) != nil || prev.Candidate != req.Candidate || prev.Digest != req.Digest || prev.Commit != req.Commit {
			writeResourceError(w, 409, "conflict")
			return
		}
		if state == "pending" {
			if req.Revision != source.Revision || (req.Decision != "apply" && req.Decision != "keep") {
				writeResourceError(w, 409, "conflict")
				return
			}
			prev.Decision = req.Decision
		} else {
			source.Runtime = req.Runtime
		}
		req = prev
	}
	if !resourceCommit.MatchString(req.Commit) {
		writeResourceError(w, 422, "invalid_package")
		return
	}
	// Parse the untrusted payload before taking database locks. Each transition
	// replaces the candidate ID, so a stale parse cannot commit after a new review.
	pkg, parseErr := service.ParseResourcePackage(req.Manifest, req.Files)
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		resourceFailure(w, err)
		return
	}
	defer tx.Rollback(ctx)
	var locked string
	err = tx.QueryRow(ctx, `SELECT state FROM resource_check WHERE workspace_id=$1 AND actor_id=$2 AND id=$3 AND expires_at>now() AND COALESCE(candidate->>'candidate_id','')=$4 FOR UPDATE NOWAIT`, ws, user, id, req.Candidate).Scan(&locked)
	if err != nil {
		resourceFailure(w, err)
		return
	}
	if locked != state {
		writeResourceError(w, 409, "conflict")
		return
	}
	var s db.ResourceSubscription
	var current db.ResourceInstall
	if source.Subscription != "" {
		sid, valid := parseUUIDOrBadRequest(w, source.Subscription, "subscription_id")
		if !valid {
			return
		}
		s, err = service.LockCurrentResource(ctx, tx, ws, user, sid, source.Revision, source.Automatic, source.Restore)
		if err != nil {
			resourceFailure(w, err)
			return
		}
		current, err = db.New(tx).ResourceCurrentInstall(ctx, db.ResourceCurrentInstallParams{WorkspaceID: ws, ID: sid})
		if err != nil {
			resourceFailure(w, err)
			return
		}
		if parseErr == nil && fmt.Sprintf("%x", sha256.Sum256(req.Manifest)) == current.ManifestSha256 && source.Branch == s.Branch && !source.Restore {
			response := resourceResponse{"state": "unchanged", "subscription_id": sid}
			if err = finishCheck(ctx, tx, ws, id, req.Commit, response); err != nil {
				resourceFailure(w, err)
				return
			}
			h.publishResourceCheck(ws, user)
			writeJSON(w, 200, response)
			return
		}
	}
	if parseErr != nil {

		var path service.ResourcePathError
		errors.As(parseErr, &path)
		code := "invalid_package"
		var mismatch service.ResourceDigestError
		if errors.As(parseErr, &mismatch) {
			code = "digest_mismatch"
		}
		if e := finishCheck(ctx, tx, ws, id, req.Commit, resourceResponse{"state": "failed", "code": code}); e != nil {
			resourceFailure(w, e)
			return
		}
		h.publishResourceCheck(ws, user)
		writeResourcePathError(w, 422, code, string(path))
		return
	}
	req.Digest = fmt.Sprintf("%x", sha256.Sum256(req.Manifest))
	var runtime db.AgentRuntime
	if len(pkg.Agents) > 0 {
		options, err := h.resourceRuntimes(r, ws, pkg)
		if err != nil {
			resourceFailure(w, err)
			return
		}
		choices := []resourceResponse{}
		for _, rt := range options {
			name := rt.CustomName.String
			if name == "" {
				name = rt.Provider + " · " + uuidToString(rt.ID)[:8]
			}
			choices = append(choices, resourceResponse{"id": rt.ID, "name": name})
			if uuidToString(rt.ID) == source.Runtime {
				runtime = rt
			}
		}
		if !runtime.ID.Valid {
			req.Candidate = uuid.NewString()
			details, err := resourceWorkflowChanges(ctx, db.New(tx), ws, pkg, nil)
			if err != nil {
				resourceFailure(w, err)
				return
			}
			response := resourceResponse{"changes": details, "state": "runtime", "operation_id": id, "candidate_id": req.Candidate, "manifest_sha256": req.Digest, "git_commit": req.Commit, "runtimes": choices}
			if s.ID.Valid {
				response["subscription_id"] = s.ID
				response["revision"] = s.Revision
				if source.Branch != s.Branch {
					response["branch"] = source.Branch
				}
			}
			_, err = tx.Exec(ctx, `UPDATE resource_check SET state='runtime',candidate=$3,result=$4,candidate_commit=$5,manifest_sha256=$6 WHERE workspace_id=$1 AND id=$2`, ws, id, req, response, req.Commit, req.Digest)
			if err == nil {
				err = tx.Commit(ctx)
			}
			if err != nil {
				resourceFailure(w, err)
				return
			}
			h.publishResourceCheck(ws, user)
			writeJSON(w, 200, response)
			return
		}
	}
	if s.ID.Valid {
		h.applyResourceUpdate(w, r, tx, s, current, user, id, source, req, pkg, runtime)
		return
	}
	sub, install := resourceID(), resourceID()
	_, err = tx.Exec(ctx, `INSERT INTO resource_subscription(id,workspace_id,repository,branch,directory,authorized_by,auto_update,runtime_id,current_install_id,observed_commit,checked_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,now())`, sub, ws, source.Repository, source.Branch, source.Directory, user, source.Auto, runtime.ID, install, req.Commit)
	if err != nil {
		resourceFailure(w, err)
		return
	}
	objects, err := h.syncResourceObjects(ctx, tx, ws, user, runtime, pkg, nil, sub, nil)
	if err == nil {
		err = service.RecordResourceInstall(ctx, tx, ws, sub, install, req.Commit, req.Manifest, pkg, objects, objects)
	}
	response := resourceResponse{"state": "applied", "subscription_id": sub, "revision": 1}
	if len(pkg.Warnings) > 0 {
		response["reason"] = strings.Join(pkg.Warnings, " · ")
	}
	if err == nil {
		_, err = tx.Exec(ctx, `UPDATE resource_check SET state='applied',candidate=NULL,result=$3,subscription_id=$4 WHERE workspace_id=$1 AND id=$2`, ws, id, response, sub)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		resourceFailure(w, err)
		return
	}
	if len(pkg.Workflows) > 0 && response["state"] == "applied" {
		h.publishIssueWorkflowChanged(uuidToString(ws), db.Member{UserID: user}, "created")
		h.publishIssueStatusChanged(uuidToString(ws), db.Member{UserID: user}, "updated")
	}
	h.publish("resource_subscription:updated", uuidToString(ws), "user", uuidToString(user), response)
	writeJSON(w, 200, response)
}

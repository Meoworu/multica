package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

var (
	ErrDemandConflict  = errors.New("demand state conflict")
	ErrDemandForbidden = errors.New("demand access denied")
	ErrDemandInvalid   = errors.New("invalid demand request")
	demandPMO          = regexp.MustCompile(`^(FD|PT|TRAIN)-[0-9]{1,32}$`)
	demandRef          = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_./-]{0,199}$`)
	demandSHA          = regexp.MustCompile(`^([a-f0-9]{40}|[a-f0-9]{64})$`)
	demandDigest       = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

type DemandRequest struct {
	RequestID      string `json:"request_id"`
	Revision       int64  `json:"revision"`
	DemandID       string `json:"demand_id"`
	ResourceID     string `json:"resource_id"`
	RunID          string `json:"run_id"`
	PMO            string `json:"pmo"`
	BranchNumber   string `json:"branch_number"`
	Entry          string `json:"entry"`
	Remote         string `json:"remote"`
	Phase          string `json:"phase"`
	Round          int    `json:"round"`
	CandidateTree  string `json:"candidate_tree"`
	Head           string `json:"head"`
	ReportDigest   string `json:"report_digest"`
	FinalDigest    string `json:"final_digest"`
	PublishScope   string `json:"publish_scope"`
	IncludeHistory bool   `json:"include_history"`
	Choice         string `json:"choice"`
	Action         string `json:"action"`
}

type demandRecord struct {
	ID              pgtype.UUID `json:"id"`
	WorkspaceID     pgtype.UUID `json:"workspace_id"`
	IssueID         pgtype.UUID `json:"issue_id"`
	ProjectID       pgtype.UUID `json:"project_id"`
	ActorID         pgtype.UUID `json:"actor_id"`
	CycleID         pgtype.UUID `json:"cycle_id"`
	ResourceID      pgtype.UUID `json:"resource_id"`
	DaemonID        string      `json:"daemon_id"`
	SubscriptionID  pgtype.UUID `json:"subscription_id"`
	SnapshotID      pgtype.UUID `json:"snapshot_id"`
	WorkflowVersion string      `json:"workflow_version"`
	Preview         bool        `json:"preview"`
	PMO             string      `json:"pmo"`
	RequestedBranch string      `json:"requested_branch"`
	Branch          string      `json:"branch"`
	Remote          string      `json:"remote"`
	BaseSHA         string      `json:"base_sha"`
	RunID           pgtype.UUID `json:"run_id"`
	FeatureRel      string      `json:"feature_rel"`
	Phase           string      `json:"phase"`
	Owner           string      `json:"owner"`
	Status          string      `json:"status"`
	Revision        int64       `json:"revision"`
	TaskID          pgtype.UUID `json:"active_task_id"`
	Epoch           int64       `json:"lease_epoch"`
	BlockedReason   string      `json:"blocked_reason"`
	ResumeStatus    string      `json:"resume_status"`
	Round           int         `json:"round"`
	Attempt         int         `json:"attempt"`
	State           demandState `json:"state"`
}

type demandState struct {
	FileCount         int                      `json:"file_count,omitempty"`
	OriginalApproval  *protocol.DemandApproval `json:"original_approval,omitempty"`
	ClaimRevision     int64                    `json:"claim_revision"`
	Worktree          string                   `json:"worktree"`
	AcceptanceResult  string                   `json:"acceptance_result"`
	ReconfirmedCommit string                   `json:"reconfirmed_commit"`
	Squad             pgtype.UUID              `json:"squad"`
	RoleKey           string                   `json:"role_key"`
	Previous          string                   `json:"previous_phase"`
	ReviewBlocks      int                      `json:"review_blocks"`
	NeedInput         bool                     `json:"needs_input"`
	CandidateTree     string                   `json:"candidate_tree"`
	Head              string                   `json:"head"`
	ReportDigest      string                   `json:"report_digest"`
	FinalDigest       string                   `json:"final_digest"`
	PublishScope      string                   `json:"publish_scope"`
	History           []demandHistory          `json:"history"`
	Receipt           *demandReceipt           `json:"receipt,omitempty"`
	Acceptance        string                   `json:"acceptance"`
	Approval          *protocol.DemandApproval `json:"approval,omitempty"`
	Manifest          string                   `json:"manifest_digest,omitempty"`
	Claimed           bool                     `json:"claimed"`
	Recovering        bool                     `json:"recovering"`
	Entry             string                   `json:"entry"`
}

func (d *demandRecord) view() (json.RawMessage, error) {
	copy := *d
	copy.State.Approval = nil
	copy.State.OriginalApproval = nil
	return json.Marshal(copy)
}

func demandRead(ctx context.Context, tx pgx.Tx, ws, id pgtype.UUID, byIssue, lock bool) (*demandRecord, error) {
	stmt := "SELECT to_jsonb(d) FROM demand_workspace d WHERE workspace_id=$1 AND id=$2"
	if byIssue {
		stmt = "SELECT to_jsonb(d) FROM demand_workspace d WHERE workspace_id=$1 AND issue_id=$2 ORDER BY created_at DESC LIMIT 1"
	}
	if lock {
		stmt += " FOR NO KEY UPDATE"
	}
	var d demandRecord
	if err := tx.QueryRow(ctx, stmt, ws, id).Scan(&d); err != nil {
		return nil, err
	}
	return &d, nil
}

func (d *demandRecord) save(ctx context.Context, tx pgx.Tx) error {
	err := tx.QueryRow(ctx, `UPDATE demand_workspace SET revision=revision+1,updated_at=now(),base_sha=$4,run_id=$5,feature_rel=$6,phase=$7,owner=$8,status=$9,active_task_id=$10,lease_epoch=$11,heartbeat=now(),blocked_reason=$12,resume_status=$13,round=$14,attempt=$15,state=$16,remote=$17 WHERE workspace_id=$1 AND id=$2 AND revision=$3 RETURNING revision`, d.WorkspaceID, d.ID, d.Revision, d.BaseSHA, d.RunID, d.FeatureRel, d.Phase, d.Owner, d.Status, d.TaskID, d.Epoch, d.BlockedReason, d.ResumeStatus, d.Round, d.Attempt, d.State, d.Remote).Scan(&d.Revision)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrDemandConflict
	}
	return err
}

func (s *TaskService) GetDemand(ctx context.Context, ws, issue pgtype.UUID) (json.RawMessage, error) {
	if s.TxStarter == nil || os.Getenv("MULTICA_LOCAL_MODE") != "1" {
		return nil, ErrDemandForbidden
	}
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	d, err := demandRead(ctx, tx, ws, issue, true, false)
	if err != nil {
		return nil, err
	}
	return d.view()
}

func validDemandRef(ref string) bool {
	if !demandRef.MatchString(ref) || strings.Contains(ref, "..") || strings.HasSuffix(ref, ".") {
		return false
	}
	for _, part := range strings.Split(ref, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

func reserveDemand(ctx context.Context, tx pgx.Tx, issue db.Issue, actor pgtype.UUID, r DemandRequest, preview bool) (*demandRecord, error) {
	if r.Remote == "" {
		r.Remote = "origin"
	}
	branch := r.BranchNumber
	if branch == "" {
		branch = r.PMO
	}
	if !demandPMO.MatchString(r.PMO) || !validDemandRef(branch) || strings.EqualFold(branch, "master") || strings.HasPrefix(branch, "refs/") || strings.EqualFold(branch, "HEAD") || (r.Entry != "flash" && r.Entry != "squad") || (r.Remote != "" && (!validDemandRef(r.Remote) || strings.Contains(r.Remote, "/"))) || !issue.ProjectID.Valid {
		return nil, ErrDemandInvalid
	}
	if r.Entry == "squad" && issue.AssigneeType.String != "squad" {
		return nil, ErrDemandInvalid
	}
	d := &demandRecord{ID: dbid.NewV7(), WorkspaceID: issue.WorkspaceID, IssueID: issue.ID, ProjectID: issue.ProjectID, ActorID: actor, Phase: "prepare", Owner: r.Entry, Status: "preparing", PMO: r.PMO, RequestedBranch: r.BranchNumber, Branch: branch, Remote: r.Remote, Round: 1, Attempt: 1, Revision: 1}
	d.State.Entry = r.Entry
	rows, err := tx.Query(ctx, `SELECT id,resource_ref->>'daemon_id' FROM project_resource WHERE workspace_id=$1 AND project_id=$2 AND resource_type='local_directory' AND ($3='' OR id::text=$3)`, d.WorkspaceID, d.ProjectID, r.ResourceID)
	if err != nil {
		return nil, err
	}
	_, err = pgx.CollectExactlyOneRow(rows, func(row pgx.CollectableRow) (bool, error) { return true, row.Scan(&d.ResourceID, &d.DaemonID) })
	if err != nil || d.DaemonID == "" {
		return nil, fmt.Errorf("%w: local_directory", ErrDemandConflict)
	}
	if err = pinDemand(ctx, tx, issue, d); err != nil {
		return nil, fmt.Errorf("%w: snapshot_unavailable: %v", ErrDemandConflict, err)
	}
	route, err := loadDemandRoute(ctx, tx, d, preview)
	if err != nil {
		return nil, err
	}
	d.WorkflowVersion = route.Flow.Version
	d.Preview = route.Flow.PreviewOnly
	for _, obj := range route.Agents {
		if err = route.checkRuntime(ctx, tx, d, obj); err != nil {
			return nil, err
		}
	}
	_, err = tx.Exec(ctx, `INSERT INTO demand_workspace(id,workspace_id,issue_id,project_id,actor_id,cycle_id,resource_id,daemon_id,subscription_id,snapshot_id,workflow_version,preview,pmo,requested_branch,branch,remote,owner,state) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18)`, d.ID, d.WorkspaceID, d.IssueID, d.ProjectID, d.ActorID, d.CycleID, d.ResourceID, d.DaemonID, d.SubscriptionID, d.SnapshotID, d.WorkflowVersion, d.Preview, d.PMO, d.RequestedBranch, d.Branch, d.Remote, d.Owner, d.State)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return nil, fmt.Errorf("%w: branch_busy", ErrDemandConflict)
	}
	return d, err
}

func (s *TaskService) ChangeDemand(ctx context.Context, issue db.Issue, actor pgtype.UUID, op string, req DemandRequest, preview bool) (json.RawMessage, error) {
	if os.Getenv("MULTICA_LOCAL_MODE") != "1" || !actor.Valid || s.TxStarter == nil {
		return nil, ErrDemandForbidden
	}
	if strings.TrimSpace(req.RequestID) == "" || len(req.RequestID) > 128 {
		return nil, ErrDemandInvalid
	}
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	ws := issue.WorkspaceID
	if member, memberErr := db.New(tx).GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{WorkspaceID: ws, UserID: actor}); memberErr != nil || member.Role == "guest" {
		return nil, ErrDemandForbidden
	}
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "demand-"+util.UUIDToString(issue.ID)); err != nil {
		return nil, err
	}
	body, _ := json.Marshal(req)
	digest := resourceBlobDigest(append([]byte(op), body...))
	var response json.RawMessage
	var recorded string
	err = tx.QueryRow(ctx, `SELECT digest,response FROM demand_request WHERE workspace_id=$1 AND issue_id=$2 AND actor_id=$3 AND request_id=$4`, ws, issue.ID, actor, req.RequestID).Scan(&recorded, &response)
	if err == nil {
		if recorded != digest {
			return nil, ErrDemandConflict
		}
		return response, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	var cancelled []db.AgentTaskQueue
	d, err := demandRead(ctx, tx, ws, issue.ID, true, true)
	newStart := op == "start" && (errors.Is(err, pgx.ErrNoRows) || (err == nil && d.Status == "released"))
	if newStart {
		d, err = reserveDemand(ctx, tx, issue, actor, req, preview)
	}
	if err != nil {
		return nil, err
	}
	if d.ActorID != actor || d.ProjectID != issue.ProjectID {
		return nil, ErrDemandForbidden
	}
	if d.Preview && !trustedDemandPreview(d.SubscriptionID, preview) {
		return nil, ErrDemandForbidden
	}
	if op == "start" && !newStart {
		if req.PMO != d.PMO || req.BranchNumber != d.RequestedBranch || req.Entry != d.State.Entry || (req.Remote != "" && req.Remote != d.Remote) || (req.ResourceID != "" && req.ResourceID != util.UUIDToString(d.ResourceID)) {
			return nil, ErrDemandConflict
		}
	} else if !newStart {
		if d.Revision != req.Revision || req.DemandID != util.UUIDToString(d.ID) || req.RunID != util.UUIDToString(d.RunID) {
			return nil, ErrDemandConflict
		}
		switch op {
		case "decision":
			err = d.decide(ctx, tx, req)
		case "takeover":
			if d.Status == "released" || d.Status == "cancelled_retained" {
				return nil, ErrDemandConflict
			}
			d.Owner = "flash"
		case "resume":
			err = d.resume(ctx, tx)
		case "cancel":
			if d.Status == "released" {
				return nil, ErrDemandConflict
			}
			if d.TaskID.Valid {
				q := db.New(tx)
				previous, cancelErr := q.CancelAgentTaskByUser(ctx, db.CancelAgentTaskByUserParams{ID: d.TaskID, CancelledByType: pgtype.Text{String: "member", Valid: true}, CancelledByID: actor})
				if cancelErr == nil {
					if previous.IssueID != d.IssueID {
						return nil, ErrDemandConflict
					}
					if err = SettleTerminalTaskState(ctx, q, previous); err != nil {
						return nil, err
					}
					cancelled = append(cancelled, previous)
				} else if !errors.Is(cancelErr, pgx.ErrNoRows) {
					return nil, cancelErr
				}
				if _, err = tx.Exec(ctx, `UPDATE demand_step SET outcome='aborted',completed_at=now() WHERE workspace_id=$1 AND demand_id=$2 AND task_id=$3 AND outcome='running'`, ws, d.ID, d.TaskID); err != nil {
					return nil, err
				}
				d.finishAttempt()
			}
			d.block("cancelled")
			d.Status = "cancelled_retained"
		default:
			return nil, ErrDemandInvalid
		}
		if err != nil {
			return nil, err
		}
	}
	var task db.AgentTaskQueue
	if newStart || op != "start" {
		if d.runnable() {
			task, err = s.dispatchDemand(ctx, tx, d, preview)
			if err != nil {
				return nil, err
			}
		}
		if err = d.save(ctx, tx); err != nil {
			return nil, err
		}
	}
	response, err = d.view()
	if err != nil {
		return nil, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO demand_request(workspace_id,issue_id,actor_id,request_id,digest,response) VALUES ($1,$2,$3,$4,$5,$6)`, ws, issue.ID, actor, req.RequestID, digest, response)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	if task.ID.Valid {
		s.publishDeferredWorkflowHandoff(ctx, task)
	}
	if len(cancelled) > 0 {
		s.BroadcastCancelledTasks(ctx, util.UUIDToString(ws), cancelled)
	}
	return response, nil
}

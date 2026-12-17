package service

import (
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func (d *demandRecord) decide(actor pgtype.UUID, r DemandRequest) (bool, error) {
	if actor != d.ActorID || !d.RunID.Valid || r.RunID != util.UUIDToString(d.RunID) || d.Status != "awaiting_user" || d.Phase != "confirm" || r.Head != d.State.Head || r.CandidateTree != d.State.CandidateTree || !demandSHA.MatchString(r.CandidateTree) {
		return false, ErrDemandConflict
	}
	switch r.Choice {
	case "reject":
		d.Status = "changes_requested"
		d.State.AcceptanceResult = "rejected"
		return false, nil
	case "approve":
		d.Phase = "deliver"
		d.Status = "delivering"
		d.State.Approval = &protocol.DemandApproval{ActorID: util.UUIDToString(actor), Choice: "approve", CandidateTree: r.CandidateTree, Head: r.Head, Acceptance: "manual"}
	default:
		return false, ErrDemandInvalid
	}
	return true, nil
}

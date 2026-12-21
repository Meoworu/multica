package service

import (
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func (d *demandRecord) finishReview(r *protocol.ReviewReceipt, task pgtype.UUID) error {
	s := &d.State
	if r == nil || r.TaskID != util.UUIDToString(task) || r.Head != s.Head || r.Tree != s.CandidateTree || !demandSHA.MatchString(r.Digest) || !demandSHA.MatchString(r.SpecDigest) {
		return ErrDemandInvalid
	}
	if r.DesignDigest != "" && (len(r.DesignDigest) != 64 || !demandSHA.MatchString(r.DesignDigest)) {
		return ErrDemandInvalid
	}
	for _, old := range s.ReviewHistory {
		if old.TaskID == r.TaskID {
			return ErrDemandConflict
		}
	}
	switch r.Verdict {
	case "BLOCKED":
		s.Blocks++
		d.Status = "ready"
	case "PASS":
		if len(r.Criteria) == 0 || len(r.BaselineDigest) != 64 || !demandSHA.MatchString(r.BaselineDigest) {
			return ErrDemandInvalid
		}
		s.Blocks = 0
		if s.Manual == nil {
			s.Manual = &manualSession{}
		}
		if s.Manual.Repairing {
			s.Manual.Stage = "collecting"
			d.Status = "ready"
		} else {
			s.Manual.Stage = "choice"
			d.Status = "awaiting_user"
		}
	default:
		return ErrDemandInvalid
	}
	s.Review = r
	s.ReviewHistory = append(s.ReviewHistory, *r)
	return nil
}

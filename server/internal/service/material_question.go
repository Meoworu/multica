package service

import (
	"slices"

	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func (d *demandRecord) acceptMaterialQuestion(ev protocol.DirectEvidence) error {
	m, q, b := d.State.Materials, ev.MaterialQuestion, ev.MaterialBasis
	if m == nil || q == nil || m.HandedOff || q.QuestionID != util.UUIDToString(d.TaskID) || q.TaskID != util.UUIDToString(d.IssueID) || q.RunID != util.UUIDToString(d.RunID) ||
		q.SourceRevision != m.Input.SourceRevision || q.Display != ev.Question {
		return ErrDemandConflict
	}
	if b != nil && (b.Version != 2 || b.TaskID != q.TaskID || b.RunID != q.RunID || b.PMO != d.PMO || b.SourceRevision != q.SourceRevision ||
		b.RequirementText != m.Input.RequirementText || len(b.BasisDigest) != 64 || !demandSHA.MatchString(b.BasisDigest)) {
		return ErrDemandConflict
	}
	if q.Kind == "materials-review" {
		if b == nil || !b.HasBasis || b.BasisDigest != q.BasisDigest || !slices.Contains(q.AvailableActions, "confirm_materials") {
			return ErrDemandConflict
		}
	} else if slices.Contains(q.AvailableActions, "confirm_materials") || q.BasisDigest != "" {
		return ErrDemandConflict
	}
	if !slices.Contains([]string{"materials-review", "materials-input", "materials-conflict", "feishu-account", "feishu-auth", "feishu-permission", "ui-save"}, q.Kind) {
		return ErrDemandInvalid
	}
	if ev.FeishuAccount != (q.Kind == "feishu-account") {
		return ErrDemandInvalid
	}
	for _, action := range q.AvailableActions {
		if !materialAction(action) && !(action == "answer" && ev.FeishuAccount && ev.MaterialWait != nil && ev.MaterialWait.Reason == "feishu-account") {
			return ErrDemandInvalid
		}
	}
	if wait := ev.MaterialWait; wait != nil && (wait.TaskID != q.TaskID || wait.QuestionID != q.QuestionID || wait.Revision != q.SourceRevision) {
		return ErrDemandConflict
	}
	// A reservation can still be denied by the daemon's physical directory
	// check. Do not let that waiter lock out the run it found on disk.
	if q.Kind == "materials-conflict" && m.Recovery != nil {
		m.Recovery.SafetyCheck = "occupied"
	}
	m.Input.RetryUI = false
	m.Basis, m.Question, m.Wait = b, q, ev.MaterialWait
	m.Approval = nil
	return nil
}

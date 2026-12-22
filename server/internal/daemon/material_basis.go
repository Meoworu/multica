package daemon

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

var materialNonRequirement = regexp.MustCompile(`(?i)^(?:(?:FD|PT|TRAIN|WORK)-[0-9]+|通过|同意|确认|已授权|已保存|https?://\S+)$`)

func materialHasText(text string) bool {
	text = strings.TrimSpace(text)
	return text != "" && !materialNonRequirement.MatchString(text)
}

// Canonical object encoding is shared with the acquisition script fixtures.
func materialBasisDigest(b protocol.RequirementBasis) (string, error) {
	raw, err := json.Marshal(b)
	if err != nil {
		return "", err
	}
	var object map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&object); err != nil {
		return "", err
	}
	delete(object, "revision")
	delete(object, "basis_digest")
	var output bytes.Buffer
	encoder := json.NewEncoder(&output)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(object); err != nil {
		return "", err
	}
	return demandDigest(bytes.TrimSuffix(output.Bytes(), []byte("\n"))), nil
}

func (w *demandWorkspace) verifyMaterialBasis(state *protocol.MaterialState, approved bool) (*protocol.RequirementBasis, error) {
	if state == nil || state.Version != protocol.MaterialsInputVersion || state.Basis == nil {
		return nil, errRun
	}
	b := state.Basis
	i := state.Input
	if b.Version != 2 || b.TaskID != w.Issue || b.RunID != w.RunID || b.PMO != w.PMO ||
		i.TaskID != b.TaskID || i.RunID != b.RunID || i.PMO != b.PMO || i.SquadKind != "frontend" ||
		b.SourceRevision < 1 || b.SourceRevision != i.SourceRevision || b.RequirementText != i.RequirementText ||
		len(b.BasisDigest) != 64 || !demandHex.MatchString(b.BasisDigest) || b.Revision != b.BasisDigest {
		return nil, errRun
	}
	sum, err := materialBasisDigest(*b)
	if err != nil || sum != b.BasisDigest {
		return nil, errRun
	}
	rel := filepath.Join(w.FeatureRel, "runs", w.RunID, "requirement-basis", b.Revision+".json")
	var stored protocol.RequirementBasis
	if demandRead(filepath.Join(w.Tree, rel), &stored) != nil || !reflect.DeepEqual(*b, stored) {
		return nil, errRun
	}
	files := map[string]string{}
	for _, m := range b.Materials {
		if m.Status != "ready" || !filepath.IsLocal(m.Path) || filepath.Clean(m.Path) != m.Path ||
			!strings.HasPrefix(m.Path, w.FeatureRel+"/materials/") || len(m.SHA256) != 64 ||
			(m.Type != "prd" && m.Type != "tech-doc" && m.Type != "ui") {
			return nil, errRun
		}
		p := filepath.Join(w.Tree, m.Path)
		sum, err := demandFileHash(p)
		if err != nil || sum != m.SHA256 {
			return nil, errRun
		}
		info, err := os.Stat(p)
		if err != nil || info.Size() == 0 {
			return nil, errRun
		}
		files[m.Path] = sum
	}
	for _, m := range b.Missing {
		if m.Status == "ready" {
			return nil, errRun
		}
	}
	if b.HasBasis != (len(b.Materials) > 0 || materialHasText(b.RequirementText)) {
		return nil, errRun
	}
	if approved {
		if !state.HandedOff {
			var current protocol.RequirementBasis
			if demandRead(filepath.Join(w.runDir(), "requirement-basis/current.json"), &current) != nil || current.BasisDigest != b.BasisDigest {
				return nil, errRun
			}
		}
		a := state.Approval
		if !b.HasBasis || a == nil || a.Decision != "confirmed" || a.DecisionID == "" || a.QuestionID == "" || a.ActorID == "" || a.ConfirmedAt == "" ||
			a.TaskID != b.TaskID || a.RunID != b.RunID || a.SourceRevision != b.SourceRevision || a.BasisDigest != b.BasisDigest {
			return nil, errRun
		}
	}
	if approved && i.Interaction {
		v := state.Approval.UIDisposition
		if b.HasUI() && v != "" || !b.HasUI() && v != "none" && v != "unknown" {
			return nil, errRun
		}
	}
	files[rel], err = demandFileHash(filepath.Join(w.Tree, rel))
	if err != nil {
		return nil, errRun
	}
	w.MaterialDigest = b.BasisDigest
	w.Materials = files
	w.UI = materialUI{State: "none", Status: "not-applicable", DecisionRef: b.BasisDigest}
	if approved && i.Interaction && state.Approval.UIDisposition == "unknown" {
		w.UI.State = "unknown"
		w.UI.Status = "missing"
	}
	modules := map[string]*materialModule{}
	for _, item := range b.Materials {
		if item.Type != "ui" {
			continue
		}
		pos := strings.LastIndex(item.SourceID, ":")
		if pos < 0 {
			continue
		}
		id, role := item.SourceID[:pos], item.SourceID[pos+1:]
		m := modules[id]
		if m == nil {
			m = &materialModule{ModuleID: id}
			modules[id] = m
		}
		switch role {
		case "promptRef":
			m.PromptRef = item.Path
		case "nodesRef":
			m.NodesRef = item.Path
		case "designRef":
			m.DesignRef = item.Path
		case "frameRef":
			m.FrameRef = item.Path
		}
	}
	ids := []string{}
	for id, m := range modules {
		if m.PromptRef == "" || m.NodesRef == "" || m.DesignRef == "" || m.FrameRef == "" {
			return nil, errRun
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		w.UI.Modules = append(w.UI.Modules, *modules[id])
	}
	if len(ids) > 0 {
		w.UI.State = "ready"
		w.UI.Status = "needs-verification"
		w.UI.SHA256 = b.BasisDigest
	}
	return b, nil
}

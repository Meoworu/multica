package daemon

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

const digestCommand = `python3 -c 'import hashlib,os,pathlib; root=pathlib.Path(os.environ["QSPEC_ANALYSIS_DIR"]); print(hashlib.sha256((os.environ["QSPEC_ANALYSIS_BASIS"]+"".join(hashlib.sha256(p.read_bytes()).hexdigest() if p.exists() else "-" for p in (root/n for n in ["data-model.md","plan.md","spec.md","tasks.md"]))).encode()).hexdigest())'`

func (w *demandWorkspace) analysisDigest() (string, error) {
	s := w.MaterialDigest
	for _, name := range []string{"data-model.md", "plan.md", "spec.md", "tasks.md"} {
		h, e := demandFileHash(filepath.Join(w.Tree, w.FeatureRel, name))
		if e != nil {
			if _, err := os.Lstat(filepath.Join(w.Tree, w.FeatureRel, name)); name != "data-model.md" || !os.IsNotExist(err) {
				return "", errors.New("analysis_invalid")
			}
			h = "-"
		}
		s += h
	}
	return demandDigest([]byte(s)), nil
}

func readConfirmation(path, role, question string, w *demandWorkspace) (*protocol.Confirmation, error) {
	st, e := os.Lstat(path)
	if os.IsNotExist(e) {
		return nil, errors.New("result_missing")
	}
	invalid := errors.New("result_invalid")
	if e != nil || !demandClean(path) || !st.Mode().IsRegular() || st.Size() > 65536 {
		return nil, invalid
	}
	b, e := os.ReadFile(path)
	var r protocol.Confirmation
	if e != nil || len(b) > 65536 || !protocol.UniqueJSON(b, &r) {
		return nil, invalid
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if dec.Decode(&r) != nil {
		return nil, invalid
	}
	if r.Kind == "failed" {
		return nil, errors.New("member_failed")
	}
	if r.Kind == "ask" && question == "" {
		return nil, errors.New("question_missing")
	}
	if a := r.Analysis; a != nil {
		if w == nil {
			return nil, invalid
		}
		digest, e := w.analysisDigest()
		if e != nil || a.ArtifactDigest != digest {
			return nil, errors.New("analysis_invalid")
		}
		a.FindingsDigest = protocol.FindingsDigest(a.Findings)
	}
	if !r.Valid(role, question) {
		return nil, invalid
	}
	return &r, nil
}

func (w *demandWorkspace) confirmationEnv(c *protocol.DemandContext, env map[string]string) error {
	path := filepath.Join(filepath.Dir(env["QSPEC_QUESTION_FILE"]), "result-"+c.TaskID+".json")
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		return errRun
	}
	if c.Interaction {
		env["QSPEC_INTERACTION"] = "frontend_interaction_v1"
	}
	env["QSPEC_RESULT_FILE"] = path
	env["QSPEC_ANALYSIS_DIR"] = filepath.Join(w.Tree, w.FeatureRel)
	env["QSPEC_ANALYSIS_BASIS"] = w.MaterialDigest
	env["QSPEC_ARTIFACT_DIGEST_CMD"] = digestCommand
	env["QSPEC_QUESTION_ID"] = c.QuestionID
	env["QSPEC_OPINION"] = c.Opinion
	if c.Confirmation != nil {
		if a := c.Confirmation.Analysis; a != nil {
			digest, e := w.analysisDigest()
			if e != nil || digest != a.ArtifactDigest {
				env["QSPEC_USER_ANSWER"] = ""
				env["QSPEC_REANALYZE"] = "1"
				return nil
			}
		}
		b, _ := json.Marshal(c.Confirmation)
		env["QSPEC_CONFIRMATION"] = string(b)
		b, _ = json.Marshal(c.Decisions)
		env["QSPEC_DECISIONS"] = string(b)
	}
	return nil
}

package daemon

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

var errGeneralIsolation = errors.New("review_isolation_unavailable")

func (w *demandWorkspace) isolateGeneralReview(ctx context.Context, t *Task, dir string, prior protocol.GeneralEvidence) error {
	if prior.Diff == "" || !demandHex.MatchString(prior.Tree) {
		return errCandidate
	}
	copyRoot := filepath.Join(dir, "candidate")
	if os.Mkdir(copyRoot, 0700) != nil {
		return errGeneralIsolation
	}
	git := func(args ...string) (string, error) {
		return demandGit(ctx, w.Tree, []string{"GIT_INDEX_FILE=" + filepath.Join(dir, "index")}, args...)
	}
	if _, e := git("read-tree", prior.Tree); e != nil {
		return errCandidate
	}
	if _, e := git("checkout-index", "-a", "--prefix="+copyRoot+"/"); e != nil {
		return errCandidate
	}
	// Never follow links in a supplied project, including a symlinked specs directory.
	if e := filepath.WalkDir(copyRoot, func(path string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if d.Type()&os.ModeSymlink != 0 {
			return os.Remove(path)
		}
		return nil
	}); e != nil {
		return errGeneralIsolation
	}
	if e := os.CopyFS(filepath.Join(copyRoot, w.FeatureRel), os.DirFS(filepath.Join(w.Tree, w.FeatureRel))); e != nil {
		return errGeneralIsolation
	}
	patch := filepath.Join(copyRoot, w.FeatureRel, "runs", w.RunID, "review.diff")
	if !demandClean(filepath.Dir(patch)) || os.WriteFile(patch, []byte(prior.Diff), 0400) != nil {
		return errGeneralIsolation
	}
	t.generalReviewDir = copyRoot
	t.generalSource = w.Tree
	t.directEnv["QSPEC_REVIEW_DIFF"] = patch
	t.directEnv["REVIEWED_HEAD"] = w.BaseSHA
	t.directEnv["REVIEWED_CANDIDATE_TREE"] = prior.Tree
	return nil
}

// Never launch the reviewer with the normal writable CLI configuration.
func generalSandbox(t Task, executable, envRoot string, privateDirs ...string) (string, []string, error) {
	const tool = "/usr/bin/sandbox-exec"
	out := t.directEnv["QSPEC_RESULT_FILE"]
	if runtime.GOOS != "darwin" || !demandClean(t.generalReviewDir) || !demandClean(t.generalSource) || !demandClean(envRoot) || !filepath.IsAbs(executable) || out != filepath.Join(filepath.Dir(t.generalReviewDir), "result.json") {
		return "", nil, errGeneralIsolation
	}
	if _, err := os.Stat(tool); err != nil {
		return "", nil, errGeneralIsolation
	}
	f, e := os.OpenFile(out, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return "", nil, errGeneralIsolation
	}
	if f.Close() != nil {
		return "", nil, errGeneralIsolation
	}
	// Only task-private scratch and the daemon-selected session store may
	// receive runtime files outside the env root. Never grant the CLI's home.
	var runtimePaths strings.Builder
	for _, path := range privateDirs {
		if path == "" {
			continue
		}
		resolved, e := filepath.EvalSymlinks(path)
		if e != nil || resolved == "/" || !filepath.IsAbs(resolved) {
			return "", nil, errGeneralIsolation
		}
		if filepath.Base(resolved) != filepath.Base(path) {
			return "", nil, errGeneralIsolation
		}
		fmt.Fprintf(&runtimePaths, " (subpath %q)", resolved)
	}
	profile := fmt.Sprintf(`(version 1)
(allow default)
(deny file-write*)
(allow file-write* (subpath %q)%s (literal %q) (literal "/dev/null"))
(deny file-read* file-write* (subpath %q))
(deny file-write* (subpath %q))`, envRoot, runtimePaths.String(), out, t.generalSource, t.generalReviewDir)
	return tool, []string{"-p", profile, executable}, nil
}

func (r generalResult) review(c *protocol.DemandContext, ev *protocol.GeneralEvidence) error {
	report := strings.TrimSpace(r.Report)
	lines := strings.Split(report, "\n")
	if r.TaskID != c.TaskID || r.Head != c.BaseSHA || r.Tree != ev.Tree ||
		(r.Verdict != "PASS" && r.Verdict != "BLOCKED") || len(report) > 65536 || len(lines) < 2 || strings.TrimSpace(lines[len(lines)-1]) != "GATE: "+r.Verdict {
		return errGeneralEvidence
	}
	for _, line := range lines[:len(lines)-1] {
		if strings.HasPrefix(strings.TrimSpace(line), "GATE:") {
			return errGeneralEvidence
		}
	}
	ev.Isolated = true
	ev.Report = report
	ev.Review = &protocol.ReviewReceipt{Head: r.Head, Tree: r.Tree, Digest: demandDigest([]byte(report)), SpecDigest: ev.Inputs, TaskID: r.TaskID, Verdict: r.Verdict}
	return nil
}

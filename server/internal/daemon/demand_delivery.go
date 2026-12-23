package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

var errCandidate = errors.New("candidate_changed")

// Snapshot the business files without staging anything in the user's index.
func (w *demandWorkspace) directCandidate(ctx context.Context, ev map[string]any) error {
	return w.snapshotCandidate(ctx, ev, "")
}

// Check the candidate before starting a member. During planning memberCandidate
// only permits a first policy addition. A retried writer can also continue
// from business edits already verified against the write ledger.
func (w *demandWorkspace) checkPreviousCandidate(ctx context.Context, c *protocol.DemandContext) (string, error) {
	prior := map[string]any{}
	if err := w.memberCandidate(ctx, c, prior); err != nil {
		return "", err
	}
	tree, diff := prior["tree"].(string), prior["diff"].(string)
	if tree == c.PreviousTree || (w.Config != nil && c.RoleKey == "planning") {
		return diff, nil
	}
	if !c.RecoverWrites || diff == "" {
		return "", errCandidate
	}
	if w.Config != nil {
		if _, err := w.git(ctx, "diff", "--quiet", c.PreviousTree, tree, "--", ".gitignore", constitutionPath); err != nil {
			return "", errConfig
		}
	}
	return diff, nil
}

// A retry can find the file already written by the interrupted planner.
func (w *demandWorkspace) planningAddition(ctx context.Context, c *protocol.DemandContext, tree string) bool {
	if w.Config == nil || c.RoleKey != "planning" || !demandHex.MatchString(c.PreviousTree) {
		return false
	}
	changes, err := w.git(ctx, "diff", "--name-status", "--no-renames", c.PreviousTree, tree, "--")
	return err == nil && changes == "A\t"+constitutionPath
}

// Only a UI observer may compare against a pinned tree without claiming ownership.
func (w *demandWorkspace) memberCandidate(ctx context.Context, c *protocol.DemandContext, ev map[string]any) error {
	if c.RoleKey == "ui-test" || c.RoleKey == "manual-test" || c.RoleKey == "review" {
		if !demandHex.MatchString(c.PreviousTree) {
			return errCandidate
		}
		return w.snapshotCandidate(ctx, ev, c.PreviousTree)
	}
	if err := w.includePolicy(ctx, c); err != nil {
		return err
	}
	if err := w.directCandidate(ctx, ev); err != nil {
		return err
	}
	if w.Config != nil && (c.RoleKey == "materials" || c.RoleKey == "product" || c.RoleKey == "planning") {
		// A verified platform-only tree can precede the first business write.
		paths, e := w.git(ctx, "diff", "--name-only", "--no-renames", "-z", w.BaseSHA, ev["tree"].(string), "--", ":(exclude).gitignore", ":(exclude)"+constitutionPath)
		if e != nil || paths != "" {
			return errCandidate
		}
		ev["diff"] = ""
		if c.PreviousTree != "" && ev["tree"] != c.PreviousTree && w.planningAddition(ctx, c, ev["tree"].(string)) {
			return nil
		}
	}
	if c.PreviousTree != "" && ev["tree"] != c.PreviousTree {
		if !demandHex.MatchString(c.PreviousTree) || ev["diff"] == "" {
			return errCandidate
		}
		// If a prior path no longer appears in the diff, it must still
		// have a matching write record (for example an intentional revert).
		prior, err := w.git(ctx, "diff", "--name-only", "--no-renames", "-z", w.BaseSHA, c.PreviousTree, "--")
		if err != nil || (prior != "" && w.checkDirectTargets(splitGitPaths(prior), false) != nil) {
			return errCandidate
		}
	}
	return nil
}

func splitGitPaths(paths string) []string {
	if paths == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(paths, "\x00"), "\x00")
}

func (w *demandWorkspace) snapshotCandidate(ctx context.Context, ev map[string]any, expected string) error {
	if w.BaseSHA == "" {
		return errBranch
	}
	if _, e := prepareDirect(ctx, w.Tree, w.Branch, w.BaseSHA); e != nil {
		return errBranch
	}
	if e := w.checkSpecs(ctx, false); e != nil {
		return e
	}
	if _, e := w.git(ctx, "diff", "--cached", "--quiet", "HEAD", "--"); e != nil {
		return errors.New("staged_changes")
	}
	temp, e := os.MkdirTemp("", "multica-candidate-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(temp)
	git := func(args ...string) (string, error) {
		return demandGit(ctx, w.Tree, []string{"GIT_INDEX_FILE=" + filepath.Join(temp, "index")}, args...)
	}
	if _, e = git("read-tree", w.BaseSHA); e != nil {
		return errCandidate
	}
	if w.Config != nil {
		// Broad git add rejects ignored directory pathspecs on some Git versions.
		// Enumerate only visible business changes against the temporary index.
		filters := []string{"--", ".", ":(exclude)specs", ":(exclude).specify", ":(exclude).multica", ":(exclude).gitignore", ":(exclude).agents", ":(exclude).claude", ":(exclude).codex", ":(exclude).tars", ":(exclude).qfe", ":(exclude).env*"}
		if w.bindingDir != "" {
			var protected map[string]string
			file := filepath.Join(w.bindingDir, "protected.json")
			if _, err := os.Lstat(file); !os.IsNotExist(err) {
				if demandRead(file, &protected) != nil {
					return errors.New("local_edit_baseline_unavailable")
				}
				for name, baseline := range protected {
					current, err := localEditFingerprint(w.Tree, name)
					if err != nil || current != baseline {
						return errors.New("local_edit_conflict")
					}
					filters = append(filters, ":(exclude,literal)"+name)
				}
			}
		}
		for _, prefix := range [][]string{{"diff", "--name-only", "--no-renames", "-z"}, {"ls-files", "--others", "--exclude-standard", "-z"}} {
			paths, err := git(append(prefix, filters...)...)
			if err != nil {
				return errCandidate
			}
			if paths != "" {
				if _, e = git(append([]string{"--literal-pathspecs", "add", "-A", "--"}, splitGitPaths(paths)...)...); e != nil {
					return errCandidate
				}
			}
		}
	} else if _, e = git("add", "-A", "--", ".", ":(exclude)specs", ":(exclude).specify", ":(exclude).multica", ":(exclude).agents", ":(exclude).claude", ":(exclude).codex", ":(exclude).tars", ":(exclude).qfe", ":(exclude).env*"); e != nil {
		return errCandidate
	}
	if w.Config != nil {
		if e = w.verifyConfig(ctx); e != nil {
			return e
		}
		for _, f := range w.Config.Files {
			if f.Selected {
				if _, e = git("add", "-f", "--", f.Path); e != nil {
					return errConfig
				}
			}
		}
		if e = w.verifyConfig(ctx); e != nil {
			return e
		}
	}
	tree, e := git("write-tree")
	if e != nil || !demandHex.MatchString(tree) {
		return errCandidate
	}
	diff, e := git("diff", "--cached", "--no-ext-diff", "--no-textconv", "--no-color", "--full-index", w.BaseSHA, "--")
	base, be := w.git(ctx, "rev-parse", w.BaseSHA+"^{tree}")
	if e != nil || be != nil || (diff == "") != (base == tree) || len(diff) > 512*1024 || !utf8.ValidString(diff) {
		return errors.New("diff_unavailable")
	}
	if expected != "" {
		if tree != expected {
			return errCandidate
		}
	} else {
		paths, e := git("diff", "--cached", "--name-only", "--no-renames", "-z", w.BaseSHA, "--")
		if e != nil || (paths == "") != (diff == "") || w.checkDirectTargets(splitGitPaths(paths), true) != nil {
			return errors.New("unverified_business_changes")
		}
	}
	ev["tree"] = tree
	ev["diff"] = diff
	return nil
}

// QSpec records file ownership and final content after each write. Reject
// unrelated edits made while a member was active, even in the same file.
func (w *demandWorkspace) checkDirectTargets(paths []string, current bool) error {
	if w.Config != nil {
		var business []string
		for _, path := range paths {
			platform := false
			for _, f := range w.Config.Files {
				if f.Path == path && f.Selected {
					platform = true
				}
			}
			if !platform {
				business = append(business, path)
			}
		}
		paths = business
	}
	var baseline struct {
		Version        int
		RunID, Writing string
		Checkout       struct{ Head, Branch string }
		Targets        map[string]struct {
			Initial, Latest string
			Mode            *uint32
		}
	}
	file := filepath.Join(w.runDir(), "flash-baseline.json")
	// Before implementation there need not be a baseline at all.
	if _, err := os.Lstat(file); os.IsNotExist(err) && len(paths) == 0 {
		return nil
	}
	if w.RunID == "" || demandRead(file, &baseline) != nil || baseline.Version != 1 || baseline.Writing != "" || baseline.RunID != w.RunID || baseline.Checkout.Head != w.BaseSHA || baseline.Checkout.Branch != w.Branch {
		return errCandidate
	}
	changed := make(map[string]bool, len(paths))
	for _, name := range paths {
		if _, ok := baseline.Targets[name]; !ok {
			return errCandidate
		}
		changed[name] = true
	}
	// A restored file disappears from git diff, but remains in the write ledger.
	for name, target := range baseline.Targets {
		if w.Config != nil && (name == ".gitignore" || strings.HasPrefix(name, ".specify/") || strings.HasPrefix(name, ".multica/") || strings.HasPrefix(name, "specs/")) {
			return errCandidate
		}
		if current && target.Initial != "" && target.Initial != target.Latest && !changed[name] {
			return errCandidate
		}
		if !filepath.IsLocal(name) || filepath.Clean(name) != name {
			return errCandidate
		}
		path := filepath.Join(w.Tree, name)
		st, e := os.Lstat(path)
		if os.IsNotExist(e) && target.Latest == "missing" && target.Mode == nil {
			continue
		}
		if e != nil || !st.Mode().IsRegular() || target.Mode == nil || uint32(st.Mode().Perm()&0111) != *target.Mode {
			return errCandidate
		}
		hash, e := demandFileHash(path)
		if e != nil || hash != target.Latest {
			return errCandidate
		}
	}
	return nil
}

func (w *demandWorkspace) commitDirect(ctx context.Context, c *protocol.DemandContext, ev map[string]any) (TaskResult, error) {
	failed := TaskResult{Status: "failed"}
	a := c.Approval
	if a == nil || len(a.ReportDigest) != 64 || len(a.SpecDigest) != 64 || a.ActorID == "" || a.Choice != "approve" || a.Acceptance != "manual" || a.Head != c.BaseSHA || !demandHex.MatchString(a.Head) || !demandHex.MatchString(a.CandidateTree) || c.RunID == "" || c.DemandID == "" {
		return failed, errCandidate
	}
	w.BaseSHA = c.BaseSHA
	if w.reconcileRun(c) != nil || w.materials() != nil || w.checkSpecs(ctx, false) != nil {
		return failed, errRun
	}
	head, e := w.git(ctx, "rev-parse", "HEAD")
	if e != nil || !demandHex.MatchString(head) {
		return failed, errBranch
	}
	if _, e = prepareDirect(ctx, w.Tree, w.Branch, head); e != nil {
		return failed, e
	}
	done := TaskResult{Status: "completed", BranchName: w.Branch}
	msg := w.PMO + "\n\nMultica-Demand: " + c.DemandID
	verified := func(commit string) (TaskResult, error) {
		if c.Interaction {
			ev["delivery"] = protocol.DeliveryReceipt{Commit: commit, Parent: a.Head, Tree: a.CandidateTree, Report: a.ReportDigest}
		}
		if commit != "" {
			ev["commit"] = commit
		}
		return done, nil
	}
	if head != a.Head {
		// A previous attempt may have committed successfully before losing its receipt.
		proof, e := w.git(ctx, "log", "-1", "--format=%P%n%T%n%B")
		if e != nil || strings.TrimSpace(proof) != a.Head+"\n"+a.CandidateTree+"\n"+msg {
			return failed, errCandidate
		}
		// The ref can advance before the index is installed. Never overwrite
		// a possibly user-edited index or acknowledge an incomplete transaction.
		index, err := w.git(ctx, "rev-parse", "--path-format=absolute", "--git-path", "index")
		if err != nil || !demandClean(index) {
			return failed, errors.New("index_update_failed")
		}
		if _, err = os.Lstat(index + ".lock"); !os.IsNotExist(err) {
			return failed, errors.New("index_update_failed")
		}
		if _, err = w.git(ctx, "diff", "--cached", "--quiet", head, "--"); err != nil {
			return failed, errors.New("index_update_failed")
		}
		return verified(head)
	}
	if !w.reviewedInputs(a.SpecDigest, a.BaselineDigest) || !w.designUnchanged(a.DesignDigest) {
		return failed, errCandidate
	}
	current := map[string]any{}
	if e = w.directCandidate(ctx, current); e != nil || current["tree"] != a.CandidateTree {
		return failed, errCandidate
	}
	if a.VerifyOnly {
		return failed, errors.New("commit_failed")
	}
	if current["diff"] == "" {
		return verified("")
	}
	// Hold Git's index lock until the CAS succeeds. Never stage unapproved bytes.
	index, e := w.git(ctx, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if e != nil || !demandClean(index) {
		return failed, errCandidate
	}
	lock := index + ".lock"
	f, e := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return failed, errCandidate
	}
	defer os.Remove(lock)
	if f.Close() != nil {
		return failed, errCandidate
	}
	if _, e = demandGit(ctx, w.Tree, []string{"GIT_INDEX_FILE=" + lock}, "read-tree", a.CandidateTree); e != nil {
		return failed, errCandidate
	}
	sha, e := w.git(ctx, "commit-tree", a.CandidateTree, "-p", a.Head, "-m", msg)
	if e != nil || !demandHex.MatchString(sha) {
		return failed, errors.New("commit_failed")
	}
	if e = w.directCandidate(ctx, current); e != nil || current["tree"] != a.CandidateTree || !w.reviewedInputs(a.SpecDigest, a.BaselineDigest) || !w.designUnchanged(a.DesignDigest) {
		return failed, errCandidate
	}
	if _, e = w.git(ctx, "update-ref", "refs/heads/"+w.Branch, sha, a.Head); e != nil {
		return failed, errCandidate
	}
	if os.Rename(lock, index) != nil {
		return failed, errors.New("index_update_failed")
	}
	actual, e := w.git(ctx, "rev-parse", "HEAD")
	if e != nil || actual != sha {
		return failed, errors.New("commit_unverified")
	}
	return verified(sha)
}

package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

var errOwnership = errors.New("workspace_conflict")
var demandUUID = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")
var demandPMO = regexp.MustCompile("^(FD|PT|TRAIN)-[0-9]+$")

type demandIdentity struct {
	ID, Workspace, Project, Issue, Resource, Device, Snapshot, Workflow, Source, Common, Tree, Branch, Remote, PMO string
}
type demandWorkspace struct {
	Materials map[string]string
	adapter   demandAdapter
	demandIdentity
	Admin, BaseSHA, Head, RemoteDigest, RunID, FeatureRel string
	Epoch                                                 int64
	Task                                                  string
	Registering                                           bool
	Deps                                                  map[string]string
}

func (w *demandWorkspace) home() string { return filepath.Dir(w.Tree) }
func (w *demandWorkspace) save() error  { return demandSave(filepath.Join(w.home(), "owner.json"), w) }
func demandSave(path string, obj any) error {
	f, e := os.CreateTemp(filepath.Dir(path), ".write-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	e = json.NewEncoder(f).Encode(obj)
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	return os.Rename(f.Name(), path)
}
func demandDigest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }
func demandClean(path string) bool {
	real, e := filepath.EvalSymlinks(path)
	return e == nil && real == path && filepath.IsAbs(real)
}
func demandRead(path string, target any) error {
	if !demandClean(path) {
		return errOwnership
	}
	st, e := os.Stat(path)
	if e != nil || !st.Mode().IsRegular() || st.Size() > 16<<20 {
		return errOwnership
	}
	data, e := os.ReadFile(path)
	if e != nil {
		return e
	}
	return json.Unmarshal(data, target)
}
func (w *demandWorkspace) verify(ctx context.Context) error {
	if !demandClean(w.Tree) || !demandClean(filepath.Join(w.Tree, ".git")) || !demandClean(w.Admin) || filepath.Dir(w.Admin) != filepath.Join(w.Common, "worktrees") {
		return errOwnership
	}
	back, e := os.ReadFile(filepath.Join(w.Admin, "gitdir"))
	if e != nil || strings.TrimSpace(string(back)) != filepath.Join(w.Tree, ".git") {
		return errOwnership
	}
	for _, check := range []struct {
		want string
		args []string
	}{
		{w.Admin, []string{"rev-parse", "--absolute-git-dir"}},
		{w.Common, []string{"rev-parse", "--path-format=absolute", "--git-common-dir"}},
		{w.Tree, []string{"rev-parse", "--show-toplevel"}},
		{"refs/heads/" + w.Branch, []string{"symbolic-ref", "HEAD"}},
		{w.Head, []string{"rev-parse", "HEAD"}},
	} {
		actual, e := w.git(ctx, check.args...)
		if e != nil || actual != check.want {
			return errOwnership
		}
	}
	for _, args := range [][]string{{"remote", "get-url", "--all", w.Remote}, {"remote", "get-url", "--push", "--all", w.Remote}} {
		url, e := w.git(ctx, args...)
		if e != nil || demandDigest([]byte(url)) != w.RemoteDigest {
			return errOwnership
		}
	}
	return nil
}

func demandDir(root string) (string, error) {
	if e := os.Mkdir(root, 0700); e != nil && !os.IsExist(e) {
		return "", e
	}
	st, e := os.Stat(root)
	if e != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 || !demandClean(root) {
		return "", errOwnership
	}
	return root, nil
}
func openDemand(ctx context.Context, base, source string, c *protocol.DemandContext) (*demandWorkspace, func(), error) {
	if !demandUUID.MatchString(c.DemandID) || !demandPMO.MatchString(c.PMO) || !demandRemoteName.MatchString(c.Remote) || c.Remote == "." || c.Branch == "" || strings.HasPrefix(c.Branch, "-") || strings.EqualFold(c.Branch, "master") || c.Branch == "HEAD" || !demandClean(source) {
		return nil, nil, errOwnership
	}
	common, e := demandGit(ctx, source, nil, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if e != nil || !demandClean(common) {
		return nil, nil, errOwnership
	}
	root, e := demandDir(filepath.Join(base, "demands"))
	if e != nil {
		return nil, nil, e
	}
	if strings.HasPrefix(root+string(os.PathSeparator), source+string(os.PathSeparator)) || strings.HasPrefix(source+string(os.PathSeparator), root+string(os.PathSeparator)) {
		return nil, nil, errOwnership
	}
	home := filepath.Join(root, c.DemandID)
	fresh := false
	if c.Command == protocol.DemandPrepare && c.BaseSHA == "" {
		e = os.Mkdir(home, 0700)
		fresh = e == nil
		if e != nil && !os.IsExist(e) {
			return nil, nil, e
		}
	}
	if !demandClean(home) {
		return nil, nil, errOwnership
	}
	release, e := execenv.DemandWriter(ctx, home)
	if e != nil {
		return nil, nil, e
	}
	ok := false
	defer func() {
		if !ok {
			release()
		}
	}()
	identity := demandIdentity{c.DemandID, c.WorkspaceID, c.ProjectID, c.IssueID, c.ResourceID, c.DaemonID, c.SnapshotID, c.WorkflowVersion, source, common, filepath.Join(home, "tree"), c.Branch, c.Remote, c.PMO}
	w := &demandWorkspace{demandIdentity: identity}
	// A previous prepare can fail before checkout (for example while
	// offline). Retry only the same registered intent, never a lost tree.
	preparing := filepath.Join(home, "prepare.json")
	if !fresh && c.Command == protocol.DemandPrepare && c.BaseSHA == "" {
		var prior demandIdentity
		_, ownerErr := os.Lstat(filepath.Join(home, "owner.json"))
		_, treeErr := os.Lstat(identity.Tree)
		if os.IsNotExist(ownerErr) && os.IsNotExist(treeErr) && demandRead(preparing, &prior) == nil && prior == identity {
			listed, err := w.origin(ctx, "worktree", "list", "--porcelain", "-z")
			fresh = err == nil && !strings.Contains(listed, "worktree "+identity.Tree+"\x00")
		}
	}
	if fresh {
		if err := demandSave(preparing, identity); err != nil {
			return nil, nil, err
		}
		if err := w.createBranch(ctx); err != nil {
			return nil, nil, err
		}
	} else {
		if demandRead(filepath.Join(home, "owner.json"), w) != nil || w.demandIdentity != identity || w.Epoch > c.Epoch || (w.Epoch == c.Epoch && w.Task != c.TaskID) || (c.BaseSHA != "" && c.BaseSHA != w.BaseSHA) || (w.verify(ctx) != nil && !(c.Command == protocol.DemandRelease && w.removed(ctx)) && w.recoverHead(ctx, c) != nil) {
			return nil, nil, errOwnership
		}
	}
	w.Epoch = c.Epoch
	w.Task = c.TaskID
	if err := w.save(); err != nil {
		return nil, nil, err
	}
	ok = true
	return w, release, nil
}

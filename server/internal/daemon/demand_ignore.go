package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

const constitutionPath = ".specify/memory/constitution.md"

var errConfig = errors.New("platform_configuration_changed")

type platformFile struct {
	Path, Initial, Digest, Owner string
	Mode                         uint32
	Selected                     bool
}
type platformManifest struct {
	baselineDigest  string
	Pending         bool `json:",omitempty"`
	Run, Head, Tree string
	Files           []platformFile
}

func (w *demandWorkspace) configFile(name string) (platformFile, error) {
	f := platformFile{Path: name}
	path := filepath.Join(w.Tree, name)
	for parent := filepath.Dir(path); parent != w.Tree; parent = filepath.Dir(parent) {
		if _, e := os.Lstat(parent); !os.IsNotExist(e) && !demandClean(parent) {
			return f, errConfig
		}
	}
	st, e := os.Lstat(path)
	if os.IsNotExist(e) {
		return f, nil
	}
	if e != nil || !st.Mode().IsRegular() {
		return f, errConfig
	}
	f.Mode = uint32(st.Mode().Perm() & 0111)
	f.Digest, e = demandFileHash(path)
	f.Initial = f.Digest
	return f, e
}
func (w *demandWorkspace) ignored(ctx context.Context, name string) (bool, error) {
	out, e := w.git(ctx, "check-ignore", "--no-index", "-v", "--", name)
	if e == nil {
		// Verbose mode also reports negated patterns. Local excludes and
		// nested ignore files cannot establish portable root rules.
		match, _, ok := strings.Cut(out, "\t")
		fields := strings.SplitN(match, ":", 3)
		if !ok || len(fields) != 3 {
			return false, errConfig
		}
		if strings.HasPrefix(fields[2], "!") {
			return false, nil
		}
		return name == constitutionPath || fields[0] == ".gitignore", nil
	}
	var exit *exec.ExitError
	if errors.As(e, &exit) && exit.ExitCode() == 1 {
		return false, nil
	}
	return false, errConfig
}
func (w *demandWorkspace) missingRules(ctx context.Context) ([]string, error) {
	var rules []string
	for _, dir := range []string{"specs/", ".multica/"} {
		ok, e := w.ignored(ctx, dir)
		if e != nil {
			return nil, e
		}
		if !ok {
			rules = append(rules, "/"+dir)
		}
	}
	for _, probe := range []string{constitutionPath, ".specify/feature.json", ".specify/memory/other", ".specify/memory/nested/constitution.md"} {
		ok, e := w.ignored(ctx, probe)
		if e != nil {
			return nil, e
		}
		if ok == (probe == constitutionPath) {
			rules = append(rules, "!/.specify/", "/.specify/*", "!/.specify/memory/", "/.specify/memory/*", "!/"+constitutionPath)
			break
		}
	}
	return rules, nil
}

// The server pins the initial manifest for the run. Only the working copy
// passed to QSpec and the temporary Git index includes a newly planned policy.
func (m *platformManifest) digest() string {
	if m.baselineDigest != "" {
		return m.baselineDigest
	}
	raw, _ := json.Marshal(m)
	return demandDigest(raw)
}

func (w *demandWorkspace) includePolicy(ctx context.Context, c *protocol.DemandContext) error {
	if w.Config == nil {
		return nil
	}
	policy := w.Config.Files[1]
	// A resumed planner may rewrite its first, still unaccepted output.
	// planningAddition only permits an addition relative to the prior tree.
	if policy.Owner != "absent" && !(c.RoleKey == "planning" && policy.Initial == "" && policy.Selected) {
		return nil
	}
	f, err := w.configFile(constitutionPath)
	if err != nil || f.Mode != 0 {
		return errConfig
	}
	if f.Digest == "" {
		return nil
	}
	if c.RoleKey != "planning" {
		if !demandHex.MatchString(c.PreviousTree) {
			return errConfig
		}
		if _, err := w.git(ctx, "cat-file", "-e", c.PreviousTree+":"+constitutionPath); err != nil {
			return errConfig
		}
	}
	w.Config.baselineDigest = w.Config.digest()
	f.Initial, f.Owner, f.Selected = "", "existing_untracked", true
	w.Config.Files[1] = f
	return nil
}

func (w *demandWorkspace) verifyConfig(ctx context.Context) error {
	if w.Config == nil {
		return nil
	}
	if rules, e := w.missingRules(ctx); e != nil || len(rules) > 0 {
		return errConfig
	}
	for _, f := range w.Config.Files {
		actual, e := w.configFile(f.Path)
		if e != nil || actual.Digest != f.Digest || actual.Mode != f.Mode {
			return errConfig
		}
	}
	paths, e := w.git(ctx, "ls-files", "--others", "--exclude-standard", "-z", "--", ".specify", "specs", ".multica")
	if e != nil || paths != "" && paths != constitutionPath+"\x00" {
		return errConfig
	}
	if paths, e = w.git(ctx, "diff", "--name-only", "HEAD", "--", ".specify", "specs", ".multica"); e != nil || paths != "" {
		return errConfig
	}
	return nil
}
func (w *demandWorkspace) sealConfig(ctx context.Context, path string, m platformManifest) error {
	m.Pending = false
	w.Config = &m
	if err := w.verifyConfig(ctx); err != nil {
		return err
	}
	raw, err := json.Marshal(m)
	if err != nil || atomicDemandFile(path, raw, 0600) != nil {
		return errConfig
	}
	return nil
}

func (w *demandWorkspace) ensureConfig(ctx context.Context, c *protocol.DemandContext) error {
	path := filepath.Join(w.bindingDir, "config.json")
	m := platformManifest{Run: w.RunID, Tree: w.Tree, Head: w.BaseSHA}
	var saved platformManifest
	if _, e := os.Lstat(path); !os.IsNotExist(e) {
		if demandRead(path, &saved) != nil || saved.Run != m.Run || saved.Tree != m.Tree || saved.Head != m.Head || len(saved.Files) != 2 || saved.Files[0].Path != ".gitignore" || saved.Files[1].Path != constitutionPath {
			return errConfig
		}
		if !saved.Pending {
			w.Config = &saved
			if err := w.includePolicy(ctx, c); err != nil {
				return err
			}
			return w.verifyConfig(ctx)
		}
		if c.BaseSHA != "" || c.Command == protocol.DemandDeliver {
			return errConfig
		}
		// A crash may have occurred on either side of the atomic replacement.
		current, err := w.configFile(".gitignore")
		expected := saved.Files[0]
		if err != nil || current.Mode != expected.Mode || !expected.Selected {
			return errConfig
		}
		if current.Digest == expected.Digest {
			return w.sealConfig(ctx, path, saved)
		}
		if current.Digest != expected.Initial {
			return errConfig
		}
	}
	if c.BaseSHA != "" || c.Command == protocol.DemandDeliver {
		return errConfig
	}
	if e := preflightManaged(ctx, w.Tree, w.BaseSHA); e != nil {
		return e
	}
	ignore, e := w.configFile(".gitignore")
	if e != nil {
		return e
	}
	if ignore.Initial != "" {
		if tracked, e := w.git(ctx, "ls-files", "--", ".gitignore"); e != nil || tracked == "" {
			return errConfig
		}
	}
	policy, e := w.configFile(constitutionPath)
	if e != nil {
		return e
	}
	tracked, e := w.git(ctx, "ls-files", "--", constitutionPath)
	if e != nil {
		return e
	}
	if policy.Digest != "" && tracked == "" {
		policy.Selected = true
		policy.Owner = "existing_untracked"
	} else if policy.Digest == "" {
		policy.Owner = "absent"
	} else {
		policy.Owner = "tracked"
	}
	rules, e := w.missingRules(ctx)
	if e != nil {
		return e
	}
	file := filepath.Join(w.Tree, ".gitignore")
	mode := os.FileMode(0644)
	var data []byte
	if len(rules) > 0 {
		if ignore.Initial != "" {
			st, e := os.Stat(file)
			if e != nil || st.Mode().Perm()&0222 == 0 {
				return errConfig
			}
			mode = st.Mode().Perm()
			data, e = os.ReadFile(file)
			if e != nil || demandDigest(data) != ignore.Initial || !utf8.Valid(data) || strings.ContainsRune(string(data), 0) {
				return errConfig
			}
		}
		nl := "\n"
		if strings.Contains(string(data), "\r\n") {
			nl = "\r\n"
		}
		if len(data) > 0 && data[len(data)-1] != '\n' {
			data = append(data, nl...)
		}
		data = append(data, strings.Join(rules, nl)+nl...)
		ignore.Digest = demandDigest(data)
		ignore.Selected = true
		ignore.Owner = "platform"
	}
	m.Files = []platformFile{ignore, policy}
	if saved.Pending && !slices.Equal(saved.Files, m.Files) {
		return errConfig
	}
	if ignore.Selected {
		m.Pending = true
		raw, _ := json.Marshal(m)
		if atomicDemandFile(path, raw, 0600) != nil {
			return errConfig
		}
		if current, e := w.configFile(".gitignore"); e != nil || current.Digest != ignore.Initial || current.Mode != ignore.Mode || atomicDemandFile(file, data, mode) != nil {
			return errConfig
		}
	}
	return w.sealConfig(ctx, path, m)
}

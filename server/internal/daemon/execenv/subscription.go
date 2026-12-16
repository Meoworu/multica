package execenv

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/multica-ai/multica/server/internal/skill"
)

// Native provider writers can alter frontmatter and create project files.
// Subscription entries must bypass all such writers, even on a resumed turn.
func nativeSkills(all []SkillContextForEnv) []SkillContextForEnv {
	pinned := func(s SkillContextForEnv) bool { return s.SnapshotID != "" }
	if !slices.ContainsFunc(all, pinned) {
		return all
	}
	return slices.DeleteFunc(slices.Clone(all), pinned)
}

func (env *Environment) installSubscriptions(provider string, all []SkillContextForEnv) error {
	if !slices.ContainsFunc(all, func(s SkillContextForEnv) bool { return s.SnapshotID != "" }) {
		return nil
	}
	if (provider != "codex" && provider != "claude") || !filepath.IsAbs(env.RootDir) || !filepath.IsAbs(env.WorkDir) {
		return errors.New("pinned skills require an isolated Codex or Claude execution environment")
	}
	root, err := filepath.EvalSymlinks(env.RootDir)
	if err != nil {
		return err
	}
	work, err := filepath.EvalSymlinks(env.WorkDir)
	if err != nil {
		return err
	}
	if isPathUnder(work, root) {
		return errors.New("pinned skill storage must be outside the project")
	}
	// The task-private tree becomes visible to the caller only after all files
	// are verified. No stable path from an earlier turn is opened for writing.
	stage, err := os.MkdirTemp(root, ".subscription-")
	if err != nil {
		return err
	}
	env.SubscriptionRoot = stage
	complete := false
	defer func() {
		if !complete {
			env.CleanupSubscriptions()
		}
	}()
	dirs := make(map[string]string)
	names := make([]string, 0, len(all))
	native := 0
	for _, s := range all {
		if s.SnapshotID == "" {
			if native >= len(env.PreparedSkillNames) {
				return errors.New("missing native skill names")
			}
			names = append(names, env.PreparedSkillNames[native])
			native++
			continue
		}
		if s.ID == "" || s.Content == "" || env.SkillDirectories[s.ID] != "" || dirs[s.ID] != "" {
			return errors.New("invalid or duplicate pinned skill")
		}
		dir, err := os.MkdirTemp(stage, "skill-")
		if err != nil {
			return err
		}
		if err := writeSubscriptionFile(dir, "SKILL.md", []byte(s.Content)); err != nil {
			return fmt.Errorf("skill %q: restore SKILL.md and retry: %w", s.Name, err)
		}
		for _, f := range s.Files {
			data := f.Bytes
			if data == nil {
				data = []byte(f.Content)
			}
			if !skill.IsSafeFilePath(f.Path) || !filepath.IsLocal(f.Path) || strings.EqualFold(f.Path, "SKILL.md") {
				return fmt.Errorf("skill %q: invalid supporting path, restore the pinned version", s.Name)
			}
			if err := writeSubscriptionFile(dir, f.Path, data); err != nil {
				return fmt.Errorf("skill %q: restore %q in the pinned version and retry: %w", s.Name, f.Path, err)
			}
		}
		dirs[s.ID] = dir
		names = append(names, filepath.Base(dir))
	}
	if err := setSubscriptionDirectoryMode(stage, 0o500); err != nil {
		return err
	}
	for id, dir := range dirs {
		env.SkillDirectories[id] = dir
	}
	env.PreparedSkillNames = names
	complete = true
	return nil
}

func writeSubscriptionFile(dir, path string, data []byte) error {
	full := filepath.Join(dir, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(full, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o400)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(data)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return err
	}
	check, err := os.ReadFile(full)
	if err != nil || !bytes.Equal(check, data) {
		return errors.New("resource verification failed")
	}
	return nil
}

func setSubscriptionDirectoryMode(dir string, mode fs.FileMode) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	return fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return root.Chmod(filepath.FromSlash(path), mode)
		}
		return nil
	})
}

// CleanupSubscriptions removes only the per-turn expansion. The authoritative
// server snapshot and the verified download cache remain available on resume.
func (env *Environment) CleanupSubscriptions() {
	if env == nil || env.SubscriptionRoot == "" {
		return
	}
	dir := env.SubscriptionRoot
	env.SubscriptionRoot = ""
	parent, err := filepath.EvalSymlinks(env.RootDir)
	if err != nil || filepath.Dir(dir) != parent || !strings.HasPrefix(filepath.Base(dir), ".subscription-") {
		return
	}
	if info, err := os.Lstat(dir); err == nil && info.IsDir() {
		_ = setSubscriptionDirectoryMode(dir, 0o700)
	}
	if err := os.RemoveAll(dir); err != nil && env.logger != nil {
		env.logger.Warn("remove temporary subscription resources", "error", err)
	}
}

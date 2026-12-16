package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	skillpkg "github.com/multica-ai/multica/server/internal/skill"
	"github.com/multica-ai/multica/server/pkg/skillbundle"
)

type SkillBundleCache struct {
	root      string
	rename    func(string, string) error
	removeAll func(string) error
	mu        sync.Mutex
	locks     map[string]*sync.Mutex
}

func NewSkillBundleCache(root string) *SkillBundleCache {
	return &SkillBundleCache{
		root:      root,
		rename:    os.Rename,
		removeAll: os.RemoveAll,
		locks:     make(map[string]*sync.Mutex),
	}
}

func (c *SkillBundleCache) Load(workspaceID string, ref SkillRefData) (SkillData, bool) {
	if c == nil || c.root == "" {
		return SkillData{}, false
	}
	keyPath := c.bundlePath(workspaceID, ref)
	data, err := os.ReadFile(keyPath)
	if err != nil {
		return SkillData{}, false
	}
	var bundle SkillData
	if err := json.Unmarshal(data, &bundle); err != nil || !validateSkillBundle(ref, bundle) {
		_ = os.Remove(keyPath)
		return SkillData{}, false
	}
	return bundle, true
}

func (c *SkillBundleCache) Store(workspaceID string, bundle SkillData) error {
	if c == nil || c.root == "" {
		return nil
	}
	ref := SkillRefData{ID: bundle.ID, Source: bundle.Source, Hash: bundle.Hash, SnapshotID: bundle.SnapshotID}
	dir := filepath.Dir(c.bundlePath(workspaceID, ref))
	tmp, err := os.MkdirTemp(filepath.Dir(dir), ".bundle-*")
	if err != nil {
		if mkErr := os.MkdirAll(filepath.Dir(dir), 0o755); mkErr != nil {
			return mkErr
		}
		tmp, err = os.MkdirTemp(filepath.Dir(dir), ".bundle-*")
		if err != nil {
			return err
		}
	}
	defer os.RemoveAll(tmp)

	data, err := json.Marshal(bundle)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(tmp, "bundle.json"), data, 0o644); err != nil {
		return err
	}
	if err := c.removeAll(dir); err != nil {
		return err
	}
	if err := c.rename(tmp, dir); err != nil {
		if !errors.Is(err, fs.ErrExist) {
			return err
		}
		if err := c.removeAll(dir); err != nil {
			return err
		}
		if err := c.rename(tmp, dir); err != nil {
			return err
		}
	}
	return nil
}

func (c *SkillBundleCache) WithRefLock(workspaceID string, ref SkillRefData, fn func() error) error {
	if c == nil {
		return fn()
	}
	key := workspaceID + "\x00" + ref.Source + "\x00" + ref.ID + "\x00" + ref.SnapshotID + "\x00" + ref.Hash
	lock := c.lockForKey(key)
	lock.Lock()
	defer lock.Unlock()
	return fn()
}

func (c *SkillBundleCache) lockForKey(key string) *sync.Mutex {
	c.mu.Lock()
	defer c.mu.Unlock()
	if lock := c.locks[key]; lock != nil {
		return lock
	}
	lock := &sync.Mutex{}
	c.locks[key] = lock
	return lock
}

func (c *SkillBundleCache) bundlePath(workspaceID string, ref SkillRefData) string {
	root := c.root
	if ref.SnapshotID != "" {
		root = filepath.Join(root, "snapshots", safeCacheSegment(ref.SnapshotID))
	}
	return filepath.Join(
		root,
		safeCacheSegment(workspaceID),
		safeCacheSegment(ref.Source),
		safeCacheSegment(ref.ID),
		safeCacheSegment(ref.Hash),
		"bundle.json",
	)
}

func (file SkillFileData) rawContent() string {
	if file.Bytes != nil {
		return string(file.Bytes)
	}
	return file.Content
}

func validateSkillBundle(ref SkillRefData, bundle SkillData) bool {
	if bundle.ID != ref.ID || bundle.Source != ref.Source || bundle.SnapshotID != ref.SnapshotID || bundle.Hash != ref.Hash || len(bundle.Files) != ref.FileCount {
		return false
	}
	if bundle.SnapshotID != "" && (bundle.Source != skillbundle.SourceWorkspace || bundle.ID == "" || bundle.Content == "") {
		return false
	}
	for _, f := range bundle.Files {
		if !safeSkillFilePath(f.Path) || f.Bytes != nil && (bundle.SnapshotID == "" || f.Content != "") {
			return false
		}
	}
	actual := skillRefFromBundle(bundle)
	if actual.Hash != ref.Hash || ref.SizeBytes > 0 && actual.SizeBytes != ref.SizeBytes {
		return false
	}
	if ref.SnapshotID != "" {
		if bundle.SizeBytes != actual.SizeBytes {
			return false
		}
		declared := make(map[string]SkillFileData, len(bundle.Files))
		for _, f := range bundle.Files {
			declared[f.Path] = f
		}
		if len(declared) != len(bundle.Files) {
			return false
		}
		if len(ref.Files) > 0 {
			if len(ref.Files) != len(actual.Files) {
				return false
			}
			for _, expected := range ref.Files {
				file, found := declared[expected.Path]
				if !found || file.SHA256 != expected.SHA256 || file.SizeBytes != expected.SizeBytes {
					return false
				}
			}
		}
		for _, f := range actual.Files {
			d := declared[f.Path]
			if d.SHA256 != f.SHA256 || d.SizeBytes != f.SizeBytes {
				return false
			}
		}
	}
	return true
}

func safeSkillFilePath(p string) bool {
	return skillpkg.IsSafeFilePath(p)
}

func safeCacheSegment(s string) string {
	var b strings.Builder
	if s == "" {
		return "_"
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z':
			b.WriteRune(r)
		case r >= 'A' && r <= 'Z':
			b.WriteRune(r)
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '-' || r == '_' || r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := b.String()
	if out == "." || out == ".." {
		return fmt.Sprintf("_%s", out)
	}
	return out
}

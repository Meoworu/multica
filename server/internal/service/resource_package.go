package service

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/internal/skill"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

type ResourceFile struct {
	Path    string `json:"path"`
	Mode    string `json:"mode"`
	Content []byte `json:"content"`
}
type ResourceManifest struct {
	SchemaVersion int               `json:"schemaVersion"`
	Version       string            `json:"qspecVersion"`
	Files         map[string]string `json:"files"`
}
type ResourcePackage struct {
	Manifest  ResourceManifest
	Files     map[string][]byte
	Skills    map[string]string
	Agents    []ResourceAgent
	Squads    []ResourceSquad
	Workflows map[string]ResourceWorkflow
}
type ResourceDigestError struct{ ResourcePathError }

func (e ResourceDigestError) Unwrap() error { return e.ResourcePathError }

type ResourcePathError string

func (e ResourcePathError) Error() string { return "invalid resource file: " + string(e) }

// JSON object keys must be unique before decoding into maps or structs.
func uniqueJSON(raw []byte, target any) bool {
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var value func(int) bool
	value = func(depth int) bool {
		if depth > 64 {
			return false
		}
		tok, err := d.Token()
		if err != nil {
			return false
		}
		if _, ok := tok.(json.Delim); !ok {
			return true
		}
		keys := map[string]bool{}
		for d.More() {
			if tok == json.Delim('{') {
				k, err := d.Token()
				if err != nil {
					return false
				}
				key, ok := k.(string)
				if !ok || keys[key] {
					return false
				}
				keys[key] = true
			}
			if !value(depth + 1) {
				return false
			}
		}
		_, err = d.Token()
		return err == nil
	}
	if !value(0) {
		return false
	}
	if _, err := d.Token(); err != io.EOF {
		return false
	}
	return json.Unmarshal(raw, target) == nil
}

func ParseResourcePackage(raw []byte, files []ResourceFile) (*ResourcePackage, error) {
	p := &ResourcePackage{Files: map[string][]byte{}, Skills: map[string]string{}, Workflows: map[string]ResourceWorkflow{}}
	const manifest = ResourcePathError("manifest.json")
	if len(raw) > 2<<20 || !uniqueJSON(raw, &p.Manifest) || p.Manifest.SchemaVersion != 1 || len(files) > 4096 || len(files) == 0 || len(files) != len(p.Manifest.Files) {
		return nil, manifest
	}
	folded := map[string]string{}
	dirs := map[string]bool{}
	total := 0
	for _, f := range files {
		path := f.Path
		total += len(f.Content)
		if path == "manifest.json" || !validResourcePath(path) || !skill.IsSafeFilePath(path) || total > 16<<20 || (f.Mode != "100644" && f.Mode != "100755") {
			return nil, ResourcePathError(path)
		}
		if p.Manifest.Files[path] != fmt.Sprintf("%x", sha256.Sum256(f.Content)) {
			return nil, ResourceDigestError{ResourcePathError(path)}
		}
		parts := strings.Split(path, "/")
		for i := range parts {
			prefix := strings.Join(parts[:i+1], "/")
			key := cases.Fold().String(norm.NFC.String(prefix))
			if prev, seen := folded[key]; seen && (prev != prefix || !dirs[key] || i == len(parts)-1) {
				return nil, ResourcePathError(path)
			}
			folded[key] = prefix
			dirs[key] = i < len(parts)-1
		}
		p.Files[path] = f.Content
		if parts[0] == "skills" {
			if len(parts) < 3 || (len(parts) > 3 && strings.EqualFold(parts[len(parts)-1], "SKILL.md")) {
				return nil, ResourcePathError(path)
			}
			if len(parts) == 3 && parts[2] == "SKILL.md" {
				name, desc := skill.ParseSkillFrontmatter(string(f.Content))
				if name != parts[1] || !utf8.Valid(f.Content) || bytes.IndexByte(f.Content, 0) >= 0 {
					return nil, ResourcePathError(path)
				}
				p.Skills[name] = desc
			}
		}
	}
	for path := range p.Files {
		if strings.HasPrefix(path, "skills/") {
			if _, ok := p.Skills[strings.Split(path, "/")[1]]; !ok {
				return nil, ResourcePathError(path)
			}
		}
	}
	return p, p.resolveBindings()
}

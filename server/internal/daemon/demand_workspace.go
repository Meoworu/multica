package daemon

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

var errOwnership = errors.New("workspace_conflict")
var demandUUID = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")
var demandPMO = regexp.MustCompile("^(FD|PT|TRAIN)-[0-9]+$")

type demandIdentity struct {
	Issue, Source, Tree, Branch, Remote, PMO string
}
type demandWorkspace struct {
	demandIdentity
	Materials                  map[string]string
	MaterialState              *protocol.MaterialState
	UI                         materialUI
	MaterialDigest, TechDocURL string
	SourceRevision             int64
	BaseSHA, RunID, FeatureRel string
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
func demandFileHash(path string) (string, error) {
	if !demandClean(path) {
		return "", errOwnership
	}
	f, e := os.Open(path)
	if e != nil {
		return "", e
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() {
		return "", errOwnership
	}
	h := sha256.New()
	_, e = io.Copy(h, f)
	return fmt.Sprintf("%x", h.Sum(nil)), e
}

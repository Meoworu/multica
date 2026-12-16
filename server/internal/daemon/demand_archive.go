package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var errArchive = errors.New("archive_failed")

type demandArchiveItem struct {
	Path string `json:"relative_path"`
	SHA  string `json:"sha256"`
	Size int64  `json:"size_bytes"`
}
type demandArchive struct {
	Manifest string
	Items    []demandArchiveItem
	Deleted  map[string]bool
}

func (d *Daemon) archiveDemand(ctx context.Context, w *demandWorkspace, t Task) (map[string]any, error) {
	for rel, want := range w.Materials {
		actual, err := demandFileHash(filepath.Join(w.Tree, rel))
		if err != nil || actual != want {
			return nil, errArchive
		}
	}
	if _, err := w.reviewPatch(); err != nil {
		return nil, err
	}
	items, e := w.inventory(ctx)
	if e != nil {
		return nil, e
	}
	if !w.validAcceptanceFiles(items) {
		return nil, errArchive
	}
	manifest := demandMapDigest(items)
	token := d.client.Token()
	if token == "" {
		return nil, errArchive
	}
	for _, i := range items {
		q := url.Values{"demand_id": {w.ID}, "epoch": {strconv.FormatInt(w.Epoch, 10)}, "revision": {strconv.FormatInt(t.Demand.Revision, 10)}, "run_id": {w.RunID}, "manifest_digest": {manifest}, "relative_path": {i.Path}, "sha256": {i.SHA}}
		path := d.client.baseURL + "/api/daemon/tasks/" + url.PathEscape(t.ID) + "/demand/archive?" + q.Encode()
		if d.client.transferDemand(ctx, token, path, filepath.Join(w.Tree, i.Path), i) != nil {
			return nil, errArchive
		}
	}
	if e = demandSave(filepath.Join(w.home(), "archive.json"), demandArchive{manifest, items, map[string]bool{}}); e != nil {
		return nil, errArchive
	}
	return map[string]any{"manifest_digest": manifest, "file_count": len(items)}, nil
}
func (c *Client) transferDemand(ctx context.Context, token, path, local string, i demandArchiveItem) error {
	if !demandClean(local) {
		return errArchive
	}
	f, e := os.Open(local)
	if e != nil {
		return e
	}
	defer f.Close()
	for _, method := range []string{"POST", "GET"} {
		var r io.Reader
		if method == "POST" {
			r = f
			if i.Size == 0 {
				r = http.NoBody
			}
		}
		req, e := http.NewRequestWithContext(ctx, method, path, r)
		if e != nil {
			return e
		}
		req.Header.Set("Authorization", "Bearer "+token)
		c.setIdentityHeaders(req)
		if method == "POST" {
			req.ContentLength = i.Size
			req.Header.Set("Content-Type", "application/octet-stream")
		}
		res, e := c.client.Do(req)
		if e != nil {
			return e
		}
		if res.StatusCode/100 != 2 {
			res.Body.Close()
			return errArchive
		}
		if method == "POST" {
			var a struct {
				ID string `json:"attachment_id"`
			}
			e = json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&a)
			res.Body.Close()
			if e != nil || a.ID == "" {
				return errArchive
			}
		} else {
			h := sha256.New()
			n, e := io.Copy(h, io.LimitReader(res.Body, i.Size+1))
			res.Body.Close()
			if e != nil || n != i.Size || fmt.Sprintf("%x", h.Sum(nil)) != i.SHA {
				return errArchive
			}
		}
	}
	return nil
}
func demandArtifact(w *demandWorkspace, rel string) bool {
	if !strings.HasPrefix(rel, w.FeatureRel+"/") {
		return false
	}
	suffix := strings.TrimPrefix(rel, w.FeatureRel+"/")
	switch suffix {
	case "spec.md", "plan.md", "tasks.md", "validation-plan.json", "acceptance-items.json", "task-validation.json", "research.md", "data-model.md", "quickstart.md":
		return true
	}
	if strings.HasPrefix(suffix, "materials/") {
		hash, registered := w.Materials[rel]
		return registered && hash != ""
	}
	prefix := "runs/" + w.RunID + "/"
	if !strings.HasPrefix(suffix, prefix) {
		return false
	}
	name := strings.TrimPrefix(suffix, prefix)
	if demandUIArtifact.MatchString(name) || demandManualArtifact.MatchString(name) {
		return true
	}
	switch name {
	case "review-round.json", "implementation-approval.json", "implementation-result.json", "implementation-attempt.json", "manual-delivery.json", "flash-acceptance-environment.json", "flash-candidate-installation.json", "state.json", "materials.json", "flash-final.json", "flash-review-candidate.json", "flash-baseline.json", "verification-selection.json", "review-scope.json", "review-gate-report.md", "manual-delivery-report.json", "delivery-validation.json", "delivery-receipt.json", "speckit-fe-beta.json", "flash-final-confirmation.json", "ui-case-session.json", "ui-session-report.json", "ui-case-reporting.json":
		return true
	}
	return false
}

// The review patch is reproducible and may contain source code. Keep only the
// bound review record in the archive and journal the exact local patch for cleanup.
func (w *demandWorkspace) reviewPatch() (string, error) {
	path := filepath.Join(w.runDir(), "review.diff")
	if st, err := os.Lstat(path); os.IsNotExist(err) {
		return "", nil
	} else if err != nil || !st.Mode().IsRegular() {
		return "", errArchive
	}
	var round struct {
		Binding struct{ RunID, Branch, Head, CandidateTree, PatchDigest string }
	}
	var final demandFinal
	hash, err := demandFileHash(path)
	if err != nil || demandRead(filepath.Join(w.runDir(), "review-round.json"), &round) != nil ||
		demandRead(filepath.Join(w.runDir(), "flash-final.json"), &final) != nil ||
		round.Binding.RunID != w.RunID || round.Binding.Branch != w.Branch || round.Binding.Head != w.BaseSHA ||
		round.Binding.CandidateTree != final.CandidateTree || !demandHex.MatchString(final.CandidateTree) || round.Binding.PatchDigest != hash {
		return "", errArchive
	}
	return hash, nil
}

var demandUIArtifact = regexp.MustCompile(`^ui-rounds/[1-9][0-9]{0,8}/ui-(case-session|session-report)\.json$`)
var demandManualArtifact = regexp.MustCompile(`^manual-evidence/[0-9a-f]{32}\.(png|jpg|bin)$`)

// Validate nested evidence before the first upload. During interrupted cleanup
// the verified manifest remains authoritative even if the report is gone.
func (w *demandWorkspace) validAcceptanceFiles(items []demandArchiveItem) bool {
	prefix := w.FeatureRel + "/runs/" + w.RunID + "/"
	hashes := map[string]string{}
	for _, item := range items {
		hashes[item.Path] = item.SHA
	}
	attachments := map[string]string{}
	if hashes[prefix+"manual-delivery-report.json"] != "" {
		var report struct {
			Items []struct {
				Evidence []struct{ Path, Digest string }
			}
		}
		if demandRead(filepath.Join(w.runDir(), "manual-delivery-report.json"), &report) != nil {
			return false
		}
		for _, item := range report.Items {
			for _, ev := range item.Evidence {
				if ev.Digest == "" || hashes[ev.Path] != ev.Digest {
					return false
				}
				attachments[ev.Path] = ev.Digest
			}
		}
	}
	for _, item := range items {
		name := strings.TrimPrefix(item.Path, prefix)
		if demandManualArtifact.MatchString(name) && attachments[item.Path] != item.SHA {
			return false
		}
		if !demandUIArtifact.MatchString(name) {
			continue
		}
		folder := filepath.Dir(item.Path)
		var session struct {
			RunID, ReportDigest, ReportPath string
			Identity                        struct{ Round, Issue string }
		}
		report := folder + "/ui-session-report.json"
		if demandRead(filepath.Join(w.Tree, folder, "ui-case-session.json"), &session) != nil || session.RunID != w.RunID ||
			session.Identity.Issue != w.Issue || session.Identity.Round != filepath.Base(folder) ||
			session.ReportPath != report || session.ReportDigest == "" || session.ReportDigest != hashes[report] {
			return false
		}
	}
	return true
}

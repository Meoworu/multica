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
	items, e := w.inventory(ctx)
	if e != nil {
		return nil, e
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
	switch strings.TrimPrefix(suffix, prefix) {
	case "state.json", "materials.json", "flash-final.json", "flash-review-candidate.json", "flash-baseline.json", "verification-selection.json", "review-scope.json", "review-gate-report.md", "manual-delivery-report.json", "delivery-validation.json", "delivery-receipt.json", "speckit-fe-beta.json", "flash-final-confirmation.json", "ui-case-session.json", "ui-session-report.json", "ui-case-reporting.json":
		return true
	}
	return false
}

package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/internal/agentquestion"
	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Reconcile before the daemon reports completion and retires the task token.
// Never guess the result of a timed-out lookup or replay a business task.
func reconcileTaskQuestions(ctx context.Context, dir string, task Task, token, baseURL string, pending *string) error {
	if task.IssueID == "" || token == "" || dir == "" {
		return nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var failures error
	var unresolved []protocol.QuestionEnvelope
	defer func() {
		if len(unresolved) > 0 {
			data, _ := json.Marshal(unresolved)
			*pending = string(data)
		}
	}()
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !strings.HasPrefix(entry.Name(), cli.QuestionEnvelopePrefix) {
			continue
		}
		f, err := root.Open(entry.Name())
		if err != nil {
			continue
		}
		var q protocol.QuestionEnvelope
		err = json.NewDecoder(io.LimitReader(f, 1<<20)).Decode(&q)
		f.Close()
		if err != nil || q.Task != task.ID || q.Issue != task.IssueID || q.Key == "" {
			continue
		}
		body, err := agentquestion.Normalize(q.Payload)
		if err != nil {
			continue
		}
		client := cli.NewAPIClient(baseURL, task.WorkspaceID, token)
		client.AgentID = task.AgentID
		client.TaskID = task.ID
		path := "/api/issues/" + url.PathEscape(task.IssueID) + "/comments"
		lookup := path + "/idempotent"
		post := map[string]any{"content": body.Text, "question": agentquestion.Payload{Questions: body.Questions}}
		if q.Parent != "" {
			lookup += "?parent_id=" + url.QueryEscape(q.Parent)
			post["parent_id"] = q.Parent
		}
		headers := map[string]string{"Idempotency-Key": q.Key}
		var saved map[string]any
		h, err := client.GetJSONWithRequestHeaders(ctx, lookup, headers, &saved)
		if err == nil && h.Get("Idempotent-Replayed") == "true" && saved["question"] != nil {
			continue
		}
		var rejection *cli.HTTPError
		if !errors.As(err, &rejection) || rejection.StatusCode != http.StatusNotFound || !strings.Contains(rejection.Body, "no comment has been posted with this Idempotency-Key") {
			unresolved = append(unresolved, q)
			failures = errors.New("question delivery unverified")
			continue
		}
		// Sync a missing envelope only. Its owner decides whether to resend.
		post["type"] = "stage_question"
		if _, err = client.PostJSONWithHeaders(ctx, path, post, headers, &saved); err != nil {
			unresolved = append(unresolved, q)
			failures = errors.New("question delivery status sync failed")
		}
	}
	return failures
}

// Checkpoint each acknowledged prefix before posting the terminal result.
// A lost terminal response must not cause staging against an already closed task.
func (d *Daemon) syncPendingQuestions(ctx context.Context, report *terminalTaskReport, persisted bool) error {
	var raw []json.RawMessage
	if err := json.Unmarshal([]byte(report.pendingQuestions), &raw); err != nil || len(raw) == 0 {
		return errors.New("invalid pending question queue")
	}
	seen := make(map[string]bool)
	pending := raw[:0]
	for _, q := range raw {
		key := string(q)
		if !seen[key] {
			seen[key] = true
			pending = append(pending, q)
		}
	}
	for len(pending) > 0 {
		size, n := 2, 0
		for n < len(pending) && n < 32 {
			next := size + len(pending[n])
			if n > 0 {
				next++
			}
			if next > 2<<20 {
				break
			}
			size = next
			n++
		}
		if n == 0 {
			return errors.New("pending question exceeds batch size limit")
		}
		var ack struct {
			Synced bool `json:"synced"`
		}
		err := d.client.postJSON(ctx, "/api/daemon/tasks/"+url.PathEscape(report.taskID)+"/pending-questions", pending[:n], &ack)
		var rejected *requestError
		if errors.As(err, &rejected) && rejected.StatusCode == http.StatusNotFound {
			// Old routers lack the route. Hosted servers explicitly disable it.
			if rejected.Body == "404 page not found" || (!d.client.localControl && rejected.Body == `{"error":"unavailable"}`) {
				return nil
			}
		}
		// Staging failures are not permanent rejections of the terminal report.
		if err != nil {
			return fmt.Errorf("pending question sync failed: %v", err)
		}
		if !ack.Synced {
			return errors.New("pending question sync unconfirmed")
		}
		pending = pending[n:]
		remaining := ""
		if len(pending) > 0 {
			data, err := json.Marshal(pending)
			if err != nil {
				return err
			}
			remaining = string(data)
		}
		if persisted {
			if err := d.terminalReports.checkpointQuestions(*report, remaining); err != nil {
				return err
			}
		}
		report.pendingQuestions = remaining
	}
	return nil
}

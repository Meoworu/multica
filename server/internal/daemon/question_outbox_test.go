package daemon

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/multica-ai/multica/server/internal/agentquestion"
	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestQuestionOutboxReconcilesBeforeRelease(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MULTICA_QUESTION_OUTBOX", dir)
	task := Task{ID: "run", IssueID: "issue", WorkspaceID: "ws", AgentID: "agent"}
	for _, key := range []string{"saved", "missing", "unknown"} {
		q := protocol.QuestionEnvelope{Task: task.ID, Issue: task.IssueID, Key: key, Payload: agentquestion.Payload{Questions: []agentquestion.Question{{ID: "a", Title: "Which?", Options: []agentquestion.Option{{ID: "one", Label: "One"}, {ID: "two", Label: "Two"}}}}}}
		if err := cli.RetainQuestion(q); err != nil {
			t.Fatal(err)
		}
	}
	var posted atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("Idempotency-Key")
		if r.Method == "GET" {
			switch key {
			case "saved":
				w.Header().Set("Idempotent-Replayed", "true")
				w.Write([]byte(`{"question":{}}`))
			case "missing":
				http.Error(w, "no comment has been posted with this Idempotency-Key", 404)
			default:
				http.Error(w, "unknown", 503)
			}
			return
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || key != "missing" || body["type"] != "stage_question" || r.URL.Path != "/api/issues/issue/comments" {
			t.Error("incorrect stage request")
		}
		posted.Add(1)
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	var pending string
	if err := reconcileTaskQuestions(t.Context(), dir, task, "mat_fixture", srv.URL, &pending); err == nil || posted.Load() != 1 {
		t.Fatalf("expected one missing and one unresolved, got %d, %v", posted.Load(), err)
	}
	var remaining []protocol.QuestionEnvelope
	if json.Unmarshal([]byte(pending), &remaining) != nil || len(remaining) != 1 || remaining[0].Key != "unknown" {
		t.Fatal("lost unverified question")
	}
}

func TestPendingQuestionBatches(t *testing.T) {
	var questions []protocol.QuestionEnvelope
	for i := 0; i < 33; i++ {
		questions = append(questions, protocol.QuestionEnvelope{Key: strconv.Itoa(i)})
	}
	questions = append(questions, questions[0])
	for range 3 {
		questions = append(questions, protocol.QuestionEnvelope{Key: "0", Parent: strconv.Itoa(len(questions)), Payload: agentquestion.Payload{Text: strings.Repeat("界", 250000)}})
	}
	raw, _ := json.Marshal(questions)
	report := terminalTaskReport{taskID: "task", kind: terminalTaskReportFail, pendingQuestions: string(raw)}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if !strings.HasSuffix(r.URL.Path, "/pending-questions") {
			if n != 5 {
				t.Errorf("early terminal request %d", n)
			}
			w.Write([]byte(`{}`))
			return
		}
		var batch []protocol.QuestionEnvelope
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&batch) != nil || len(batch) > 32 {
			t.Error("oversize batch")
		}
		if n == 2 {
			http.Error(w, "invalid", 400)
			return
		}
		if len(batch) != map[int32]int{1: 32, 3: 3, 4: 1}[n] {
			t.Errorf("batch %d size %d", n, len(batch))
		}
		w.Write([]byte(`{"synced":true}`))
	}))
	defer srv.Close()
	d := Daemon{client: NewClient(srv.URL), terminalReports: newTerminalReportStore(Config{WorkspacesRoot: t.TempDir(), ServerBaseURL: srv.URL})}
	if err := d.terminalReports.enqueue(report); err != nil {
		t.Fatal(err)
	}
	err := d.sendTerminalTaskReport(t.Context(), &report, true, nil)
	if _, permanent := terminalReportPermanentRejection(err); err == nil || permanent || calls.Load() != 2 {
		t.Fatalf("expected pending sync, got %v", err)
	}
	items, listErr := d.terminalReports.list()
	if listErr != nil || len(items) != 1 {
		t.Fatal("missing queued questions", listErr)
	}
	report = items[0].report
	if err = d.sendTerminalTaskReport(t.Context(), &report, true, nil); err != nil || calls.Load() != 5 {
		t.Fatalf("retry: %v calls %d", err, calls.Load())
	}
}

func TestPendingQuestionAcknowledgement(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		code                 int
		body                 string
		local, allowTerminal bool
	}{
		{"legacy", 404, "404 page not found", true, true},
		{"hosted", 404, `{"error":"unavailable"}`, false, true},
		{"local unavailable", 404, `{"error":"unavailable"}`, true, false},
		{"task missing", 404, `{"error":"task not found"}`, true, false},
		{"missing ack", 200, `{}`, true, false},
		{"negative ack", 200, `{"synced":false}`, true, false},
		{"forbidden", 403, "forbidden", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.code)
				w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			d := Daemon{client: NewClient(srv.URL)}
			d.client.localControl = tc.local
			report := terminalTaskReport{taskID: "task", pendingQuestions: `[{"Key":"pending"}]`}
			err := d.syncPendingQuestions(t.Context(), &report, false)
			if _, permanent := terminalReportPermanentRejection(err); permanent || (err == nil) != tc.allowTerminal {
				t.Fatalf("unexpected sync outcome: %v", err)
			}
		})
	}
}

package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/localworkbench"
)

func TestLocalSendCodeDoesNotDeliverOrLogCredentials(t *testing.T) {
	t.Setenv("MULTICA_LOCAL_MODE", "1")
	h := &Handler{}
	recorder := httptest.NewRecorder()
	h.SendCode(recorder, httptest.NewRequest(http.MethodPost, "/auth/send-code", strings.NewReader(`{"email":"owner@local.invalid"}`)))
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("got %d, want forbidden", recorder.Code)
	}
}

func TestLocalOwnerChallengeConcurrencyReplayAndExpiry(t *testing.T) {
	ctx := t.Context()
	var existing int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM "user" WHERE email=$1`, localworkbench.OwnerEmail).Scan(&existing); err != nil {
		t.Fatal(err)
	}
	if existing != 0 {
		t.Fatal("local owner fixture already exists; refusing to alter it")
	}
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM verification_code WHERE email=$1`, localworkbench.OwnerEmail).Scan(&existing); err != nil {
		t.Fatal(err)
	}
	if existing != 0 {
		t.Fatal("local challenge fixture already exists; refusing to alter it")
	}
	t.Cleanup(func() {
		cleanupCtx := context.WithoutCancel(ctx)
		testPool.Exec(cleanupCtx, `DELETE FROM verification_code WHERE email=$1`, localworkbench.OwnerEmail)
		testPool.Exec(cleanupCtx, `DELETE FROM verification_code_lockout WHERE email=$1`, localworkbench.OwnerEmail)
		testPool.Exec(cleanupCtx, `DELETE FROM "user" WHERE email=$1`, localworkbench.OwnerEmail)
	})
	issue := func() (string, error) {
		connection, err := testPool.Acquire(ctx)
		if err != nil {
			return "", err
		}
		defer connection.Release()
		return localworkbench.IssueCode(ctx, connection.Conn())
	}
	var group sync.WaitGroup
	codes := make(chan string, 2)
	for range 2 {
		group.Go(func() {
			code, err := issue()
			if err == nil {
				codes <- code
			}
		})
	}
	group.Wait()
	close(codes)
	var code string
	count := 0
	for received := range codes {
		code = received
		count++
	}
	if count != 1 {
		t.Fatalf("got %d successful challenges, want one", count)
	}
	verify := func(code string) *httptest.ResponseRecorder {
		body, err := json.Marshal(map[string]string{"email": localworkbench.OwnerEmail, "code": code})
		if err != nil {
			t.Fatal(err)
		}
		response := httptest.NewRecorder()
		testHandler.VerifyCode(response, httptest.NewRequest(http.MethodPost, "/auth/verify-code", strings.NewReader(string(body))).WithContext(ctx))
		return response
	}
	if response := verify(code); response.Code != http.StatusOK {
		t.Fatalf("first verification status %d", response.Code)
	}
	if response := verify(code); response.Code != http.StatusBadRequest {
		t.Fatalf("replayed verification status %d", response.Code)
	}
	newCode, err := issue()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(ctx, `UPDATE verification_code SET expires_at=$2 WHERE email=$1 AND used=false`, localworkbench.OwnerEmail, time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if response := verify(newCode); response.Code != http.StatusBadRequest {
		t.Fatalf("expired verification status %d", response.Code)
	}
}

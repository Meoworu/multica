package main

import (
	"bytes"
	"context"
	"testing"
)

func TestLocalOperationsFailClosed(t *testing.T) {
	for _, operation := range [][]string{{"auth"}, {"relay", "api"}, {"relay", "web"}} {
		t.Setenv("MULTICA_LOCAL_MODE", "")
		var out bytes.Buffer
		if err := run(t.Context(), operation, bytes.NewReader(nil), &out); err == nil || out.Len() != 0 {
			t.Fatal("disabled local mode accepted an operation")
		}
	}
	t.Setenv("MULTICA_LOCAL_MODE", "1")
	for _, operation := range [][]string{{}, {"relay", "postgres"}, {"relay", "example.com:443"}, {"auth", "another-owner"}} {
		if err := run(context.Background(), operation, bytes.NewReader(nil), &bytes.Buffer{}); err == nil {
			t.Fatalf("accepted unsupported operation %v", operation)
		}
	}
}

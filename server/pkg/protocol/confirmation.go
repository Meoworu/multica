package protocol

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/multica-ai/multica/server/internal/agentquestion"
	"io"
	"slices"
	"strings"
	"unicode/utf8"
)

func UniqueJSON(raw []byte, target any) bool {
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

func FindingsDigest(f []Finding) string {
	raw, _ := json.Marshal(f)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}
func (r *Confirmation) Valid(role, question string) bool {
	if r == nil || r.Version != 1 || (role != "planning" && role != "product") {
		return false
	}
	if r.Questions != nil {
		if r.Analysis != nil || r.Kind != "ask" {
			return false
		}
		normalized, err := agentquestion.Normalize(agentquestion.Payload{Questions: r.Questions})
		if err != nil {
			return false
		}
		r.Questions = normalized.Questions
		if r.QuestionDigest != "" && r.QuestionDigest != r.QuestionsDigest(question) {
			return false
		}
		r.QuestionDigest = r.QuestionsDigest(question)
	} else if r.QuestionDigest != "" {
		return false
	}
	switch r.Kind {
	case "ask":
		if strings.TrimSpace(question) == "" || r.Next != "" {
			return false
		}
	case "complete":
		if question != "" || r.QuestionID != "" {
			return false
		}
		if role == "product" {
			return r.Next == "planning" && r.Analysis == nil
		}
		if r.Next == "product" {
			return r.Analysis == nil
		}
		if r.Next != "developer" || r.Analysis == nil {
			return false
		}
	default:
		return false
	}
	a := r.Analysis
	if a == nil {
		return true
	}
	if role != "planning" || a.Findings == nil || len(a.ArtifactDigest) != 64 || r.QuestionID != "" || (r.Kind == "ask" && len(a.Findings) == 0) || (r.Kind == "complete" && !a.GatePassed) {
		return false
	}
	seen := map[string]bool{}
	for _, f := range a.Findings {
		if strings.TrimSpace(f.ID) == "" || len(f.ID) > 80 || seen[f.ID] || !slices.Contains([]string{"LOW", "MEDIUM", "HIGH", "CRITICAL"}, f.Level) {
			return false
		}
		seen[f.ID] = true
	}
	return a.FindingsDigest == FindingsDigest(a.Findings)
}

func (r Confirmation) QuestionsDigest(question string) string {
	b, _ := json.Marshal([]any{r.Version, question, r.Questions})
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

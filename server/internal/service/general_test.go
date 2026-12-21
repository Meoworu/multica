package service

import (
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestGeneralBranch(t *testing.T) {
	for _, c := range []struct{ p, b, w string }{{"", "", "general/id"}, {"FD-3", "", "FD-3"}, {"FD-3", "dev/x", "dev/x"}, {"", "dev", "dev"}, {"FD-3", "main", ""}, {"", "refs/x", ""}, {"bad", "dev", ""}, {"", "a..b", ""}} {
		if got, e := generalBranch(c.p, c.b, "id"); got != c.w || (e != nil) != (c.w == "") {
			t.Fatal(c, got, e)
		}
	}
}

func TestGeneralEvidence(t *testing.T) {
	ids := []generalEvidenceRow{{ID: "ac", Task: "T1"}}
	for _, c := range []struct {
		item protocol.GeneralItem
		ok   bool
	}{
		{protocol.GeneralItem{ID: "ac", Task: "T1", Result: "pass", Evidence: "ok"}, true},
		{protocol.GeneralItem{ID: "other", Task: "T1", Result: "pass", Evidence: "ok"}, false},
		{protocol.GeneralItem{ID: "ac", Task: "T1", Result: "fail", Evidence: "ok"}, false},
		{protocol.GeneralItem{ID: "ac", Task: "T1", Result: "pass"}, false},
	} {
		_, ok := generalRows("develop", ids, []protocol.GeneralItem{c.item})
		if ok != c.ok {
			t.Fatal(c)
		}
	}
}

func TestGeneralTiming(t *testing.T) {
	g := generalState{}
	now := time.Now()
	if g.ready(now, false) || g.ready(now.Add(29*time.Second), false) || !g.ready(now.Add(30*time.Second), false) || !g.TimingIncomplete {
		t.Fatal(g)
	}
}

func TestGeneralDriftRouting(t *testing.T) {
	original := protocol.GeneralDocs{Spec: "spec", Plan: "plan"}
	for _, c := range []struct {
		from, want string
		docs       protocol.GeneralDocs
	}{
		{"product", "product", original}, {"planning", "planning", original}, {"review", "develop", original}, {"recheck", "develop", original},
		{"confirm", "planning", protocol.GeneralDocs{Spec: "spec", Plan: "edited"}},
		{"confirm", "product", protocol.GeneralDocs{Spec: "edited", Plan: "plan"}},
	} {
		d := demandRecord{Phase: c.from, Round: 2}
		d.State.General = &generalState{Docs: original, Verdict: "PASS", DecisionID: "prior"}
		d.State.Review = &protocol.ReviewReceipt{}
		d.invalidateGeneral(c.docs)
		if d.Phase != c.want || d.Round != 3 || d.State.General.DecisionID != "" || d.State.Review != nil || d.State.General.Docs != original {
			t.Fatal(c, d.Phase)
		}
	}
}

package daemon

import (
	"context"
	"errors"
	"strings"
)

type demandHistory struct {
	SHA    string `json:"sha"`
	Author string `json:"author"`
	Title  string `json:"title"`
}
type demandPublishScope struct {
	Branch, Remote, Base, Tip, Candidate string
	History                              []demandHistory
}

var errScope = errors.New("publish_scope_changed")

func (w *demandWorkspace) scope(ctx context.Context, candidate string) (demandPublishScope, error) {
	scope := demandPublishScope{Branch: w.Branch, Remote: w.Remote, Base: w.BaseSHA, Candidate: candidate, History: []demandHistory{}}
	shallow, e := w.git(ctx, "rev-parse", "--is-shallow-repository")
	if e != nil || shallow != "false" {
		return scope, errScope
	}
	heads, e := w.git(ctx, "ls-remote", "--heads", w.Remote)
	if e != nil || heads == "" {
		return scope, errScope
	}
	exclude := []string{}
	for _, line := range strings.Split(heads, "\n") {
		oid, ref, _ := strings.Cut(line, "\t")
		if !demandHex.MatchString(oid) || !strings.HasPrefix(ref, "refs/heads/") {
			return scope, errScope
		}
		if ref == "refs/heads/"+w.Branch {
			scope.Tip = oid
		}
		exclude = append(exclude, "^"+oid)
	}
	if scope.Tip != "" {
		if _, e = w.git(ctx, "merge-base", "--is-ancestor", scope.Tip, w.BaseSHA); e != nil {
			return scope, errScope
		}
		exclude = []string{"^" + scope.Tip}
	} else {
		if _, e = w.git(ctx, "fetch", "--no-tags", "--no-write-fetch-head", w.Remote, "refs/heads/*:refs/remotes/"+w.Remote+"/*"); e != nil {
			return scope, errScope
		}
	}
	lines, e := w.git(ctx, append([]string{"log", "--no-show-signature", "--format=%H%x00%an%x00%s", w.BaseSHA}, exclude...)...)
	if e != nil {
		return scope, errScope
	}
	if lines != "" {
		for _, line := range strings.Split(lines, "\n") {
			fields := strings.Split(line, "\x00")
			if len(fields) != 3 || !demandHex.MatchString(fields[0]) || fields[1] == "" || fields[2] == "" {
				return scope, errScope
			}
			scope.History = append(scope.History, demandHistory{fields[0], fields[1], fields[2]})
		}
	}
	return scope, nil
}

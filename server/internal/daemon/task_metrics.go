package daemon

import (
	"context"
	"regexp"
	"strings"
	"time"
)

var repositoryName = regexp.MustCompile("^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$")

func (d *Daemon) metricRepository(ctx context.Context, dir string) string {
	if !d.cfg.LocalControl || dir == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	remote, err := checkoutGit(ctx, dir, nil, "config", "--get", "remote.origin.url")
	if err != nil || !strings.Contains(remote, "/") || strings.ContainsAny(remote, "?#") {
		return ""
	}
	name := strings.TrimSuffix(strings.TrimSpace(remote[strings.LastIndex(remote, "/")+1:]), ".git")
	if repositoryName.MatchString(name) {
		return name
	}
	return ""
}

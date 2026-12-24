package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

var errMetricReplay = errors.New("inconsistent metric replay")

const generalVersion = "general-v1"

type metricFact struct {
	TimingIncomplete                                                                           bool `json:"timing_incomplete"`
	ID, Run, Exec, Role, Team, Branch, Repo, Parent, Retry, Demand, Phase, Status, Reason, PMO string
	Round                                                                                      int
	Start, End                                                                                 time.Time
}

var metricRoles = map[string]string{"materials": "PMO物料员耗时", "product": "产品经理耗时", "planning": "规格规划师耗时", "developer": "开发工程师耗时", "senior": "开发工程师耗时", "review": "代码审查员耗时", "manual-test": "验收员耗时", "ui-test": "验收员耗时"}
var metricSecret = regexp.MustCompile("(?i)(https?://|/Users/|/home/|/private/|/tmp/|[A-Z]:[\\\\/]|bearer |(?:password|token|key)\\s*[:=]|sk-[a-z0-9]{12}|ghp_|-----BEGIN|[\\r\\n])")
var titlePMO = regexp.MustCompile(`\b(?:FD|PT|TRAIN)-[0-9]{1,32}\b`)
var metricPMO = regexp.MustCompile("^(FD|PT|TRAIN)-[0-9]{1,32}$")

func metricText(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 1024 || metricSecret.MatchString(s) || strings.HasPrefix(s, "/") {
		return ""
	}
	return s
}

func metricDuration(f metricFact, waits []metricFact) (int64, bool) {
	if f.Start.IsZero() || f.End.Before(f.Start) {
		return 0, false
	}
	elapsed := f.End.Sub(f.Start)
	// Subtract the union, even if tools resolve in a different order.
	sort.Slice(waits, func(i, j int) bool { return waits[i].Start.Before(waits[j].Start) })
	cursor := f.Start
	for _, w := range waits {
		start, end := w.Start, w.End
		if start.IsZero() || end.Before(start) {
			continue
		}
		if start.Before(cursor) {
			start = cursor
		}
		if end.After(f.End) {
			end = f.End
		}
		if end.After(start) {
			elapsed -= end.Sub(start)
			cursor = end
		}
	}
	return elapsed.Milliseconds(), elapsed >= 0
}

func blockLabel(reason string) string {
	switch reason {
	case "manual_spec_mismatch":
		return "验收项无法定位规格"
	case "missing_acceptance_task", "acceptance_task_mismatch":
		return "验收任务编号缺失"
	}
	if metricText(reason) == "" {
		return "其他"
	}
	for _, v := range [][2]string{{"review", "Review 未通过"}, {"accept", "验收未通过"}, {"material", "物料获取失败"}, {"requirement", "需求信息缺失"}, {"branch", "Git 操作失败"}, {"merge", "Git 操作失败"}, {"git", "Git 操作失败"}, {"push", "Git 操作失败"}, {"grant", "环境异常"}, {"directory", "环境异常"}, {"environment", "环境异常"}, {"agent", "Agent 执行异常"}, {"dispatch", "Agent 执行异常"}} {
		if strings.Contains(reason, v[0]) {
			return v[1]
		}
	}
	return "其他"
}

func MetricSnapshot(o db.TaskMetricOutbox, facts []db.ListMetricFactsRow, developer, pmoBase string) (map[string]any, error) {
	fields := map[string]any{"traceId": util.UUIDToString(o.IssueID), "任务名称": metricText(o.Title), "创建时间": o.CreatedAt.Time.UnixMilli(), "结束时间": o.EndedAt.Time.UnixMilli(), "执行结果": o.Result}
	if s := metricText(developer); s != "" {
		fields["开发者"] = s
	}
	unique := map[string]string{}
	add := func(key, s string) {
		if s = metricText(s); s != "" {
			if prev, ok := unique[key]; ok && prev != s {
				unique[key] = ""
			} else {
				unique[key] = s
			}
		}
	}
	var runs []metricFact
	waits := map[string][]metricFact{}
	blocks := map[string]int{}
	blocked := map[string]bool{}
	var general *metricFact
	var partial bool
	var current string
	// An execution can explain only one blocked segment. Never infer a link
	// from timestamps, role names, or a previous round.
	var segmentRuns []metricFact
	var pendingRuns []metricFact
	explain := func(f metricFact) string {
		if label := blockLabel(f.Reason); label != "其他" {
			return label
		}
		if f.Run == "" || f.Round <= 0 {
			return "其他"
		}
		var match string
		for _, r := range segmentRuns {
			if r.Run == f.Run && r.Round == f.Round && r.Reason != "" && (f.ID == "" || r.ID == f.ID) {
				if match != "" {
					return "其他"
				}
				match = blockLabel(r.Reason)
			}
		}
		if match == "" {
			return "其他"
		}
		return match
	}
	var lastVerification time.Time
	for _, row := range facts {
		var f metricFact
		if err := json.Unmarshal(row.Data, &f); err != nil {
			return nil, err
		}
		switch row.Kind {
		case "binding":
			add("PMO", f.PMO)
		case generalVersion:
			general = &f
		case "conflict":
			return nil, errMetricReplay
		case "partial":
			partial = true
		case "interval":
			waits[f.ID] = append(waits[f.ID], f)
		case "run":
			runs = append(runs, f)
			if len(blocked) == 0 && f.Reason != "" {
				pendingRuns = append(pendingRuns, f)
			}
		case "state", "demand":
			if f.Status == "blocked" {
				if len(blocked) == 0 {
					segmentRuns, pendingRuns = pendingRuns, nil
					current = explain(f)
					blocks[current]++
				} else if current == "其他" {
					blocks[current]--
					current = explain(f)
					blocks[current]++
				}
				blocked[row.Kind] = true
			} else {
				delete(blocked, row.Kind)
			}
			if metricPMO.MatchString(f.PMO) {
				add("PMO", f.PMO)
			}
			add("分支", f.Branch)
		}
	}
	durations := map[string]int64{}
	incomplete := map[string]bool{}
	reviews := map[string]bool{}
	const total = "Agent累计执行耗时"
	for _, f := range runs {
		add("仓库", f.Repo)
		if f.Demand == "" && !strings.HasPrefix(f.Branch, "agent/") {
			add("分支", f.Branch)
		}
		add("小队名称", f.Team)
		f.Role = strings.TrimPrefix(f.Role, "general-")
		col := metricRoles[f.Role]
		if f.Role == "review" {
			if f.Demand != "" {
				reviews[f.Demand+"-"+fmt.Sprint(f.Round)] = true
			} else if f.Retry == "" && f.Parent == "" {
				reviews[f.ID] = true
			}
		}
		if (f.Role == "manual-test" || f.Role == "ui-test") && f.Start.After(lastVerification) {
			lastVerification = f.Start
			fields["验证方式"] = map[string]string{"manual-test": "人工", "ui-test": "UI 自动化"}[f.Role]
		}
		ms, ok := metricDuration(f, waits[f.Exec])
		for _, k := range []string{col, total} {
			if k != "" {
				durations[k] += ms
				incomplete[k] = incomplete[k] || !ok
			}
		}
	}
	if general != nil {
		if metricPMO.MatchString(general.PMO) {
			unique["PMO"] = general.PMO
		}
		unique["分支"] = metricText(general.Branch)
		if general.TimingIncomplete {
			incomplete[total] = true
			incomplete[metricRoles["review"]] = true
		}
	}
	if !metricPMO.MatchString(unique["PMO"]) {
		title := metricText(o.Title)
		ids := map[string]bool{}
		for _, id := range titlePMO.FindAllString(title, -1) {
			ids[id] = true
		}
		if len(ids) == 1 {
			for id := range ids {
				unique["PMO"] = id
			}
		} else if title != "" {
			fields["PMO"] = title
		}
	}
	for key, s := range unique {
		if s != "" {
			fields[key] = s
		}
	}
	if p := unique["PMO"]; metricPMO.MatchString(p) {
		if base, err := url.Parse(pmoBase); err == nil && (base.Scheme == "http" || base.Scheme == "https") && base.Host != "" && base.User == nil && base.RawQuery == "" && base.Fragment == "" {
			fields["需求"] = base.JoinPath(p).String()
		}
	}
	for k, v := range durations {
		if !incomplete[k] {
			fields[k] = math.Round(float64(v)/600) / 100
		}
	}
	fields["Agent执行总次数"] = len(runs)
	fields["Review轮数"] = len(reviews)
	var reasons []string
	count := 0
	for _, k := range []string{"验收项无法定位规格", "验收任务编号缺失", "需求信息缺失", "物料获取失败", "环境异常", "Agent 执行异常", "Review 未通过", "验收未通过", "Git 操作失败", "其他"} {
		if n := blocks[k]; n > 0 {
			reasons = append(reasons, fmt.Sprintf("%s×%d", k, n))
			count += n
		}
	}
	fields["阻塞次数"] = count
	if count > 0 {
		fields["阻塞原因"] = strings.Join(reasons, "、")
	}
	if partial {
		for _, column := range []string{"Review轮数", "Agent执行总次数", "Agent累计执行耗时", "阻塞次数", "阻塞原因"} {
			delete(fields, column)
		}
	}
	return fields, nil
}

package service

import (
	"fmt"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"regexp"
	"strconv"
	"strings"
)

var itemStart = regexp.MustCompile(`(^|[，,；;\n]+)[ \t]*#?([0-9]+)([、/和及][0-9]+)*`)
var numbers = regexp.MustCompile("[0-9]+")

func feedbackError(n int) error {
	return fmt.Errorf("%w: 请核对第 %d 项编号、结果和实际表现", ErrDemandInvalid, n)
}
func settlePath(p *protocol.ManualPath, action, note string) error {
	items := append([]protocol.ManualAssertion(nil), p.Assertions...)
	for i := range items {
		items[i].Result = ""
		items[i].Actual = ""
	}
	if action == "exceptions" {
		note = strings.TrimSpace(note)
		matches := itemStart.FindAllStringIndex(note, -1)
		if len(matches) == 0 || matches[0][0] != 0 {
			return fmt.Errorf("%w: 请填写编号和实际表现", ErrDemandInvalid)
		}
		for i, pos := range matches {
			end := len(note)
			if i+1 < len(matches) {
				end = matches[i+1][0]
			}
			actual := strings.Trim(note[pos[1]:end], " ，,。:：、.\t")
			result := "failed"
			switch actual {
			case "跳过", "skip":
				result = "skipped"
			case "未验证", "无法验证", "未验":
				result = "unverified"
			}
			for _, v := range numbers.FindAllString(note[pos[0]:pos[1]], -1) {
				n, _ := strconv.Atoi(v)
				if n < 1 || n > len(items) || items[n-1].Result != "" || actual == "" || actual == "失败" || actual == "不通过" {
					return feedbackError(n)
				}
				items[n-1].Result = result
				items[n-1].Actual = actual
			}
		}
	} else if action != "skip_path" && action != "pass_all" {
		return ErrDemandInvalid
	}
	prior := map[string]bool{}
	for i := range items {
		a := &items[i]
		if action == "skip_path" {
			a.Result = "skipped"
		} else {
			for _, dep := range a.Depends {
				if !prior[dep] {
					if a.Result == "failed" {
						return feedbackError(i + 1)
					}
					a.Result = "unverified"
					a.Actual = "前置条件未满足 " + dep
					break
				}
			}
			if a.Result == "" {
				a.Result = "passed"
			}
		}
		prior[a.ID] = a.Result == "passed"
	}
	p.Assertions = items
	return nil
}
func counts(p protocol.ManualPath) (c [4]int) {
	for _, a := range p.Assertions {
		switch a.Result {
		case "passed":
			c[0]++
		case "failed":
			c[1]++
		case "skipped":
			c[2]++
		case "unverified":
			c[3]++
		}
	}
	return
}

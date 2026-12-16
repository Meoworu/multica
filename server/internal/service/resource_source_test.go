package service

import (
	"strings"
	"testing"
)

func TestNormalizeResourceSource(t *testing.T) {
	for input, want := range map[string]string{
		"git@EXAMPLE.org:Org/App.git":           "ssh://git@example.org/Org/App.git",
		"ssh://User@EXAMPLE.org:22/Org/App.git": "ssh://User@example.org:22/Org/App.git",
		"https://EXAMPLE.org:443/Org/App.git":   "https://example.org:443/Org/App.git",
		"ssh://localhost:2022/private/repo":     "ssh://localhost:2022/private/repo",
		"ssh://git@[::1]:22/group/repo":         "ssh://git@[::1]:22/group/repo",
	} {
		source := ResourceSource{Repository: input, Branch: "feature/main"}
		got, err := NormalizeResourceSource(source)
		if err != nil || got.Repository != want || got.Directory != "multica" || got.Branch != source.Branch {
			t.Errorf("%q: got %+v, %v", input, got, err)
		}
		if again, err := NormalizeResourceSource(got); err != nil || again != got {
			t.Errorf("unstable normalization: %+v, %v", again, err)
		}
	}
	got, err := NormalizeResourceSource(ResourceSource{Repository: "git@EXAMPLE.org:Org/App.git", Branch: "main", Directory: "my packs/"})
	if err != nil || got.Directory != "my packs" {
		t.Errorf("directory: got %+v, %v", got, err)
	}
}

func TestRejectInvalidResourceSource(t *testing.T) {
	for field, values := range map[string][]string{
		"repository": {
			"https://user:secret@example.org/app", "https://user@host/app", "https://@host/app",
			"ssh://user:secret@host/app", "ssh://-host/app", "ssh://host:65536/app",
			"https://host/app?token=secret", "https://host/app#secret", "https://host/%2e%2e/app",
			"https://host/../app", "https://host/a//b", "git@host:../app", "git@host:",
			"/tmp/repo", "file:///tmp/repo", "ext::cmd", "git@host:/app\n", "https://host", "ssh://[:::]/app",
		},
		"branch":    {"", "-", "-main", "HEAD", "a..b", "a@{b", "a/.b", "test.lock/foo", "ab.", "/a", "a/", "a//b", "a:b", "a b", "a~b", "a^b", "a?b", "a*b", "a[b", "a\\b", "a\tb"},
		"directory": {"../dir", "/dir", "bin/./pack", "bin//pack", "dir//", "dir/../pack", "dir\\pack", "C:/pkg", "dir\x00"},
	} {
		for i, v := range values {
			src := ResourceSource{Repository: "git@host:repo", Branch: "main"}
			switch field {
			case "repository":
				src.Repository = v
			case "branch":
				src.Branch = v
			case "directory":
				src.Directory = v
			}
			if got, err := NormalizeResourceSource(src); err == nil || got != (ResourceSource{}) || strings.Contains(err.Error(), "secret") || !strings.Contains(err.Error(), field) {
				t.Errorf("unexpected result for %s #%d", field, i)
			}
		}
	}
}

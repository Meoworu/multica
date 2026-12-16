package service

import (
	"errors"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ResourceSource identifies a Git subscription within its workspace.
type ResourceSource struct {
	Repository string `json:"repository"`
	Branch     string `json:"branch"`
	Directory  string `json:"directory"`
}

var (
	resourceSCP = regexp.MustCompile(`^([A-Za-z0-9_][A-Za-z0-9_.-]*@[A-Za-z0-9_.-]+):(.+)$`)
	resourceURL = regexp.MustCompile(`^((?i:ssh|https))://([A-Za-z0-9_][A-Za-z0-9_.-]*@)?([A-Za-z0-9_][A-Za-z0-9_.-]*|\[[A-Fa-f0-9:]+\])(:[0-9]+)?/(.+)$`)
)

func validResourcePath(value string) bool {
	if !utf8.ValidString(value) || strings.ContainsAny(value, "\\:") || strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return false
	}
	for part := range strings.SplitSeq(value, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func validResourceBranch(branch string) bool {
	if !validResourcePath(branch) || branch == "HEAD" || strings.HasPrefix(branch, "-") ||
		strings.HasSuffix(branch, ".") || strings.Contains(branch, "..") || strings.Contains(branch, "@{") ||
		strings.ContainsAny(branch, " ~^?*[") {
		return false
	}
	for part := range strings.SplitSeq(branch, "/") {
		if strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

func canonicalResourceRepository(raw string) string {
	if strings.ContainsAny(raw, "?#%\\\ufeff") || strings.IndexFunc(raw, unicode.IsSpace) >= 0 {
		return ""
	}
	if m := resourceSCP.FindStringSubmatch(raw); m != nil {
		raw = "ssh://" + m[1] + "/" + m[2]
	}
	m := resourceURL.FindStringSubmatch(raw)
	if m == nil {
		return ""
	}
	scheme, user, host, port, path := strings.ToLower(m[1]), m[2], strings.ToLower(m[3]), m[4], m[5]
	if (scheme == "https" && user != "") || !validResourcePath(path) {
		return ""
	}
	if strings.HasPrefix(host, "[") {
		addr, err := netip.ParseAddr(host[1 : len(host)-1])
		if err != nil || !addr.Is6() {
			return ""
		}
	}
	if port != "" {
		n, err := strconv.ParseUint(port[1:], 10, 16)
		if err != nil || n == 0 {
			return ""
		}
	}
	return scheme + "://" + user + host + port + "/" + path
}

// NormalizeResourceSource validates the desktop source again at the service
// boundary. Errors must never include a possibly credential-bearing input.
func NormalizeResourceSource(src ResourceSource) (ResourceSource, error) {
	src.Repository = canonicalResourceRepository(src.Repository)
	if src.Repository == "" {
		return ResourceSource{}, errors.New("invalid resource repository")
	}
	if !validResourceBranch(src.Branch) {
		return ResourceSource{}, errors.New("invalid resource branch")
	}
	if src.Directory == "" {
		src.Directory = "multica"
	}
	src.Directory = strings.TrimSuffix(src.Directory, "/")
	if !validResourcePath(src.Directory) {
		return ResourceSource{}, errors.New("invalid resource directory")
	}
	return src, nil
}

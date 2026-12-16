package service

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
)

func ResourceChanges(current []byte, p *ResourcePackage) ([]string, error) {
	var base ResourceManifest
	if err := json.Unmarshal(current, &base); err != nil {
		return nil, err
	}
	var diff []string
	for path, digest := range base.Files {
		if p.Manifest.Files[path] != digest {
			diff = append(diff, path)
		}
	}
	for path := range p.Manifest.Files {
		if _, ok := base.Files[path]; !ok {
			diff = append(diff, path)
		}
	}
	if len(diff) == 0 {
		diff = []string{"manifest.json"}
	}
	slices.Sort(diff)
	return diff, nil
}

func ResourceDigest(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

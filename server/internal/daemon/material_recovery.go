package daemon

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

var errMaterialOccupied = errors.New("materials_waiting_for_user")

// The caller holds the project directory lock; Root confines every mutation.
func (w *demandWorkspace) recoverMaterialDirectory(c *protocol.DemandContext) error {
	if c.Materials == nil || c.Materials.HandedOff || c.RoleKey != "materials" || c.Materials.Recovery == nil || c.Materials.Recovery.SafetyCheck != "clear" {
		return errMaterialOccupied
	}
	if !demandUUID.MatchString(w.RunID) || w.RunID != c.RunID || w.FeatureRel != filepath.Join("specs", w.PMO) || !demandPMO.MatchString(w.PMO) {
		return errRun
	}
	if !demandClean(w.Tree) {
		return errMaterialOccupied
	}
	root, err := os.OpenRoot(w.Tree)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, p := range []string{"specs", w.FeatureRel} {
		if info, err := root.Lstat(p); err == nil {
			if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
				return errMaterialOccupied
			}
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	if err := root.MkdirAll(w.FeatureRel, 0700); err != nil {
		return err
	}
	feature, err := root.OpenRoot(w.FeatureRel)
	if err != nil {
		return err
	}
	defer feature.Close()
	journal := "runs/" + w.RunID + "/material-recovery.json"
	for _, p := range []string{"runs", "runs/" + w.RunID, journal, journal + ".pending", "runs/" + w.RunID + "/state.json", "runs/" + w.RunID + "/state.json.pending"} {
		if info, err := feature.Lstat(p); err == nil && info.Mode()&os.ModeSymlink != 0 {
			return errMaterialOccupied
		} else if err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	operation := protocol.MaterialRecovery{OperationID: w.RunID, TaskID: w.Issue, SourcePath: w.FeatureRel + "/materials", SafetyCheck: "clear", Stage: "prepared"}
	if data, err := feature.ReadFile(journal); err == nil {
		if json.Unmarshal(data, &operation) != nil || operation.OperationID != w.RunID || operation.TaskID != w.Issue || operation.SourcePath != w.FeatureRel+"/materials" {
			return errMaterialOccupied
		}
		switch operation.Stage {
		case "recollecting", "completed":
			return w.registerMaterialRun(feature)
		case "prepared", "cleaning", "cleaned":
		default:
			return errMaterialOccupied
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	// A different run in this physical directory may still own its materials.
	// Without authoritative release evidence, fail closed under the directory lock.
	if operation.Stage != "cleaned" {
		entries, err := fs.ReadDir(feature.FS(), "runs")
		if err != nil && !os.IsNotExist(err) {
			return errMaterialOccupied
		}
		for _, entry := range entries {
			if entry.Name() != w.RunID && demandUUID.MatchString(entry.Name()) && !slices.Contains(c.Materials.Recovery.ReleasedRunIDs, entry.Name()) {
				return errMaterialOccupied
			}
		}
	}
	if operation.Stage != "cleaned" {
		if _, err := feature.Lstat("materials"); err == nil {
			if err = fs.WalkDir(feature.FS(), "materials", func(p string, entry fs.DirEntry, err error) error {
				if err != nil {
					return errMaterialOccupied
				}
				if entry.Type()&os.ModeSymlink != 0 || !entry.IsDir() && !entry.Type().IsRegular() || filepath.Base(p) == ".refresh.lock" {
					return errMaterialOccupied
				}
				return nil
			}); err != nil {
				return err
			}
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	if err := feature.MkdirAll("runs/"+w.RunID, 0700); err != nil {
		return err
	}
	// Verify ownership before deleting any material, including interrupted runs.
	if err := w.registerMaterialRun(feature); err != nil {
		return err
	}
	write := func(stage string) error {
		operation.Stage = stage
		data, err := json.Marshal(operation)
		if err != nil {
			return err
		}
		return materialRootWrite(feature, journal, data)
	}
	if operation.Stage != "cleaned" {
		if err := write("prepared"); err != nil {
			return err
		}
		if err := write("cleaning"); err != nil {
			return err
		}
		if err := feature.RemoveAll("materials"); err != nil {
			return err
		}
		if err := write("cleaned"); err != nil {
			return err
		}
	}
	if err := w.registerMaterialRun(feature); err != nil {
		return err
	}
	return write("recollecting")
}

func materialRootWrite(root *os.Root, path string, data []byte) error {
	tmp := path + ".pending-" + uuid.NewString()
	file, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	if _, err = file.Write(data); err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return root.Rename(tmp, path)
}

func (w *demandWorkspace) registerMaterialRun(feature *os.Root) error {
	path := "runs/" + w.RunID + "/state.json"
	expected := map[string]string{"issue": w.Issue, "project": w.Tree, "branch": w.Branch, "pmo": w.PMO, "runId": w.RunID}
	if data, err := feature.ReadFile(path); err == nil {
		var state map[string]any
		if json.Unmarshal(data, &state) != nil {
			return errMaterialOccupied
		}
		for key, value := range expected {
			if state[key] != value {
				return errMaterialOccupied
			}
		}
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	data, err := json.Marshal(expected)
	if err != nil {
		return err
	}
	return materialRootWrite(feature, path, data)
}

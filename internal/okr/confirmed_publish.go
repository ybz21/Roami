package okr

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"

	"github.com/ybz21/Roami/internal/id"
)

const publicationFile = "state/publishing.json"

var projectionFiles = [...]string{"data/observations.jsonl", "data/reviews.jsonl", "data/connector-batches.jsonl"}

type confirmedPublication struct {
	Pointer  confirmedPointer  `json:"pointer"`
	Base     confirmedPointer  `json:"base"`
	Previous map[string]string `json:"previous"`
}

func (p confirmedPublication) valid() bool {
	return p.Pointer.valid() && p.Previous != nil &&
		(p.Base == (confirmedPointer{}) ||
			(p.Base.valid() && p.Base.Revision+1 == p.Pointer.Revision && p.Base.Snapshot != p.Pointer.Snapshot))
}

func stagedOutput(name, version string) string {
	return path.Join(path.Dir(name), ".publishing-"+path.Base(name)+"-"+version)
}

func renameOutput(root *os.Root, from, to string) error {
	dir, err := root.OpenRoot(path.Dir(to))
	if err != nil {
		return err
	}
	defer dir.Close()
	return renameInDir(dir, path.Base(from), path.Base(to))
}

func clearPublicationFiles(root *os.Root) {
	for _, name := range projectionFiles {
		_ = root.Remove(stagedOutput(name, "next"))
		_ = root.Remove(stagedOutput(name, "previous"))
	}
	_ = root.Remove(stagedOutput(currentRevisionFile, "next"))
	_ = root.Remove("state/.finished-publication")
}

// The pointer commits the publication. A surviving journal restores the previous exports
// if an interrupted writer did not reach that commit.
func recoverPublication(root *os.Root) (bool, error) {
	var pending confirmedPublication
	if err := decodeFile(root, publicationFile, &pending); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if !pending.valid() {
		return false, ErrInvalid
	}
	count := 0
	for _, name := range projectionFiles {
		if digest, changed := pending.Previous[name]; changed {
			if digest != "" && !validDigest(digest) {
				return false, ErrInvalid
			}
			count++
		}
	}
	if count != len(pending.Previous) {
		return false, ErrInvalid
	}
	var current confirmedPointer
	pointerErr := decodeFile(root, currentRevisionFile, &current)
	if errors.Is(pointerErr, fs.ErrNotExist) && pending.Base == (confirmedPointer{}) {
		pointerErr = nil
	}
	committed := pointerErr == nil && current == pending.Pointer
	if !committed {
		if pointerErr == nil && current != pending.Base {
			return false, ErrInvalid
		}
		if pointerErr != nil {
			info, err := root.Lstat(currentRevisionFile)
			if err == nil && info.Mode().IsRegular() {
				return false, pointerErr
			}
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return false, errors.Join(pointerErr, err)
			}
		}
		for _, name := range projectionFiles {
			digest, changed := pending.Previous[name]
			if !changed {
				continue
			}
			if err := restoreProjection(root, name, digest); err != nil {
				return false, err
			}
		}
		if pointerErr != nil {
			return false, pointerErr
		}
		if err := root.Remove(pending.Pointer.Snapshot); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
	}
	if err := renameOutput(root, publicationFile, "state/.finished-publication"); err != nil {
		return committed, err
	}
	clearPublicationFiles(root)
	if committed {
		pruneConfirmedRevisions(root, current)
	}
	return committed, nil
}

func restoreProjection(root *os.Root, name, digest string) error {
	current, err := projectionDigest(root, name)
	if errors.Is(err, fs.ErrNotExist) && digest == "" {
		return nil
	}
	if err == nil && current == digest {
		return nil
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if digest == "" {
		return renameOutput(root, name, stagedOutput(name, "next"))
	}
	backup := stagedOutput(name, "previous")
	previous, err := projectionDigest(root, backup)
	if err != nil {
		return err
	}
	if previous != digest {
		return ErrInvalid
	}
	return renameOutput(root, backup, name)
}

func projectionDigest(root *os.Root, name string) (string, error) {
	f, _, err := openProjectFile(root, name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	checksum := sha256.New()
	if _, err := io.Copy(checksum, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(checksum.Sum(nil)), nil
}

func backupProjection(root *os.Root, name string, next []byte) (string, bool, error) {
	f, info, err := openProjectFile(root, name)
	if errors.Is(err, fs.ErrNotExist) {
		return "", true, nil
	}
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	if info.Size() == int64(len(next)) {
		body, err := io.ReadAll(io.LimitReader(f, info.Size()+1))
		if err != nil {
			return "", false, err
		}
		if bytes.Equal(body, next) {
			return "", false, nil
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return "", false, err
		}
	}
	// A legacy interrupted export may already exceed the current limit.
	checksum := sha256.New()
	err = publishFileFrom(root, stagedOutput(name, "previous"), io.TeeReader(f, checksum), true)
	return hex.EncodeToString(checksum.Sum(nil)), true, err
}

func stagePublication(root *os.Root, pointer confirmedPointer, projections [len(projectionFiles)][]byte) (confirmedPublication, error) {
	pending := confirmedPublication{Pointer: pointer, Previous: map[string]string{}}
	if err := decodeFile(root, currentRevisionFile, &pending.Base); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return pending, err
	}
	if !pending.valid() {
		return pending, ErrInvalid
	}
	for i, name := range projectionFiles {
		digest, changed, err := backupProjection(root, name, projections[i])
		if err != nil {
			return pending, err
		}
		if !changed {
			continue
		}
		pending.Previous[name] = digest
		if err := atomicFile(root, stagedOutput(name, "next"), projections[i]); err != nil {
			return pending, err
		}
	}
	err := writeJSON(root, stagedOutput(currentRevisionFile, "next"), pointer)
	return pending, err
}

func applyPublication(root *os.Root, pending confirmedPublication) error {
	for _, name := range projectionFiles {
		if _, changed := pending.Previous[name]; changed {
			if err := renameOutput(root, stagedOutput(name, "next"), name); err != nil {
				return err
			}
		}
	}
	return renameOutput(root, stagedOutput(currentRevisionFile, "next"), currentRevisionFile)
}

func confirmedReferences(w *Workspace, digests map[string]string) (map[string][]byte, error) {
	references := map[string][]byte{}
	for _, metric := range w.Metrics {
		if connector, _ := connectorMetric(&w.Config, metric.ID); connector != nil {
			continue
		}
		for _, source := range builtinReferenceNames(metric) {
			body, err := builtinSources.ReadFile(source)
			if err != nil {
				return nil, err
			}
			name := path.Join("connectors", metric.ID, source)
			references[name] = body
			digests[name] = hashText(body)
		}
	}
	return references, nil
}

func (s *Store) publish(root *os.Root, snapshot *confirmedSnapshot, evidence map[string]Workspace, writeDefinitions bool) error {
	w := &snapshot.Workspace
	w.ProjectFiles = nil
	if w.Dashboard == nil {
		w.Dashboard = defaultDashboard()
	}
	previousDigests := snapshot.ReferenceSources
	var dashboard *DashboardBundle
	var references map[string][]byte
	var layout teamLayout
	if writeDefinitions {
		var err error
		layout, err = s.resolveTeamLayout(w.ProjectID, root, w.Swarm)
		if err != nil {
			return err
		}
		if _, err := projectGuidanceSkills(root, w.Connectors, true); err != nil {
			return err
		}
		if _, err := readTextFile(root, "AGENTS.md", maxMemory); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if layout.active() {
			for _, name := range []string{layout.MainInstructionsFile, layout.TeamMemoryFile} {
				if _, err := s.readProjectTextFile(w.ProjectID, name, maxMemory); err != nil && !errors.Is(err, fs.ErrNotExist) {
					return err
				}
			}
		}
		for _, name := range []string{"agents/main.md", "memory/team.md"} {
			if _, err := readTextFile(root, name, maxMemory); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
		snapshot.ReferenceSources = map[string]string{}
		maps.Copy(snapshot.ReferenceSources, previousDigests)
		references, err = confirmedReferences(w, snapshot.ReferenceSources)
		if err != nil {
			return err
		}
		dashboard, err = captureDashboard(root, w.Dashboard)
		if err != nil {
			return err
		}
		snapshot.DashboardBundle = ""
		if dashboard != nil {
			snapshot.DashboardBundle = dashboard.Digest
		}
	}
	evidenceFiles, err := prepareReviewEvidence(root, snapshot, evidence)
	if err != nil {
		return err
	}
	observations, err := jsonLines(w.Observations)
	if err != nil {
		return err
	}
	reviews, err := jsonLines(w.Reviews)
	if err != nil {
		return err
	}
	batches, err := jsonLines(w.ConnectorBatches)
	if err != nil {
		return err
	}
	body, err := boundedJSON(snapshot)
	if err != nil {
		return err
	}
	projections := [...][]byte{observations, reviews, batches}
	snapshotName := fmt.Sprintf("%s/%d-%s.json", confirmedRevisions, w.Revision, id.New())
	pointer := confirmedPointer{SchemaVersion: 1, Revision: w.Revision, Snapshot: snapshotName}
	pending, err := stagePublication(root, pointer, projections)
	if err != nil {
		clearPublicationFiles(root)
		return err
	}
	// Never discard rollback files while the journal can still be recovered.
	defer func() {
		if _, err := root.Lstat(publicationFile); errors.Is(err, fs.ErrNotExist) {
			clearPublicationFiles(root)
		}
	}()
	if writeDefinitions {
		if dashboard != nil {
			if err := persistDashboard(root, dashboard); err != nil {
				return err
			}
		}
		if err := definitions(root, w, references, previousDigests, layout); err != nil {
			return err
		}
		if err := s.seedWorkflow(root, w.ProjectID); err != nil {
			return err
		}
	}
	for _, file := range evidenceFiles {
		if err := atomicFile(root, file.name, file.body); err != nil {
			return err
		}
	}
	err = writeJSON(root, publicationFile, pending)
	if err == nil {
		err = atomicFile(root, snapshotName, body)
	}
	if err == nil {
		err = applyPublication(root, pending)
	}
	committed, recoveryErr := recoverPublication(root)
	if recoveryErr != nil {
		return errors.Join(err, recoveryErr)
	}
	if !committed {
		if err != nil {
			return err
		}
		return ErrInvalid
	}
	return nil
}

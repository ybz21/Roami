package okr

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/ybz21/Roami/internal/filelock"
	"github.com/ybz21/Roami/internal/id"
)

const bundleRoot = ".roami/okr"
const maxMemory = 64 << 10
const maxProjectJSON = 32 << 20

//go:embed github.go collector.go store.go
var builtinSources embed.FS

// SetProjects enables project files as the authority; SQLite remains the legacy archive.
// Configure once before serving requests. The callback returns registered IDs and directories.
func (s *Store) SetProjects(projects func() map[string]string) { s.projects = projects }

func (s *Store) workspaces() ([]Workspace, []error, error) {
	result := []Workspace{}
	if s.projects != nil {
		projects := s.projects()
		ids := make([]string, 0, len(projects))
		for id := range projects {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		var failures []error
		for _, id := range ids {
			w, err := s.readWorkspace(id, false)
			if err != nil {
				failures = append(failures, fmt.Errorf("project %s: %w", id, err))
				continue
			}
			if w != nil {
				result = append(result, *w)
			}
		}
		return result, failures, nil
	}
	rows, err := s.db.Query(`SELECT project_id,body FROM workspaces ORDER BY project_id`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var failures []error
	for rows.Next() {
		var projectID, body string
		if err := rows.Scan(&projectID, &body); err != nil {
			return nil, nil, err
		}
		var w Workspace
		if err := json.Unmarshal([]byte(body), &w); err != nil {
			failures = append(failures, fmt.Errorf("project %s: %w", projectID, err))
			continue
		}
		result = append(result, w)
	}
	return result, failures, rows.Err()
}

func mkdir(root *os.Root, name string) error {
	parts := strings.Split(name, "/")
	for i := range parts {
		p := strings.Join(parts[:i+1], "/")
		info, err := root.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			if err = root.Mkdir(p, 0700); err == nil {
				if err := syncProjectDirectory(root, path.Dir(p)); err != nil {
					return err
				}
			} else if !errors.Is(err, fs.ErrExist) {
				return err
			}
			info, err = root.Lstat(p)
		}
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("unsafe OKR directory: %s", p)
		}
	}
	return nil
}

func safeFile(root *os.Root, name string) error {
	if !fs.ValidPath(name) {
		return ErrInvalid
	}
	parts := strings.Split(name, "/")
	for i := range parts {
		info, err := root.Lstat(strings.Join(parts[:i+1], "/"))
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || (i == len(parts)-1 && !info.Mode().IsRegular()) {
			return fmt.Errorf("unsafe OKR file: %s", name)
		}
	}
	return nil
}

func openProjectFile(root *os.Root, name string) (*os.File, fs.FileInfo, error) {
	if err := safeFile(root, name); err != nil {
		return nil, nil, err
	}
	f, err := openNoFollowRead(root, name)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		f.Close()
		return nil, nil, ErrInvalid
	}
	return f, info, nil
}

func readFile(root *os.Root, name string, limit int64) ([]byte, error) {
	f, info, err := openProjectFile(root, name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if info.Size() > limit {
		return nil, ErrInvalid
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, ErrInvalid
	}
	return b, nil
}

// Root-relative rename keeps publication inside the opened directory during path changes.
func atomicFile(root *os.Root, name string, body []byte) error {
	return publishFile(root, name, body, true)
}

func publishFile(root *os.Root, name string, body []byte, replace bool) error {
	return publishFileFrom(root, name, bytes.NewReader(body), replace)
}

func publishFileFrom(root *os.Root, name string, content io.Reader, replace bool) error {
	parent := path.Dir(name)
	if err := mkdir(root, parent); err != nil {
		return err
	}
	directory, err := root.OpenRoot(parent)
	if err != nil {
		return err
	}
	defer directory.Close()
	leaf := path.Base(name)
	if _, err := directory.Lstat(leaf); err == nil {
		if err := safeFile(directory, leaf); err != nil || !replace {
			return err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	tmp := ".pending-" + id.New()
	f, err := openNoFollowCreateExcl(directory, tmp)
	if err != nil {
		return err
	}
	defer directory.Remove(tmp)
	if _, err = io.Copy(f, content); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if replace {
		return renameInDir(directory, tmp, leaf)
	}
	if err := linkInDir(directory, tmp, leaf); errors.Is(err, fs.ErrExist) {
		return safeFile(directory, leaf)
	} else {
		return err
	}
}

func writeReference(root *os.Root, name string, body []byte, previousDigest string) error {
	if err := mkdir(root, path.Dir(name)); err != nil {
		return err
	}
	f, err := openNoFollowCreateExcl(root, name)
	if errors.Is(err, fs.ErrExist) {
		existing, err := readFile(root, name, 1<<20)
		if err != nil {
			return err
		}
		if bytes.Equal(existing, body) {
			return nil
		}
		if previousDigest != "" && hashText(existing) == previousDigest {
			return atomicFile(root, name, body)
		}
		return ErrPending
	}
	if err != nil {
		return err
	}
	_, err = f.Write(body)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}

func writeJSON(root *os.Root, name string, value any) error {
	b, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return atomicFile(root, name, append(b, '\n'))
}

func decodeFile(root *os.Root, name string, target any) error {
	b, err := readFile(root, name, maxProjectJSON)
	if err != nil {
		return err
	}
	return decodeProjectJSON(b, name, target)
}

func decodeProjectJSON(b []byte, name string, target any) error {
	if !utf8.Valid(b) {
		return ErrInvalid
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(target); err != nil {
		return fmt.Errorf("%w: %s", ErrInvalid, name)
	}
	if d.Decode(new(any)) != io.EOF {
		return ErrInvalid
	}
	return nil
}

func (s *Store) marked(projectID string) (bool, error) {
	var count int
	err := s.db.QueryRow(`SELECT count(*) FROM file_workspaces WHERE project_id=?`, projectID).Scan(&count)
	return count > 0, err
}

func (s *Store) openBundle(projectID string) (*os.Root, error) {
	dir, ok := s.projects()[projectID]
	if !ok {
		return nil, ErrNotFound
	}
	project, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer project.Close()
	for _, p := range []string{".roami", bundleRoot} {
		info, err := project.Lstat(p)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("unsafe OKR directory: %s", p)
		}
	}
	return project.OpenRoot(bundleRoot)
}

func lockBundle(root *os.Root) (func(), error) {
	unlock, err := lockProjectFile(root, ".lock")
	if err != nil {
		return nil, err
	}
	if _, err := recoverPublication(root); err != nil {
		unlock()
		return nil, err
	}
	return unlock, nil
}

func lockProjectFile(root *os.Root, name string) (func(), error) {
	if _, err := root.Lstat(name); err == nil {
		if err := safeFile(root, name); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	f, err := openNoFollowLock(root, name)
	if err != nil {
		return nil, err
	}
	unlock, err := filelock.Lock(f, false, false)
	if err != nil {
		f.Close()
		return nil, err
	}
	return func() { _ = unlock(); _ = f.Close() }, nil
}

func (s *Store) getFiles(projectID string, decorate bool) (*Workspace, error) {
	w, err := s.readConfirmedFiles(projectID, decorate)
	if !errors.Is(err, fs.ErrNotExist) {
		return w, err
	}
	marked, err := s.marked(projectID)
	if err != nil {
		return nil, err
	}
	if marked {
		return nil, fmt.Errorf("missing confirmed OKR revision: %s", projectID)
	}
	legacy, err := read(s.db, projectID)
	if err != nil || legacy == nil || !decorate {
		return legacy, err
	}
	return s.migrateFiles(projectID)
}

func (s *Store) readConfirmedFiles(projectID string, decorate bool) (*Workspace, error) {
	root, err := s.openBundle(projectID)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if decorate {
		unlock, err := lockBundle(root)
		if err != nil {
			return nil, err
		}
		defer unlock()
	}
	snapshot, err := loadSnapshot(root)
	if err != nil {
		return nil, err
	}
	if decorate {
		w, err := s.decorateWorkspace(root, projectID, snapshot)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("incomplete confirmed OKR workspace: %v", err)
		}
		return w, err
	}
	snapshot.Workspace.ProjectID = projectID
	return &snapshot.Workspace, nil
}

func (s *Store) markFileWorkspace(projectID string) error {
	marked, err := s.marked(projectID)
	if err != nil || marked {
		return err
	}
	_, err = s.db.Exec(`INSERT OR IGNORE INTO file_workspaces(project_id) VALUES(?)`, projectID)
	return err
}

func (s *Store) confirmedWorkspace(root *os.Root, projectID string) (*Workspace, error) {
	snapshot, err := loadSnapshot(root)
	if err != nil {
		return nil, err
	}
	return s.decorateWorkspace(root, projectID, snapshot)
}

func (s *Store) decorateWorkspace(root *os.Root, projectID string, snapshot *confirmedSnapshot) (*Workspace, error) {
	w := &snapshot.Workspace
	w.ProjectID = projectID
	if err := s.seedWorkflow(root, projectID); err != nil {
		return nil, err
	}
	if err := s.decorateConfirmed(root, w, snapshot); err != nil {
		return nil, err
	}
	if err := s.markFileWorkspace(projectID); err != nil {
		return nil, err
	}
	return w, nil
}

func (s *Store) migrateFiles(projectID string) (*Workspace, error) {
	return s.writeBundle(projectID, true, func(root *os.Root) (*Workspace, error) {
		snapshot, err := loadSnapshot(root)
		if err == nil {
			return s.decorateWorkspace(root, projectID, snapshot)
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		marked, err := s.marked(projectID)
		if err != nil {
			return nil, err
		}
		if marked {
			return nil, ErrInvalid
		}
		legacy, err := read(s.db, projectID)
		if err != nil || legacy == nil {
			return legacy, err
		}
		evidence, err := s.legacyReviewEvidence(projectID)
		if err != nil {
			return nil, err
		}
		snapshot = &confirmedSnapshot{Workspace: *legacy}
		if err := s.publish(root, snapshot, evidence, true); err != nil {
			return nil, err
		}
		if err := s.decorateConfirmed(root, &snapshot.Workspace, snapshot); err != nil {
			return nil, err
		}
		return &snapshot.Workspace, nil
	})
}

func (s *Store) legacyReviewEvidence(projectID string) (map[string]Workspace, error) {
	evidence := map[string]Workspace{}
	rows, err := s.db.Query(`SELECT review_id,body FROM review_evidence WHERE project_id=?`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var key, body string
		if err := rows.Scan(&key, &body); err != nil {
			return nil, err
		}
		var w Workspace
		if err := json.Unmarshal([]byte(body), &w); err != nil {
			return nil, err
		}
		evidence[key] = w
	}
	return evidence, rows.Err()
}

func hashText(b []byte) string { sum := sha256.Sum256(b); return hex.EncodeToString(sum[:]) }

func workingConfig(root *os.Root, snapshot *confirmedSnapshot) (Config, error) {
	var c Config
	if err := decodeFile(root, "okr.json", &c); err != nil {
		return c, err
	}
	if c.Dashboard != nil {
		return c, ErrInvalid
	}
	var dashboard Dashboard
	if err := decodeFile(root, "dashboard.json", &dashboard); err != nil {
		return c, err
	}
	c.Dashboard = &dashboard
	if c.Team != nil {
		return c, ErrInvalid
	}
	var team TeamDefinition
	if err := decodeFile(root, "agents/team.json", &team); err == nil {
		c.Team = &team
	} else if !errors.Is(err, fs.ErrNotExist) {
		return c, err
	} else if snapshot != nil && snapshot.Workspace.Team != nil {
		return c, ErrInvalid
	}
	if err := validate(&c); err != nil {
		return c, err
	}
	if _, err := projectGuidanceSkills(root, c.Connectors, false); err != nil {
		return c, err
	}
	var swarm struct {
		SchemaVersion int    `json:"schemaVersion"`
		SwarmID       string `json:"swarmId"`
		TeamSlug      string `json:"teamSlug,omitempty"`
	}
	if err := decodeFile(root, "agents/swarm.json", &swarm); err != nil {
		return c, err
	}
	if swarm.SchemaVersion != 1 || c.Swarm != swarm.SwarmID {
		return c, ErrInvalid
	}
	var referenceSources map[string]string
	if snapshot != nil {
		referenceSources = snapshot.ReferenceSources
	}
	if err := workingConnectorSkills(root, &c); err != nil {
		return c, err
	}
	for _, metric := range c.Metrics {
		if connector, _ := connectorMetric(&c, metric.ID); connector != nil {
			continue
		}
		var connector connectorDefinition
		if err := decodeFile(root, "connectors/"+metric.ID+"/connector.json", &connector); err != nil {
			return c, err
		}
		sources := builtinReferenceNames(metric)
		if connector.Implementation != sources[0] {
			return c, ErrInvalid
		}
		for _, source := range sources {
			exported, err := readFile(root, "connectors/"+metric.ID+"/"+source, 1<<20)
			if err != nil {
				return c, err
			}
			compiled, err := builtinSources.ReadFile(source)
			if err != nil {
				return c, err
			}
			digest := referenceSources["connectors/"+metric.ID+"/"+source]
			if digest == "" {
				digest = hashText(compiled)
			}
			if hashText(exported) != digest && !bytes.Equal(exported, compiled) {
				return c, ErrInvalid
			}
		}
		if connector.SchemaVersion != 1 || connector.Execution != "builtin" || connector.Builtin != metric.Source || connector.MetricID != metric.ID || connector.Repo != metric.Repo || connector.Field != metric.Field {
			return c, ErrInvalid
		}
	}
	return c, nil
}

func (s *Store) decorate(root *os.Root, w *Workspace) error {
	snapshot, err := loadSnapshot(root)
	if err != nil {
		return err
	}
	return s.decorateConfirmed(root, w, snapshot)
}

func (s *Store) decorateConfirmed(root *os.Root, w *Workspace, snapshot *confirmedSnapshot) error {
	layout, err := s.resolveTeamLayout(w.ProjectID, root, w.Swarm)
	if err != nil {
		return err
	}
	metadata := &ProjectFiles{
		OperationReceiptsSupported: true,
		MemoryEditsSupported:       true,
		ConnectorBatchProtocol:     connectorBatchProtocol,
		ConnectorSkillBatches:      true,
		TeamRoleBindings:           true,
		Root:                       bundleRoot,
		SchemaVersion:              1,
		Revision:                   w.Revision,
		MainInstructionsFile:       layout.MainInstructionsFile,
		TeamMemoryDir:              layout.TeamMemoryDir,
		TeamMemoryFile:             layout.TeamMemoryFile,
	}
	workflow, err := readTextFile(root, "AGENTS.md", maxProjectGuidanceBytes)
	if err != nil {
		return err
	}
	metadata.WorkflowFile, metadata.Workflow = "AGENTS.md", string(workflow)
	if layout.active() {
		mainBody, err := s.readTeamOrLegacyText(w.ProjectID, root, layout.MainInstructionsFile, "agents/main.md", maxProjectGuidanceBytes)
		if err != nil {
			return err
		}
		metadata.MainInstructions = string(mainBody)
		memBody, err := s.readTeamOrLegacyText(w.ProjectID, root, layout.TeamMemoryFile, "memory/team.md", maxMemory)
		if err != nil {
			return err
		}
		metadata.TeamMemory = string(memBody)
		metadata.TeamMemorySha256 = hashText(memBody)
	} else {
		mainBody, err := readTextFile(root, metadata.MainInstructionsFile, maxProjectGuidanceBytes)
		if err != nil {
			if !(isSwarmV2ID(w.Swarm) && errors.Is(err, fs.ErrNotExist)) {
				return err
			}
		} else {
			metadata.MainInstructions = string(mainBody)
		}
		memBody, err := readTextFile(root, metadata.TeamMemoryFile, maxMemory)
		if err != nil {
			return err
		}
		metadata.TeamMemory = string(memBody)
		metadata.TeamMemorySha256 = hashText(memBody)
	}
	c, err := workingConfig(root, snapshot)
	if err != nil {
		metadata.PendingChanges = true
	} else {
		c.Revision = 0
		for i := range c.Metrics {
			c.Metrics[i].SourceKey = ""
		}
		confirmedBytes, _ := json.Marshal(w.Config)
		var confirmed Config
		_ = json.Unmarshal(confirmedBytes, &confirmed)
		confirmed.Revision = 0
		for i := range confirmed.Metrics {
			confirmed.Metrics[i].SourceKey = ""
		}
		a, _ := json.Marshal(c)
		b, _ := json.Marshal(confirmed)
		metadata.PendingChanges = !bytes.Equal(a, b)
	}
	metadata.HTMLDashboardSupported = true
	if w.Dashboard != nil && w.Dashboard.HTML != nil {
		metadata.DashboardDigest = snapshot.DashboardBundle
		bundle, err := captureDashboard(root, w.Dashboard)
		if err != nil || bundle == nil || bundle.Digest != snapshot.DashboardBundle {
			metadata.PendingChanges = true
		}
	}
	w.ProjectFiles = metadata
	metadata.Skills, err = projectGuidanceSkills(root, w.Connectors, false)
	if err != nil {
		metadata.PendingChanges = true
		metadata.Skills = []ProjectSkill{}
	}
	return nil
}

func readTextFile(root *os.Root, name string, limit int64) ([]byte, error) {
	body, err := readFile(root, name, limit)
	if err == nil && !utf8.Valid(body) {
		return nil, ErrInvalid
	}
	return body, err
}

type connectorDefinition struct {
	SchemaVersion  int    `json:"schemaVersion"`
	MetricID       string `json:"metricId"`
	Execution      string `json:"execution"`
	Builtin        string `json:"builtin"`
	Repo           string `json:"repo,omitempty"`
	Field          string `json:"field,omitempty"`
	Implementation string `json:"implementation"`
}

func builtinReferenceNames(metric Metric) []string {
	if metric.Source == "github" {
		return []string{"github.go", "collector.go"}
	}
	return []string{"store.go"}
}

func definitions(root *os.Root, w *Workspace, references map[string][]byte, previousDigests map[string]string, layout teamLayout) error {
	config := w.Config
	config.Dashboard = nil
	config.Team = nil
	if err := writeJSON(root, "okr.json", config); err != nil {
		return err
	}
	if err := writeJSON(root, "dashboard.json", w.Dashboard); err != nil {
		return err
	}
	if w.Team != nil {
		if err := writeJSON(root, "agents/team.json", w.Team); err != nil {
			return err
		}
	}
	for _, connector := range w.Connectors {
		if err := writeJSON(root, path.Join("connectors", connector.ID, "connector.json"), skillConnectorDefinition{2, "skill", connector}); err != nil {
			return err
		}
	}
	for _, metric := range w.Metrics {
		if connector, _ := connectorMetric(&w.Config, metric.ID); connector != nil {
			continue
		}
		file := "connectors/" + metric.ID + "/"
		connector := connectorDefinition{SchemaVersion: 1, MetricID: metric.ID, Execution: "builtin", Builtin: metric.Source, Repo: metric.Repo, Field: metric.Field, Implementation: builtinReferenceNames(metric)[0]}
		if err := writeJSON(root, file+"connector.json", connector); err != nil {
			return err
		}
		explanation := "Execution: builtin. Values are submitted explicitly through the revision-checked observations API. This file is documentation; edited code is not executed.\n"
		if metric.Source == "github" {
			explanation = "Execution: builtin. The Go GitHub collector calls GET https://api.github.com/repos/{repo}, accepts public repository identity, stars and forks only, refuses redirects, and records source keys github:{repositoryID}:{field}. Editing local code does not change builtin execution.\n"
		}
		if err := atomicFile(root, file+"README.md", []byte(explanation)); err != nil {
			return err
		}
	}
	for name, content := range references {
		if err := writeReference(root, name, content, previousDigests[name]); err != nil {
			return err
		}
	}
	swarmMeta := map[string]any{"schemaVersion": 1, "swarmId": w.Swarm}
	if layout.active() {
		swarmMeta["teamSlug"] = layout.Slug
	}
	if err := writeJSON(root, "agents/swarm.json", swarmMeta); err != nil {
		return err
	}
	skipLegacyMain := layout.active()
	if !skipLegacyMain && isSwarmV2ID(w.Swarm) {
		if _, err := root.Lstat("agents/main.md"); errors.Is(err, fs.ErrNotExist) {
			skipLegacyMain = true
		}
	}
	if err := seedProjectCapabilitiesForLayout(root, skipLegacyMain); err != nil {
		return err
	}
	memoryFiles := []string{"memory/decisions.md", "memory/decisions.jsonl"}
	if !layout.active() {
		memoryFiles = append([]string{"memory/team.md"}, memoryFiles...)
	}
	for _, name := range memoryFiles {
		if _, err := root.Lstat(name); errors.Is(err, fs.ErrNotExist) {
			if err := atomicFile(root, name, nil); err != nil {
				return err
			}
		} else if err != nil {
			return err
		} else if err := safeFile(root, name); err != nil {
			return err
		}
	}
	return nil
}

func jsonLines[T any](values []T) ([]byte, error) {
	var b bytes.Buffer
	encoder := json.NewEncoder(&b)
	for _, value := range values {
		if err := encoder.Encode(value); err != nil {
			return nil, err
		}
		if b.Len() > maxProjectJSON {
			return nil, ErrInvalid
		}
	}
	return b.Bytes(), nil
}

func (s *Store) mutateFiles(projectID string, revision int64, create bool, change func(*Workspace) error, writeDefinitions bool) (*Workspace, error) {
	// Migrate existing evidence before a mutation; a new project gets files only after validation.
	existing, err := s.Get(projectID)
	if err != nil && !(create && errors.Is(err, fs.ErrNotExist)) {
		return nil, err
	}
	if existing == nil && !create {
		return nil, ErrNotFound
	}
	if existing == nil && revision != 0 {
		return nil, ErrConflict
	}
	return s.writeBundle(projectID, create, func(root *os.Root) (*Workspace, error) {
		return s.mutateFilesLocked(root, projectID, revision, create, change, writeDefinitions)
	})
}

func (s *Store) mutateFilesLocked(root *os.Root, projectID string, revision int64, create bool, change func(*Workspace) error, writeDefinitions bool) (*Workspace, error) {
	snapshot, err := loadSnapshot(root)
	if err != nil {
		if !create || !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		marked, e := s.marked(projectID)
		if e != nil {
			return nil, e
		}
		if marked {
			return nil, fmt.Errorf("missing confirmed OKR revision")
		}
		snapshot = &confirmedSnapshot{Workspace: Workspace{ProjectID: projectID, Observations: []Observation{}, Reviews: []Review{}}}
	}
	w := &snapshot.Workspace
	w.ProjectID = projectID
	if w.Revision != revision {
		return nil, ErrConflict
	}
	before := *w
	reviews := len(w.Reviews)
	if err := change(w); err != nil {
		return nil, err
	}
	if revision == 0 && writeDefinitions {
		if err := s.seedProjectWorkspaceLayout(projectID); err != nil {
			return nil, err
		}
	}
	evidence := map[string]Workspace{}
	for _, review := range w.Reviews[reviews:] {
		evidence[review.ID] = before
	}
	w.Revision++
	w.UpdatedAt = timestamp(s.now())
	if err := s.publish(root, snapshot, evidence, writeDefinitions); err != nil {
		return nil, err
	}
	if err := s.decorateConfirmed(root, w, snapshot); err != nil {
		return nil, err
	}
	return w, nil
}

func (s *Store) fileEvidence(projectID, reviewID string) (*Workspace, error) {
	evidence, err := s.readFileEvidence(projectID, reviewID)
	if !errors.Is(err, fs.ErrNotExist) {
		return evidence, err
	}
	// A legacy SQLite workspace has no evidence files until it migrates.
	w, err := s.Get(projectID)
	if err != nil {
		return nil, err
	}
	if w == nil {
		return nil, ErrNotFound
	}
	return s.readFileEvidence(projectID, reviewID)
}

func (s *Store) readFileEvidence(projectID, reviewID string) (*Workspace, error) {
	root, err := s.openBundle(projectID)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	snapshot, err := loadSnapshot(root)
	if err != nil {
		return nil, err
	}
	for _, review := range snapshot.Workspace.Reviews {
		if review.ID == reviewID {
			w, err := snapshot.reviewEvidence(root, review)
			if err != nil {
				return nil, err
			}
			w.ProjectID = projectID
			return w, nil
		}
	}
	return nil, ErrNotFound
}

// Sync confirms editable definitions without accepting replacement observation or review ledgers.
func (s *Store) Sync(projectID string, revision int64) (*Workspace, error) {
	return s.SyncValidated(projectID, revision, nil)
}

func (s *Store) SyncValidated(projectID string, revision int64, validateConfig func(*Config) error) (*Workspace, error) {
	if s.projects == nil {
		return nil, ErrInvalid
	}
	return s.mutateValidatedConfig(projectID, revision, func(w *Workspace) error {
		root, err := s.openBundle(projectID)
		if err != nil {
			return err
		}
		defer root.Close()
		snapshot, err := loadSnapshot(root)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		config, err := workingConfig(root, snapshot)
		if err != nil {
			return err
		}
		config.Revision = revision
		applyConfig(w, config)
		return validate(&w.Config)
	}, validateConfig)
}

func (s *Store) WriteMemory(projectID, content, expectedSha256 string, revision ...int64) (*Workspace, error) {
	return s.updateMemory(projectID, content, expectedSha256, false, revision)
}

func (s *Store) AppendMemory(projectID, content, expectedSha256 string, revision ...int64) (*Workspace, error) {
	return s.updateMemory(projectID, content, expectedSha256, true, revision)
}

func (s *Store) updateMemory(projectID, content, expectedSha256 string, appendContent bool, revision []int64) (*Workspace, error) {
	if s.projects == nil || !validMemoryInput(content) || !validDigest(expectedSha256) {
		return nil, ErrInvalid
	}
	root, close, err := s.operationRoot(projectID)
	if err != nil {
		return nil, err
	}
	defer close()
	if err := checkMemoryRevision(root, revision); err != nil {
		return nil, err
	}
	target, err := s.openMemoryTarget(projectID, root)
	if err != nil {
		return nil, err
	}
	defer target.Close()
	unlockMemory := s.lockMemoryTarget(projectID, target)
	defer unlockMemory()
	current, err := target.readCurrent(root)
	if err != nil {
		return nil, err
	}
	if hashText(current) != expectedSha256 {
		return nil, ErrConflict
	}
	if err := settleMemoryWrite(root, expectedSha256); err != nil {
		return nil, err
	}
	result := []byte(content)
	oldest := len(result)
	if appendContent {
		result = appendedMemory(current, content)
		oldest = len(result) - len(content)
	}
	result, archive := rollMemory(result, oldest, currentArchiveMonth())
	if len(result) > maxMemory {
		return nil, memoryCapacity(len(current), len(result))
	}
	if err := target.writeArchive(expectedSha256, archive); err != nil {
		return nil, err
	}
	if !bytes.Equal(current, result) {
		if !target.activeTeam {
			if err := atomicFile(root, "memory/history/"+expectedSha256+".md", current); err != nil {
				return nil, err
			}
		}
		if err := target.writeMemory(result); err != nil {
			return nil, err
		}
	}
	return s.confirmedWorkspace(root, projectID)
}

package agentproviders

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
)

type applyJournal struct {
	ID     string     `json:"id"`
	Before []document `json:"before"`
	After  []document `json:"after"`
}

func (s *Store) Apply(ctx context.Context, kind, profileID, revision string) (View, error) {
	return s.apply(ctx, kind, profileID, revision, false, false)
}

func (s *Store) Restore(ctx context.Context, kind, revision string) (View, error) {
	return s.apply(ctx, kind, "", revision, true, false)
}

func (s *Store) UseOfficial(ctx context.Context, kind, revision string) (View, error) {
	return s.apply(ctx, kind, "", revision, false, true)
}

func (s *Store) apply(ctx context.Context, kind, profileID, revision string, restore, official bool, keyChanges ...gatewayKeyChange) (View, error) {
	if err := validateKind(kind); err != nil {
		return View{}, err
	}
	var result View
	err := s.locked(func(state *catalog) error {
		if err := s.prepareNativeWrite(kind); err != nil {
			return err
		}
		current := stateFor(state, kind)
		config, err := s.loadNative(ctx, kind)
		if err != nil {
			return err
		}
		if revision == "" || revision != config.revision() {
			return fmt.Errorf("AGENT_CONFIG_CHANGED")
		}
		if len(keyChanges) > 0 {
			view, viewErr := makeView(kind, current, config)
			if viewErr != nil {
				return viewErr
			}
			if view.Changed || view.ActiveID == "" {
				return fmt.Errorf("AGENT_CONFIG_CHANGED")
			}
			profileID = view.ActiveID
		}
		var fields []field
		var selected *Profile
		if restore {
			if len(current.Original) == 0 || !reflect.DeepEqual(current.Paths, configPaths(config)) {
				return fmt.Errorf("AGENT_CONFIG_RESTORE_UNAVAILABLE")
			}
			fields = current.Original
		} else {
			if official {
				fields = officialFields(kind)
			} else {
				for i := range current.Profiles {
					if current.Profiles[i].ID == profileID {
						selected = &current.Profiles[i]
					}
				}
				if selected == nil {
					return fmt.Errorf("MODEL_PROFILE_NOT_FOUND")
				}
				if len(keyChanges) > 0 {
					change := keyChanges[0]
					if digest(selected) != current.ProfileDigest || (selected.BaseURL != change.base && selected.BaseURL != change.base+"/v1") {
						return fmt.Errorf("AGENT_CONFIG_CHANGED")
					}
					selected.APIKey, selected.KeyEnv = change.key, ""
				}
				fields, err = profileFields(kind, *selected, config.Major)
				if err != nil {
					return err
				}
			}
			if len(current.Original) == 0 || !reflect.DeepEqual(current.Paths, configPaths(config)) {
				current.ClaudeManagedWindow = nil
				current.Original, err = config.capture(defaultFields(kind))
				if err != nil {
					return err
				}
				current.Paths = configPaths(config)
			} else {
				// Newly managed fields need a backup when upgrading an existing preset.
				defaults, captureErr := config.capture(defaultFields(kind))
				if captureErr != nil {
					return captureErr
				}
				for _, candidate := range defaults {
					found := false
					for _, original := range current.Original {
						if candidate.Document == original.Document && reflect.DeepEqual(candidate.Path, original.Path) {
							found = true
							break
						}
					}
					if !found {
						current.Original = append(current.Original, candidate)
					}
				}
			}
		}
		renderFields := fields
		if kind == "claude" && !restore {
			renderFields, err = claudeGatewaySettings(current, config, fields)
			if err != nil {
				return err
			}
		}
		if kind == "claude" {
			renderFields, err = applyClaudeCompactWindow(current, config, selected, renderFields)
			if err != nil {
				return err
			}
		}
		after, err := config.render(renderFields)
		if err != nil {
			return err
		}
		if restore {
			current.ActiveID, current.ProfileDigest, current.NativeDigest = "", "", ""
			current.AppliedFields = nil
			current.Mode = ""
		} else {
			if official {
				current.ActiveID, current.ProfileDigest, current.Mode = "", "", "official"
			} else {
				current.ActiveID, current.ProfileDigest, current.Mode = selected.ID, digest(selected), "custom"
			}
			current.AppliedFields = fields
			captured, captureErr := after.capture(fields)
			if captureErr != nil {
				return captureErr
			}
			current.NativeDigest = digest(captured)
		}
		if err := s.commitNative(ctx, state, config, after); err != nil {
			return err
		}
		result, err = makeView(kind, current, after)
		return err
	})
	return result, err
}

func (s *Store) commitNative(ctx context.Context, state *catalog, before, after nativeConfig) error {
	if ctx.Err() != nil {
		return fmt.Errorf("MODEL_STORE_WRITE_FAILED")
	}
	operation, err := newID()
	if err != nil {
		return fmt.Errorf("MODEL_STORE_WRITE_FAILED")
	}
	journal := applyJournal{ID: operation, Before: before.Documents, After: after.Documents}
	encoded := jsonValue(journal)
	backup := filepath.Join(s.root, "backups", operation+".json")
	if writePrivate(backup, encoded) != nil || writePrivate(filepath.Join(s.root, "pending-apply.json"), encoded) != nil {
		return fmt.Errorf("MODEL_STORE_WRITE_FAILED")
	}
	rollback := func(cause string) error {
		if err := s.recoverPending(state); err != nil {
			return err
		}
		return fmt.Errorf("%s", cause)
	}
	for i, doc := range after.Documents {
		if digest(doc) == digest(before.Documents[i]) {
			continue
		}
		existing, readErr := s.readDocument(before.Documents[i])
		if readErr != nil || digest(existing) != digest(before.Documents[i]) {
			return rollback("AGENT_CONFIG_CHANGED")
		}
		if s.writeDocument(doc) != nil {
			return rollback("AGENT_CONFIG_WRITE_FAILED")
		}
	}
	previousOperation := state.LastOperation
	state.LastOperation = operation
	if err := s.save(state); err != nil {
		state.LastOperation = previousOperation
		return rollback("MODEL_STORE_WRITE_FAILED")
	}
	_ = os.Remove(filepath.Join(s.root, "pending-apply.json"))
	s.trimBackups()
	return nil
}

func (s *Store) recoverPending(state *catalog) error {
	path := filepath.Join(s.root, "pending-apply.json")
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	var journal applyJournal
	if err != nil || len(data) > 6*maxFileSize || json.Unmarshal(data, &journal) != nil || !validID.MatchString(journal.ID) ||
		len(journal.Before) != len(journal.After) || len(journal.Before) == 0 || len(journal.Before) > 2 {
		return fmt.Errorf("AGENT_CONFIG_RECOVERY_REQUIRED")
	}
	if state.LastOperation == journal.ID {
		if os.Remove(path) != nil {
			return fmt.Errorf("MODEL_STORE_WRITE_FAILED")
		}
		return nil
	}
	for i := len(journal.Before) - 1; i >= 0; i-- {
		before, after := journal.Before[i], journal.After[i]
		if !filepath.IsAbs(before.Path) || before.Path != after.Path || before.IsYAML != after.IsYAML {
			return fmt.Errorf("AGENT_CONFIG_RECOVERY_REQUIRED")
		}
		current, readErr := s.readDocument(before)
		if readErr != nil {
			return fmt.Errorf("AGENT_CONFIG_RECOVERY_REQUIRED")
		}
		if digest(current) == digest(before) {
			continue
		}
		if digest(current) != digest(after) {
			return fmt.Errorf("AGENT_CONFIG_RECOVERY_REQUIRED")
		}
		if err := s.writeDocument(before); err != nil {
			return fmt.Errorf("AGENT_CONFIG_RECOVERY_REQUIRED")
		}
	}
	if os.Remove(path) != nil {
		return fmt.Errorf("MODEL_STORE_WRITE_FAILED")
	}
	return nil
}

func (s *Store) trimBackups() {
	dir := filepath.Join(s.root, "backups")
	entries, _ := os.ReadDir(dir)
	var files []os.FileInfo
	for _, entry := range entries {
		name := entry.Name()
		if len(name) != 37 || !validID.MatchString(name[:32]) || name[32:] != ".json" {
			continue
		}
		if info, err := entry.Info(); err == nil && info.Mode().IsRegular() {
			files = append(files, info)
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].ModTime().After(files[j].ModTime()) })
	for i := 20; i < len(files); i++ {
		_ = os.Remove(filepath.Join(dir, files[i].Name()))
	}
}

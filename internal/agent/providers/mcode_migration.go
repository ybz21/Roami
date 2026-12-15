package agentproviders

import (
	"context"
	"path/filepath"
)

func (s *Store) legacyMCodeConfigPath() string {
	return filepath.Join(s.dataRoot, "agents", "mcode", "config.yaml")
}

// MigrateLegacyMCode carries an active pre-global mcode model preset from
// <dataRoot>/agents/mcode/config.yaml into the global MiniMax config directory
// (~/.minimax/config.yaml) so direct `mcode` launches use the configured model
// without prompting for MiniMax login.
func (s *Store) MigrateLegacyMCode(ctx context.Context) error {
	return s.locked(func(state *catalog) error {
		return s.migrateLegacyMCodeLocked(ctx, state)
	})
}

func (s *Store) migrateLegacyMCodeLocked(ctx context.Context, state *catalog) error {
	current := state.Kinds["mcode"]
	if current == nil || current.ActiveID == "" || current.Mode != "custom" {
		return nil
	}
	legacy := s.legacyMCodeConfigPath()
	if len(current.Paths) != 1 || current.Paths[0] != legacy {
		return nil
	}
	target, err := s.mcodeConfigPath()
	if err != nil || target == legacy {
		return err
	}
	var active *Profile
	for i := range current.Profiles {
		if current.Profiles[i].ID == current.ActiveID {
			active = &current.Profiles[i]
			break
		}
	}
	if active == nil {
		return nil
	}
	if err := s.prepareNativeWrite("mcode"); err != nil {
		return err
	}
	config, err := s.readNative(ctx, "mcode", false)
	if err != nil {
		return err
	}
	if config.connectionMode("mcode") != "official" {
		return nil
	}
	fields, err := profileFields("mcode", *active, config.Major)
	if err != nil {
		return err
	}
	original, err := config.capture(defaultFields("mcode"))
	if err != nil {
		return err
	}
	after, err := config.render(fields)
	if err != nil {
		return err
	}
	captured, err := after.capture(fields)
	if err != nil {
		return err
	}
	current.Original = original
	current.Paths = configPaths(config)
	current.AppliedFields = fields
	current.ProfileDigest = digest(*active)
	current.NativeDigest = digest(captured)
	return s.commitNative(ctx, state, config, after)
}

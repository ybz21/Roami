package okr

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/ybz21/Roami/internal/id"
)

func (s *Store) writeBundle(projectID string, create bool, write func(*os.Root) (*Workspace, error)) (*Workspace, error) {
	root, err := s.openBundle(projectID)
	if create && errors.Is(err, fs.ErrNotExist) {
		return s.createBundle(projectID, write)
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	unlock, err := lockBundle(root)
	if err != nil {
		return nil, err
	}
	defer unlock()
	w, err := write(root)
	if err != nil || w == nil {
		return w, err
	}
	return w, s.markFileWorkspace(projectID)
}

func (s *Store) createBundle(projectID string, write func(*os.Root) (*Workspace, error)) (*Workspace, error) {
	project, err := os.OpenRoot(s.projects()[projectID])
	if err != nil {
		return nil, err
	}
	defer project.Close()
	if err := mkdir(project, ".roami"); err != nil {
		return nil, err
	}
	parent, err := project.OpenRoot(".roami")
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	unlock, err := lockProjectFile(parent, ".okr-create.lock")
	if err != nil {
		return nil, err
	}
	defer unlock()
	if _, err := parent.Lstat("okr"); err == nil {
		return s.writeBundle(projectID, false, write)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	name := ".okr-pending-" + id.New()
	if err := parent.Mkdir(name, 0700); err != nil {
		return nil, err
	}
	defer os.RemoveAll(filepath.Join(parent.Name(), name))
	root, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	w, err := write(root)
	if err != nil || w == nil {
		return w, err
	}
	if err := renameInDir(parent, name, "okr"); err != nil {
		return nil, err
	}
	return w, s.markFileWorkspace(projectID)
}

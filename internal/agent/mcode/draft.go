package mcode

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// HasDraft checks the session's persisted composer before another managed submission.
func HasDraft(home, workspace, session string) (bool, error) {
	return hasDraft(home, workspace, session, io.ReadAll)
}

func hasDraft(home, workspace, session string, read func(io.Reader) ([]byte, error)) (bool, error) {
	if !ValidConversationID(session) || !filepath.IsAbs(workspace) || filepath.Clean(workspace) != workspace {
		return false, os.ErrInvalid
	}
	key := func(value string) string {
		sum := sha256.Sum256([]byte(value))
		return hex.EncodeToString(sum[:12])
	}
	directory, name := filepath.Join("v2", "mcode", "drafts", key(workspace)), key(session)+".json"
	file, err := openDraft(home, directory, name)
	if errors.Is(err, os.ErrNotExist) {
		latest, latestErr := openDraft(home, directory, name)
		if latestErr == nil {
			latest.Close()
			return false, os.ErrInvalid
		}
		if errors.Is(latestErr, os.ErrNotExist) {
			return false, nil
		}
		return false, latestErr
	}
	if err != nil {
		return false, err
	}
	defer file.Close()
	before, err := file.Stat()
	if err != nil || !privateFile(before) || before.Size() > maxMessage {
		return false, os.ErrInvalid
	}
	raw, err := read(io.LimitReader(file, maxMessage+1))
	if err != nil || int64(len(raw)) != before.Size() {
		return false, os.ErrInvalid
	}
	after, err := file.Stat()
	if err != nil || !sameDraftVersion(before, after) {
		return false, os.ErrInvalid
	}
	latest, err := openDraft(home, directory, name)
	if err != nil {
		return false, err
	}
	defer latest.Close()
	current, err := latest.Stat()
	if err != nil || !sameDraftVersion(before, current) {
		return false, os.ErrInvalid
	}
	verified, err := io.ReadAll(io.LimitReader(latest, maxMessage+1))
	if err != nil || !bytes.Equal(raw, verified) {
		return false, os.ErrInvalid
	}
	var draft struct {
		SchemaVersion int
		Editor        *struct {
			SchemaVersion          int
			Text                   *string
			Pastes                 []json.RawMessage
			AttachmentPlaceholders []json.RawMessage
		}
		Attachments      []json.RawMessage
		RetrySubmissions []json.RawMessage
	}
	if json.Unmarshal(raw, &draft) != nil ||
		draft.SchemaVersion != 2 || draft.Editor == nil || draft.Editor.SchemaVersion != 1 || draft.Editor.Text == nil {
		return false, os.ErrInvalid
	}
	return *draft.Editor.Text != "" || len(draft.Editor.Pastes)+len(draft.Editor.AttachmentPlaceholders)+
		len(draft.Attachments)+len(draft.RetrySubmissions) != 0, nil
}

func openDraft(home, directory, name string) (*os.File, error) {
	root, err := openHome(home)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	dir, err := storeDirectory(root, directory)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return openPrivate(dir, name)
}

func sameDraftVersion(a, b os.FileInfo) bool {
	return privateFile(b) && os.SameFile(a, b) && a.Mode() == b.Mode() &&
		a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

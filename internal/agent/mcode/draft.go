package mcode

import (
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
	if !ValidConversationID(session) || !filepath.IsAbs(workspace) || filepath.Clean(workspace) != workspace {
		return false, os.ErrInvalid
	}
	key := func(value string) string {
		sum := sha256.Sum256([]byte(value))
		return hex.EncodeToString(sum[:12])
	}
	root, err := openHome(home)
	if err != nil {
		return false, err
	}
	defer root.Close()
	dir, err := storeDirectory(root, filepath.Join("v2", "mcode", "drafts", key(workspace)))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer dir.Close()
	file, err := openPrivate(dir, key(session)+".json")
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, maxMessage+1))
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
	if err != nil || len(raw) > maxMessage || json.Unmarshal(raw, &draft) != nil ||
		draft.SchemaVersion != 2 || draft.Editor == nil || draft.Editor.SchemaVersion != 1 || draft.Editor.Text == nil {
		return false, os.ErrInvalid
	}
	return *draft.Editor.Text != "" || len(draft.Editor.Pastes)+len(draft.Editor.AttachmentPlaceholders)+
		len(draft.Attachments)+len(draft.RetrySubmissions) != 0, nil
}

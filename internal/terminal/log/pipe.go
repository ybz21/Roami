package terminallog

import (
	"io"
	"os"
)

// CopyPipe holds the writer lease for the lifetime of the terminal output pipe.
func CopyPipe(dir, session string, maxBytes int64) error {
	store := &Writers{Dir: dir}
	w, err := store.Open(session, maxBytes)
	if err != nil {
		return err
	}
	defer w.Close()
	_, err = io.Copy(w, os.Stdin)
	return err
}

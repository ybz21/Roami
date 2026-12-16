package session

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/ybz21/Roami/internal/memguard"
)

func MemoryRecovery(command string, w io.Writer) error {
	switch command {
	case "memory-status":
		return json.NewEncoder(w).Encode(memguard.Compression())
	case "memory-setup-script":
		_, err := w.Write(memguard.CompressionSetup)
		return err
	default:
		return fmt.Errorf("session %s requires the native terminal host (roami-term)", command)
	}
}

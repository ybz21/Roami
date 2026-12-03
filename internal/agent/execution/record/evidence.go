package record

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
)

var EvidenceDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

var ConversationID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func CanonicalDirectory(directory string) (string, error) {
	if !filepath.IsAbs(directory) {
		return "", fmt.Errorf("INVALID_EXECUTION_DIRECTORY")
	}
	canonical, err := filepath.EvalSymlinks(directory)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(canonical)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("INVALID_EXECUTION_DIRECTORY")
	}
	return filepath.Clean(canonical), nil
}

func Hash(value string) string {
	hash := sha256.Sum256([]byte(value))
	return hex.EncodeToString(hash[:])
}

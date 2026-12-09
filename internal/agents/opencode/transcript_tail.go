package opencode

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/ybz21/Roami/internal/agent/execution/output"
	execrecord "github.com/ybz21/Roami/internal/agent/execution/record"
)

// TranscriptTail reads the newest assistant text excerpts from a verified, idle OpenCode SQLite session.
func TranscriptTail(binding execrecord.SessionBinding) (execrecord.TranscriptTail, error) {
	unavailable := fmt.Errorf("ROLLOVER_TRANSCRIPT_UNAVAILABLE")
	dbPath, info := ownedDBPath(binding)
	if info == nil {
		return execrecord.TranscriptTail{}, unavailable
	}
	db, err := openReadOnlyDB(dbPath)
	if err != nil {
		return execrecord.TranscriptTail{}, unavailable
	}
	defer db.Close()

	ctx, cancel := context.WithTimeout(context.Background(), openCodeQueryTimeout)
	defer cancel()

	sess, ok := loadVerifiedSession(ctx, db, binding)
	if !ok {
		return execrecord.TranscriptTail{}, unavailable
	}

	var maxSeq int64
	if err := db.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) FROM session_message WHERE session_id = ?`, binding.ProviderID).Scan(&maxSeq); err != nil {
		return execrecord.TranscriptTail{}, unavailable
	}

	var maxRow, totalBytes int64
	if err := db.QueryRowContext(
		ctx,
		`SELECT COALESCE(MAX(LENGTH(CAST(data AS BLOB))), 0), COALESCE(SUM(LENGTH(CAST(data AS BLOB))), 0) FROM (SELECT data FROM session_message WHERE session_id = ? AND type = 'assistant' ORDER BY seq DESC LIMIT 20)`,
		binding.ProviderID,
	).Scan(&maxRow, &totalBytes); err != nil || maxRow > maxOpenCodeRowBytes || totalBytes > maxOpenCodeEvidenceBytes {
		return execrecord.TranscriptTail{}, unavailable
	}

	rows, err := db.QueryContext(
		ctx,
		`SELECT id, seq, data FROM session_message WHERE session_id = ? AND type = 'assistant' ORDER BY seq DESC LIMIT 20`,
		binding.ProviderID,
	)
	if err != nil {
		return execrecord.TranscriptTail{}, unavailable
	}
	defer rows.Close()

	type rowItem struct {
		id   string
		seq  int64
		data string
		text string
	}
	var collected []rowItem
	var scannedBytes int64
	for rows.Next() && len(collected) < 6 {
		var id, data string
		var seq int64
		if rows.Scan(&id, &seq, &data) != nil {
			return execrecord.TranscriptTail{}, unavailable
		}
		rowBytes := int64(len(data))
		if rowBytes > maxOpenCodeRowBytes {
			return execrecord.TranscriptTail{}, unavailable
		}
		scannedBytes += rowBytes
		if scannedBytes > maxOpenCodeEvidenceBytes {
			return execrecord.TranscriptTail{}, unavailable
		}
		var msg dbAssistantMessage
		if json.Unmarshal([]byte(data), &msg) != nil {
			continue
		}
		var parts []string
		for _, part := range msg.Content {
			if part.Type == "text" && strings.TrimSpace(part.Text) != "" {
				parts = append(parts, part.Text)
			}
		}
		text := strings.TrimSpace(strings.Join(parts, "\n"))
		if text == "" {
			continue
		}
		collected = append(collected, rowItem{
			id:   id,
			seq:  seq,
			data: data,
			text: output.Truncate(text, 550),
		})
	}
	if rows.Err() != nil || len(collected) == 0 {
		return execrecord.TranscriptTail{}, unavailable
	}
	if !sessionSnapshotStable(ctx, db, dbPath, info, sess, maxSeq) {
		return execrecord.TranscriptTail{}, unavailable
	}

	// Reverse back into chronological order.
	for i, j := 0, len(collected)-1; i < j; i, j = i+1, j-1 {
		collected[i], collected[j] = collected[j], collected[i]
	}

	hash := sha256.New()
	excerpts := make([]string, 0, len(collected))
	for _, item := range collected {
		writeHashFields(hash, item.id, strconv.FormatInt(item.seq, 10), item.data)
		excerpts = append(excerpts, item.text)
	}
	return execrecord.TranscriptTail{
		SHA256: hex.EncodeToString(hash.Sum(nil)),
		Start:  collected[0].seq,
		End:    collected[len(collected)-1].seq,
		Text:   strings.Join(excerpts, "\n\n"),
	}, nil
}

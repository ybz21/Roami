// Package deviceactivity tracks lightweight session-to-device attribution
// (browser tabs and phones) with active timestamps and cross-process file storage.
package deviceactivity

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/filelock"
)

type DeviceKind string

const (
	DeviceBrowser DeviceKind = "browser"
	DevicePhone   DeviceKind = "phone"

	maxHistoryPerResource = 8
	conflictWindowMs      = 30_000
	staleRecordTTLMs      = 24 * 3600 * 1000
	inFlightStaleMs       = 90_000
)

type Event struct {
	SessionID    string     `json:"sessionId"`
	DeviceKind   DeviceKind `json:"deviceKind"`
	ResourceID   string     `json:"resourceId"`
	ResourceName string     `json:"resourceName,omitempty"`
	Alias        string     `json:"alias,omitempty"`
	URL          string     `json:"url,omitempty"`
	Action       string     `json:"action,omitempty"`
	OperationID  string     `json:"operationId,omitempty"`
	ActiveAt     int64      `json:"activeAt,omitempty"`
	InFlight     bool       `json:"inFlight"`
	EventType    string     `json:"eventType,omitempty"` // operation_start | operation_finish | touch
}

type HistoryItem struct {
	OperationID string `json:"operationId,omitempty"`
	SessionID   string `json:"sessionId"`
	Action      string `json:"action"`
	At          int64  `json:"at"`
}

type InFlightOp struct {
	SessionID string `json:"sessionId"`
	StartedAt int64  `json:"startedAt"`
}

type ConflictInfo struct {
	SessionID string `json:"sessionId"`
	ActiveAt  int64  `json:"activeAt"`
}

type Record struct {
	DeviceKind     DeviceKind            `json:"deviceKind"`
	ResourceID     string                `json:"resourceId"`
	ResourceName   string                `json:"resourceName,omitempty"`
	Alias          string                `json:"alias,omitempty"`
	URL            string                `json:"url,omitempty"`
	OwnerSessionID string                `json:"ownerSessionId,omitempty"`
	LastSessionID  string                `json:"lastSessionId"`
	LastAction     string                `json:"lastAction,omitempty"`
	LastActiveAt   int64                 `json:"lastActiveAt"`
	InFlight       bool                  `json:"inFlight"`
	InFlightOps    map[string]InFlightOp `json:"inFlightOps,omitempty"`
	ConflictWith   *ConflictInfo         `json:"conflictWith,omitempty"`
	History        []HistoryItem         `json:"history,omitempty"`
}

type SessionSummary struct {
	SessionID         string `json:"sessionId"`
	LastActiveDevice  string `json:"lastActiveDevice,omitempty"` // browser | phone
	ActiveBrowserTab  string `json:"activeBrowserTab,omitempty"`
	BrowserActiveAt   int64  `json:"browserActiveAt,omitempty"`
	BrowserInFlight   bool   `json:"browserInFlight,omitempty"`
	ActivePhoneSerial string `json:"activePhoneSerial,omitempty"`
	PhoneAlias        string `json:"phoneAlias,omitempty"`
	PhoneActiveAt     int64  `json:"phoneActiveAt,omitempty"`
	PhoneInFlight     bool   `json:"phoneInFlight,omitempty"`
}

type Snapshot struct {
	Records   []Record                  `json:"records"`
	BySession map[string]SessionSummary `json:"bySession"`
	UpdatedAt int64                     `json:"updatedAt"`
}

type persistedLedger struct {
	Records   map[string]Record `json:"records"`
	UpdatedAt int64             `json:"updatedAt"`
}

var validSessionID = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)

func NormalizeSessionID(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || !validSessionID.MatchString(s) {
		return ""
	}
	return s
}

func SanitizeAction(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) > 120 {
		s = s[:120]
	}
	return s
}

func recordKey(kind DeviceKind, resourceID string) string {
	return string(kind) + ":" + resourceID
}

func ledgerPath(root string) string {
	return filepath.Join(root, "device-activity.json")
}

func pruneExpiredInFlightOps(ops map[string]InFlightOp, now int64) map[string]InFlightOp {
	if len(ops) == 0 {
		return nil
	}
	out := make(map[string]InFlightOp, len(ops))
	for k, op := range ops {
		if now-op.StartedAt <= inFlightStaleMs {
			out[k] = op
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func latestInFlightSession(ops map[string]InFlightOp) (string, int64) {
	var bestSID string
	var bestAt int64
	for _, op := range ops {
		if op.StartedAt >= bestAt {
			bestAt = op.StartedAt
			bestSID = op.SessionID
		}
	}
	return bestSID, bestAt
}

// Apply records a single activity event into the file-locked ledger.
func Apply(root string, ev Event) (Record, error) {
	if root == "" || (ev.DeviceKind != DeviceBrowser && ev.DeviceKind != DevicePhone) || strings.TrimSpace(ev.ResourceID) == "" {
		return Record{}, nil
	}
	sid := NormalizeSessionID(ev.SessionID)
	if sid == "" {
		sid = "external"
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return Record{}, err
	}
	lockFile, err := os.OpenFile(filepath.Join(root, "device-activity.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return Record{}, err
	}
	defer lockFile.Close()
	unlock, err := filelock.Lock(lockFile, false, false)
	if err != nil {
		return Record{}, err
	}
	defer func() { _ = unlock() }()

	ledger := readLedgerUnlocked(root)
	now := ev.ActiveAt
	if now <= 0 {
		now = time.Now().UnixMilli()
	}

	key := recordKey(ev.DeviceKind, ev.ResourceID)
	rec := ledger.Records[key]
	rec.DeviceKind = ev.DeviceKind
	rec.ResourceID = ev.ResourceID
	if ev.ResourceName != "" {
		rec.ResourceName = ev.ResourceName
	}
	if ev.Alias != "" {
		rec.Alias = ev.Alias
	}
	if ev.URL != "" {
		rec.URL = ev.URL
	}
	if rec.OwnerSessionID == "" {
		rec.OwnerSessionID = sid
	}

	rec.InFlightOps = pruneExpiredInFlightOps(rec.InFlightOps, now)
	opKey := strings.TrimSpace(ev.OperationID)
	if opKey == "" {
		opKey = sid
	}

	// Phone conflict detection: different non-external session operated same phone within 30s.
	if ev.EventType != "operation_finish" && ev.DeviceKind == DevicePhone &&
		rec.LastSessionID != "" && rec.LastSessionID != sid &&
		rec.LastSessionID != "external" && sid != "external" && now-rec.LastActiveAt <= conflictWindowMs {
		rec.ConflictWith = &ConflictInfo{SessionID: rec.LastSessionID, ActiveAt: rec.LastActiveAt}
	} else if rec.ConflictWith != nil && now-rec.ConflictWith.ActiveAt > conflictWindowMs {
		rec.ConflictWith = nil
	}

	action := SanitizeAction(ev.Action)
	if ev.EventType == "operation_finish" || (!ev.InFlight && ev.EventType != "operation_start") {
		if rec.InFlightOps != nil {
			delete(rec.InFlightOps, opKey)
			if len(rec.InFlightOps) == 0 {
				rec.InFlightOps = nil
			}
		}
		// Keep attribution on another still-running session rather than clobbering it on finish.
		if activeSID, _ := latestInFlightSession(rec.InFlightOps); activeSID != "" && activeSID != sid {
			rec.LastSessionID = activeSID
			rec.InFlight = true
		} else {
			rec.LastSessionID = sid
			if action != "" {
				rec.LastAction = action
			}
			rec.InFlight = len(rec.InFlightOps) > 0
		}
		rec.LastActiveAt = max(now, rec.LastActiveAt)
	} else {
		if ev.InFlight {
			if rec.InFlightOps == nil {
				rec.InFlightOps = map[string]InFlightOp{}
			}
			rec.InFlightOps[opKey] = InFlightOp{SessionID: sid, StartedAt: now}
		}
		rec.LastSessionID = sid
		if action != "" {
			rec.LastAction = action
		}
		rec.LastActiveAt = max(now, rec.LastActiveAt)
		rec.InFlight = ev.InFlight || len(rec.InFlightOps) > 0
	}

	// Append history once per operation (avoid duplicating long >2s operations on finish).
	if action != "" {
		duplicateOp := ev.EventType == "operation_finish" && hasHistoryOperation(rec.History, ev.OperationID, sid, action)
		if !duplicateOp {
			item := HistoryItem{OperationID: ev.OperationID, SessionID: sid, Action: action, At: now}
			rec.History = append([]HistoryItem{item}, rec.History...)
			if len(rec.History) > maxHistoryPerResource {
				rec.History = rec.History[:maxHistoryPerResource]
			}
		}
	}

	ledger.Records[key] = rec
	pruneStaleUnlocked(&ledger, now)
	ledger.UpdatedAt = now
	if err := writeLedgerUnlocked(root, ledger); err != nil {
		return rec, err
	}
	return rec, nil
}

func hasHistoryOperation(history []HistoryItem, opID, sid, action string) bool {
	if opID != "" {
		for _, item := range history {
			if item.OperationID == opID {
				return true
			}
		}
		return false
	}
	return len(history) > 0 && history[0].SessionID == sid && history[0].Action == action
}

// ReadSnapshot reads the current device activity snapshot without mutating disk.
func ReadSnapshot(root string) Snapshot {
	now := time.Now().UnixMilli()
	ledger := readLedgerUnlocked(root)
	pruneStaleUnlocked(&ledger, now)

	records := make([]Record, 0, len(ledger.Records))
	bySession := map[string]SessionSummary{}

	for _, rec := range ledger.Records {
		rec.InFlightOps = pruneExpiredInFlightOps(rec.InFlightOps, now)
		if len(rec.InFlightOps) > 0 {
			rec.InFlight = true
		} else if rec.InFlight && now-rec.LastActiveAt > inFlightStaleMs {
			rec.InFlight = false
		}
		if rec.ConflictWith != nil && now-rec.ConflictWith.ActiveAt > conflictWindowMs {
			rec.ConflictWith = nil
		}
		records = append(records, rec)

		sid := rec.LastSessionID
		if sid == "" {
			continue
		}
		sum := bySession[sid]
		sum.SessionID = sid
		if rec.DeviceKind == DeviceBrowser {
			if rec.LastActiveAt >= sum.BrowserActiveAt {
				sum.ActiveBrowserTab = rec.ResourceID
				sum.BrowserActiveAt = rec.LastActiveAt
				sum.BrowserInFlight = rec.InFlight
			}
		} else if rec.DeviceKind == DevicePhone {
			if rec.LastActiveAt >= sum.PhoneActiveAt {
				sum.ActivePhoneSerial = rec.ResourceID
				sum.PhoneAlias = rec.Alias
				sum.PhoneActiveAt = rec.LastActiveAt
				sum.PhoneInFlight = rec.InFlight
			}
		}
		if sum.BrowserActiveAt >= sum.PhoneActiveAt && sum.BrowserActiveAt > 0 {
			sum.LastActiveDevice = string(DeviceBrowser)
		} else if sum.PhoneActiveAt > 0 {
			sum.LastActiveDevice = string(DevicePhone)
		}
		bySession[sid] = sum
	}

	sort.Slice(records, func(i, j int) bool {
		if records[i].LastActiveAt != records[j].LastActiveAt {
			return records[i].LastActiveAt > records[j].LastActiveAt
		}
		return records[i].ResourceID < records[j].ResourceID
	})

	return Snapshot{
		Records:   records,
		BySession: bySession,
		UpdatedAt: ledger.UpdatedAt,
	}
}

// LastSessionResource returns the most recently active resourceId for (sessionID, kind).
func LastSessionResource(root, sessionID string, kind DeviceKind) string {
	sid := NormalizeSessionID(sessionID)
	if root == "" || sid == "" {
		return ""
	}
	snap := ReadSnapshot(root)
	sum, ok := snap.BySession[sid]
	if !ok {
		return ""
	}
	if kind == DeviceBrowser {
		return sum.ActiveBrowserTab
	}
	return sum.ActivePhoneSerial
}

func pruneStaleUnlocked(ledger *persistedLedger, now int64) {
	for k, rec := range ledger.Records {
		if now-rec.LastActiveAt > staleRecordTTLMs {
			delete(ledger.Records, k)
		}
	}
}

func readLedgerUnlocked(root string) persistedLedger {
	out := persistedLedger{Records: map[string]Record{}}
	if root == "" {
		return out
	}
	b, err := os.ReadFile(ledgerPath(root))
	if err != nil || len(b) == 0 {
		return out
	}
	if err := json.Unmarshal(b, &out); err != nil || out.Records == nil {
		return persistedLedger{Records: map[string]Record{}}
	}
	return out
}

func writeLedgerUnlocked(root string, ledger persistedLedger) error {
	data, err := json.Marshal(ledger)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(root, "device-activity-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		_ = os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Chmod(name, 0600); err != nil {
		_ = os.Remove(name)
		return err
	}
	return os.Rename(name, ledgerPath(root))
}

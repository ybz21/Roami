package swarm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/ybz21/Roami/internal/teammemory"
)

const (
	MemoryScopeTeam   = "team"
	MemoryScopeMember = "member"

	teamMemoryMaxBytes   = 32768
	teamMemoryMaxLines   = 320
	memberMemoryMaxBytes = 32768
	memberMemoryMaxLines = 400

	memorySoftRatioPercent   = 85
	memoryTargetRatioPercent = 70
	memoryRollbackSlots      = 3

	defaultMemberAppendSection = "## 实操经验沉淀"
	defaultTeamAppendSection   = "## 实操避坑与有效命令（跨会话复用，淘汰失效条目）"
)

var (
	memoryDatedEntryRe   = regexp.MustCompile(`^\s*[-*]\s*\[(\d{4}-\d{2}(?:-\d{2})?)\]`)
	memoryDatedHeadingRe = regexp.MustCompile(`^##\s+(\d{4}-\d{2})(?:-\d{2})?\b`)
)

// ReadMemoryRequest addresses a team or member managed memory file.
type ReadMemoryRequest struct {
	Scope         string `json:"scope"`
	MemberRef     string `json:"member,omitempty"`
	ActorMemberID string `json:"-"`
}

// WriteMemoryRequest replaces a managed memory file with optional CAS protection.
type WriteMemoryRequest struct {
	Scope          string `json:"scope"`
	MemberRef      string `json:"member,omitempty"`
	Content        string `json:"content"`
	ExpectedSHA256 string `json:"expectedSha256,omitempty"`
	ActorMemberID  string `json:"-"`
}

// AppendMemoryRequest appends an entry into a managed memory file (and target section).
type AppendMemoryRequest struct {
	Scope          string `json:"scope"`
	MemberRef      string `json:"member,omitempty"`
	Section        string `json:"section,omitempty"`
	Entry          string `json:"entry"`
	ExpectedSHA256 string `json:"expectedSha256,omitempty"`
	ActorMemberID  string `json:"-"`
}

// CompactMemoryRequest explicitly triggers rolling archive compaction on a managed memory file.
type CompactMemoryRequest struct {
	Scope         string `json:"scope"`
	MemberRef     string `json:"member,omitempty"`
	ActorMemberID string `json:"-"`
}

// MemoryDocument is the read/write response for a host-managed memory file.
type MemoryDocument struct {
	Scope      string `json:"scope"`
	ScopeKey   string `json:"scopeKey"`
	MemberSlug string `json:"memberSlug,omitempty"`
	Path       string `json:"path"`
	Content    string `json:"content"`
	SHA256     string `json:"sha256,omitempty"`
	Bytes      int64  `json:"bytes"`
	Lines      int    `json:"lines"`
	Exists     bool   `json:"exists"`
	MaxBytes   int64  `json:"maxBytes"`
	MaxLines   int    `json:"maxLines"`
	Compacted  bool   `json:"compacted,omitempty"`
	ArchivedTo string `json:"archivedTo,omitempty"`
	UpdatedMS  int64  `json:"updatedMs,omitempty"`
}

// MemoryCompactResult summarizes an explicit or automatic rolling compaction.
type MemoryCompactResult struct {
	MemoryDocument
	ArchivedEntries int   `json:"archivedEntries"`
	FreedBytes      int64 `json:"freedBytes"`
}

// MemoryScopeStatus reports drift and capacity health for one managed memory scope.
// It exposes both limitBytes/limitLines/overLimit (Track C UI contract) and
// maxBytes/maxLines/overSoftLimit/overHardLimit (detailed CLI/diagnostics fields).
type MemoryScopeStatus struct {
	Scope          string `json:"scope"`
	ScopeKey       string `json:"scopeKey"`
	MemberSlug     string `json:"memberSlug,omitempty"`
	Path           string `json:"path"`
	Exists         bool   `json:"exists"`
	Bytes          int64  `json:"bytes"`
	Lines          int    `json:"lines"`
	LimitBytes     int64  `json:"limitBytes"`
	LimitLines     int    `json:"limitLines"`
	MaxBytes       int64  `json:"maxBytes"`
	MaxLines       int    `json:"maxLines"`
	DiskSHA256     string `json:"diskSha256,omitempty"`
	RecordedSHA256 string `json:"recordedSha256,omitempty"`
	Drifted        bool   `json:"drifted"`
	OverLimit      bool   `json:"overLimit"`
	OverSoftLimit  bool   `json:"overSoftLimit"`
	OverHardLimit  bool   `json:"overHardLimit"`
	UpdatedMS      int64  `json:"updatedMs,omitempty"`
}

// MemoryStatusReport aggregates drift and capacity status across all scopes of a Swarm.
// Both Items (Track C UI contract) and Scopes (backward compatibility) are populated identically.
type MemoryStatusReport struct {
	SwarmID      string              `json:"swarmId"`
	TeamSlug     string              `json:"teamSlug"`
	HasDrift     bool                `json:"hasDrift"`
	HasOverLimit bool                `json:"hasOverLimit"`
	Items        []MemoryScopeStatus `json:"items"`
	Scopes       []MemoryScopeStatus `json:"scopes"`
}

type resolvedMemoryTarget struct {
	scope      string
	scopeKey   string
	memberSlug string
	relPath    string
	absPath    string
	archiveRel string
	archiveDir string
	maxBytes   int64
	maxLines   int
	softBytes  int64
	softLines  int
}

// verifyNoSymlinkComponents walks every existing path component from projectDir down to relPath
// via os.Lstat and rejects any symlink component with ErrScopeMismatch.
func verifyNoSymlinkComponents(projectDir, relPath string) error {
	cleanRel := filepath.ToSlash(filepath.Clean(strings.TrimSpace(relPath)))
	if cleanRel == "." || cleanRel == "" || strings.HasPrefix(cleanRel, "/") || cleanRel == ".." || strings.HasPrefix(cleanRel, "../") {
		return fmt.Errorf("%w: invalid relative path %q", ErrScopeMismatch, relPath)
	}
	cur := filepath.Clean(projectDir)
	for _, seg := range strings.Split(cleanRel, "/") {
		if seg == "" || seg == "." {
			continue
		}
		cur = filepath.Join(cur, seg)
		info, err := os.Lstat(cur)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				// Non-existent suffix cannot be a symlink yet.
				return nil
			}
			return fmt.Errorf("lstat %s: %w", cur, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: symlink component %q is not permitted in managed path %q", ErrScopeMismatch, seg, relPath)
		}
	}
	return nil
}

func (s *Service) resolveMemoryTarget(entry SwarmEntry, scope, memberRef, actorRef string, requireWrite bool) (resolvedMemoryTarget, error) {
	scope = strings.ToLower(strings.TrimSpace(scope))
	if scope == "" {
		scope = MemoryScopeTeam
	}
	if scope != MemoryScopeTeam && scope != MemoryScopeMember {
		return resolvedMemoryTarget{}, fmt.Errorf("%w: invalid memory scope %q (want team|member)", ErrInvalid, scope)
	}
	teamSlug := strings.TrimSpace(entry.Slug)
	if teamSlug == "" {
		return resolvedMemoryTarget{}, fmt.Errorf("%w: swarm %s has no slug", ErrInvalid, entry.ID)
	}

	var actor *Member
	var target *Member
	err := s.store.WithInstance(entry.ID, func(db *InstanceDB) error {
		if actorRef = strings.TrimSpace(actorRef); actorRef != "" {
			m, err := db.ResolveMember(actorRef, false)
			if err != nil {
				return err
			}
			actor = &m
		}
		if scope == MemoryScopeMember {
			ref := strings.TrimSpace(memberRef)
			if ref == "" && actor != nil {
				ref = actor.ID
			}
			if ref == "" {
				return fmt.Errorf("%w: member reference is required for member memory scope", ErrInvalid)
			}
			m, err := db.ResolveMember(ref, false)
			if err != nil {
				return err
			}
			target = &m
		}
		return nil
	})
	if err != nil {
		return resolvedMemoryTarget{}, err
	}

	if requireWrite && actor != nil {
		switch scope {
		case MemoryScopeTeam:
			if actor.Role != RoleMain {
				return resolvedMemoryTarget{}, fmt.Errorf("%w: only main or human may modify team MEMORY.md (caller %q is %s)", ErrMemoryForbidden, actor.Slug, actor.Role)
			}
		case MemoryScopeMember:
			if actor.Role != RoleMain && actor.Slug != target.Slug {
				return resolvedMemoryTarget{}, fmt.Errorf("%w: member %q cannot modify %q AGENTS.md", ErrMemoryForbidden, actor.Slug, target.Slug)
			}
		}
	}

	if scope == MemoryScopeTeam {
		rel := filepath.ToSlash(filepath.Join(".roami", "teams", teamSlug, "MEMORY.md"))
		archRel := filepath.ToSlash(filepath.Join(".roami", "teams", teamSlug, "archive"))
		return resolvedMemoryTarget{
			scope:      MemoryScopeTeam,
			scopeKey:   "team",
			relPath:    rel,
			absPath:    filepath.Join(entry.ProjectDir, ".roami", "teams", teamSlug, "MEMORY.md"),
			archiveRel: archRel,
			archiveDir: filepath.Join(entry.ProjectDir, ".roami", "teams", teamSlug, "archive"),
			maxBytes:   teamMemoryMaxBytes,
			maxLines:   teamMemoryMaxLines,
			softBytes:  teamMemoryMaxBytes * memorySoftRatioPercent / 100,
			softLines:  teamMemoryMaxLines * memorySoftRatioPercent / 100,
		}, nil
	}

	rel := filepath.ToSlash(filepath.Join(".roami", "teams", teamSlug, "roles", target.Slug, "AGENTS.md"))
	archRel := filepath.ToSlash(filepath.Join(".roami", "teams", teamSlug, "roles", target.Slug, "archive"))
	return resolvedMemoryTarget{
		scope:      MemoryScopeMember,
		scopeKey:   "member:" + target.Slug,
		memberSlug: target.Slug,
		relPath:    rel,
		absPath:    filepath.Join(entry.ProjectDir, ".roami", "teams", teamSlug, "roles", target.Slug, "AGENTS.md"),
		archiveRel: archRel,
		archiveDir: filepath.Join(entry.ProjectDir, ".roami", "teams", teamSlug, "roles", target.Slug, "archive"),
		maxBytes:   memberMemoryMaxBytes,
		maxLines:   memberMemoryMaxLines,
		softBytes:  memberMemoryMaxBytes * memorySoftRatioPercent / 100,
		softLines:  memberMemoryMaxLines * memorySoftRatioPercent / 100,
	}, nil
}

// ReadMemory reads a host-managed team MEMORY.md or member AGENTS.md file.
func (s *Service) ReadMemory(ctx context.Context, swarmID string, req ReadMemoryRequest) (MemoryDocument, error) {
	govMu := s.governanceLock(swarmID)
	govMu.Lock()
	defer govMu.Unlock()

	entry, err := s.store.GetSwarm(swarmID)
	if err != nil {
		return MemoryDocument{}, err
	}
	target, err := s.resolveMemoryTarget(entry, req.Scope, req.MemberRef, req.ActorMemberID, false)
	if err != nil {
		return MemoryDocument{}, err
	}
	unlockPath := teammemory.LockPath(target.absPath)
	defer unlockPath()
	if err := verifyNoSymlinkComponents(entry.ProjectDir, target.relPath); err != nil {
		return MemoryDocument{}, err
	}
	content, digest, size, lines, exists, err := readMemoryFile(target.absPath)
	if err != nil {
		return MemoryDocument{}, err
	}
	var updatedMS int64
	_ = s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		if md, mdErr := db.GetMemoryDigest(target.scopeKey); mdErr == nil {
			updatedMS = md.UpdatedMS
		}
		return nil
	})
	return MemoryDocument{
		Scope:      target.scope,
		ScopeKey:   target.scopeKey,
		MemberSlug: target.memberSlug,
		Path:       target.relPath,
		Content:    content,
		SHA256:     digest,
		Bytes:      size,
		Lines:      lines,
		Exists:     exists,
		MaxBytes:   target.maxBytes,
		MaxLines:   target.maxLines,
		UpdatedMS:  updatedMS,
	}, nil
}

// WriteMemory writes a host-managed memory file with owner permission checks,
// optional CAS (expectedSha256), 3-slot cyclic rollback backup, automatic rolling
// archive at 80% capacity, hard capacity enforcement (checked BEFORE writing archives),
// symlink rejection, atomic rename, and digest tracking.
func (s *Service) WriteMemory(ctx context.Context, swarmID string, req WriteMemoryRequest) (MemoryDocument, error) {
	govMu := s.governanceLock(swarmID)
	govMu.Lock()
	defer govMu.Unlock()

	entry, err := s.store.GetSwarm(swarmID)
	if err != nil {
		return MemoryDocument{}, err
	}
	target, err := s.resolveMemoryTarget(entry, req.Scope, req.MemberRef, req.ActorMemberID, true)
	if err != nil {
		return MemoryDocument{}, err
	}
	unlockPath := teammemory.LockPath(target.absPath)
	defer unlockPath()
	return s.writeMemoryLocked(entry, target, req.Content, strings.TrimSpace(req.ExpectedSHA256))
}

// AppendMemory appends an entry to a host-managed memory file (defaulting to
// "## 实操经验沉淀" for member AGENTS.md) and runs the full WriteMemory guard pipeline.
func (s *Service) AppendMemory(ctx context.Context, swarmID string, req AppendMemoryRequest) (MemoryDocument, error) {
	text := strings.TrimSpace(req.Entry)
	if text == "" {
		return MemoryDocument{}, fmt.Errorf("%w: memory append entry is required", ErrInvalid)
	}

	govMu := s.governanceLock(swarmID)
	govMu.Lock()
	defer govMu.Unlock()

	entry, err := s.store.GetSwarm(swarmID)
	if err != nil {
		return MemoryDocument{}, err
	}
	target, err := s.resolveMemoryTarget(entry, req.Scope, req.MemberRef, req.ActorMemberID, true)
	if err != nil {
		return MemoryDocument{}, err
	}
	unlockPath := teammemory.LockPath(target.absPath)
	defer unlockPath()
	if err := verifyNoSymlinkComponents(entry.ProjectDir, target.relPath); err != nil {
		return MemoryDocument{}, err
	}

	existing, currentSHA, _, _, exists, err := readMemoryFile(target.absPath)
	if err != nil {
		return MemoryDocument{}, err
	}
	expected := strings.TrimSpace(req.ExpectedSHA256)
	if expected != "" && expected != currentSHA {
		return MemoryDocument{}, fmt.Errorf("%w: memory %s changed concurrently (expected %s, actual %s)", ErrConflict, target.relPath, expected, currentSHA)
	}

	section := strings.TrimSpace(req.Section)
	if section == "" {
		if target.scope == MemoryScopeMember {
			section = defaultMemberAppendSection
		} else {
			section = defaultTeamAppendSection
		}
	} else if !strings.HasPrefix(section, "#") {
		section = "## " + section
	}

	if !exists || strings.TrimSpace(existing) == "" {
		if target.scope == MemoryScopeTeam {
			existing = fmt.Sprintf("# %s 团队记忆\n\n%s\n", entry.Name, section)
		} else {
			existing = fmt.Sprintf("# %s 角色手册\n\n%s\n", target.memberSlug, section)
		}
	}

	updatedContent := appendEntryToSection(existing, section, text)
	return s.writeMemoryLocked(entry, target, updatedContent, currentSHA)
}

// CompactMemory explicitly rolls older dated/archivable entries from a managed memory
// file into archive/YYYY-MM.md, verifying the hard capacity limit BEFORE writing any archive
// or main file.
func (s *Service) CompactMemory(ctx context.Context, swarmID string, req CompactMemoryRequest) (MemoryCompactResult, error) {
	govMu := s.governanceLock(swarmID)
	govMu.Lock()
	defer govMu.Unlock()

	entry, err := s.store.GetSwarm(swarmID)
	if err != nil {
		return MemoryCompactResult{}, err
	}
	target, err := s.resolveMemoryTarget(entry, req.Scope, req.MemberRef, req.ActorMemberID, true)
	if err != nil {
		return MemoryCompactResult{}, err
	}
	unlockPath := teammemory.LockPath(target.absPath)
	defer unlockPath()
	if err := verifyNoSymlinkComponents(entry.ProjectDir, target.relPath); err != nil {
		return MemoryCompactResult{}, err
	}

	existing, currentSHA, origBytes, origLines, exists, err := readMemoryFile(target.absPath)
	if err != nil {
		return MemoryCompactResult{}, err
	}
	if !exists {
		return MemoryCompactResult{
			MemoryDocument: MemoryDocument{
				Scope:      target.scope,
				ScopeKey:   target.scopeKey,
				MemberSlug: target.memberSlug,
				Path:       target.relPath,
				Exists:     false,
				MaxBytes:   target.maxBytes,
				MaxLines:   target.maxLines,
			},
		}, nil
	}

	syncDigestIfNeeded := func() (int64, error) {
		nowMS := s.nowTime().UnixMilli()
		var recordedSHA string
		var updatedMS int64
		syncErr := s.store.WithInstance(entry.ID, func(db *InstanceDB) error {
			if md, mdErr := db.GetMemoryDigest(target.scopeKey); mdErr == nil {
				recordedSHA = md.SHA256
				updatedMS = md.UpdatedMS
			}
			if recordedSHA == currentSHA {
				return nil
			}
			updatedMS = nowMS
			_, uErr := db.UpsertMemoryDigest(MemoryDigest{
				ScopeKey:  target.scopeKey,
				Path:      target.relPath,
				SHA256:    currentSHA,
				Bytes:     origBytes,
				Lines:     origLines,
				UpdatedMS: nowMS,
			})
			return uErr
		})
		return updatedMS, syncErr
	}

	// If the file is already comfortably below the soft limit, only sync out-of-band
	// digest drift instead of destructively archiving active entries.
	if origBytes < target.softBytes && origLines < target.softLines {
		updatedMS, syncErr := syncDigestIfNeeded()
		if syncErr != nil {
			return MemoryCompactResult{}, syncErr
		}
		return MemoryCompactResult{
			MemoryDocument: MemoryDocument{
				Scope:      target.scope,
				ScopeKey:   target.scopeKey,
				MemberSlug: target.memberSlug,
				Path:       target.relPath,
				Content:    existing,
				SHA256:     currentSHA,
				Bytes:      origBytes,
				Lines:      origLines,
				Exists:     true,
				MaxBytes:   target.maxBytes,
				MaxLines:   target.maxLines,
				Compacted:  false,
				UpdatedMS:  updatedMS,
			},
		}, nil
	}

	// Pure-memory compaction planning + hard capacity check BEFORE touching archive files.
	targetBytes := target.maxBytes * memoryTargetRatioPercent / 100
	targetLines := target.maxLines * memoryTargetRatioPercent / 100
	compacted, archivedByMonth, archivedCount := compactMemoryContent(existing, targetBytes, targetLines, s.nowTime().Format("2006-01"), false)
	plannedBytes := int64(len(compacted))
	plannedLines := countMemoryLines(compacted)
	if plannedBytes > target.maxBytes || plannedLines > target.maxLines {
		return MemoryCompactResult{}, fmt.Errorf("%w: %s still exceeds capacity after compaction (%d/%d bytes, %d/%d lines); trim protected or oversized content manually",
			ErrMemoryCapacity, target.relPath, plannedBytes, target.maxBytes, plannedLines, target.maxLines)
	}

	if archivedCount == 0 {
		updatedMS, syncErr := syncDigestIfNeeded()
		if syncErr != nil {
			return MemoryCompactResult{}, syncErr
		}
		doc := MemoryDocument{
			Scope:      target.scope,
			ScopeKey:   target.scopeKey,
			MemberSlug: target.memberSlug,
			Path:       target.relPath,
			Content:    existing,
			SHA256:     currentSHA,
			Bytes:      origBytes,
			Lines:      origLines,
			Exists:     true,
			MaxBytes:   target.maxBytes,
			MaxLines:   target.maxLines,
			Compacted:  false,
			UpdatedMS:  updatedMS,
		}
		return MemoryCompactResult{MemoryDocument: doc}, nil
	}

	archivedTo, err := writeMemoryArchives(entry.ProjectDir, target.archiveRel, target.archiveDir, archivedByMonth)
	if err != nil {
		return MemoryCompactResult{}, err
	}
	doc, err := s.persistMemoryLocked(entry, target, existing, true, compacted, true, archivedTo)
	if err != nil {
		return MemoryCompactResult{}, err
	}
	freed := origBytes - doc.Bytes
	if freed < 0 {
		freed = 0
	}
	return MemoryCompactResult{
		MemoryDocument:  doc,
		ArchivedEntries: archivedCount,
		FreedBytes:      freed,
	}, nil
}

// CheckMemoryStatus inspects all managed memory files (team + active members),
// detecting out-of-band modifications (SHA mismatch against memory_digests) and capacity violations.
func (s *Service) CheckMemoryStatus(ctx context.Context, swarmID string) (MemoryStatusReport, error) {
	govMu := s.governanceLock(swarmID)
	govMu.Lock()
	defer govMu.Unlock()

	entry, err := s.store.GetSwarm(swarmID)
	if err != nil {
		return MemoryStatusReport{}, err
	}

	var members []Member
	digestMap := make(map[string]MemoryDigest)
	err = s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		var mErr error
		members, mErr = db.ListMembers(false)
		if mErr != nil {
			return mErr
		}
		digests, dErr := db.ListMemoryDigests()
		if dErr != nil {
			return dErr
		}
		for _, d := range digests {
			digestMap[d.ScopeKey] = d
		}
		return nil
	})
	if err != nil {
		return MemoryStatusReport{}, err
	}

	items := make([]MemoryScopeStatus, 0, 1+len(members))
	report := MemoryStatusReport{
		SwarmID:  entry.ID,
		TeamSlug: entry.Slug,
	}

	checkTarget := func(target resolvedMemoryTarget) error {
		unlockPath := teammemory.LockPath(target.absPath)
		defer unlockPath()
		if err := verifyNoSymlinkComponents(entry.ProjectDir, target.relPath); err != nil {
			return err
		}
		_, diskSHA, size, lines, exists, readErr := readMemoryFile(target.absPath)
		if readErr != nil {
			return readErr
		}
		md, hasDigest := digestMap[target.scopeKey]
		drifted := false
		if hasDigest {
			if !exists || diskSHA != md.SHA256 {
				drifted = true
			}
		}
		overSoft := exists && (size >= target.softBytes || lines >= target.softLines)
		overHard := exists && (size > target.maxBytes || lines > target.maxLines)
		overLimit := overHard

		if drifted {
			report.HasDrift = true
		}
		if overLimit {
			report.HasOverLimit = true
		}
		items = append(items, MemoryScopeStatus{
			Scope:          target.scope,
			ScopeKey:       target.scopeKey,
			MemberSlug:     target.memberSlug,
			Path:           target.relPath,
			Exists:         exists,
			Bytes:          size,
			Lines:          lines,
			LimitBytes:     target.maxBytes,
			LimitLines:     target.maxLines,
			MaxBytes:       target.maxBytes,
			MaxLines:       target.maxLines,
			DiskSHA256:     diskSHA,
			RecordedSHA256: md.SHA256,
			Drifted:        drifted,
			OverLimit:      overLimit,
			OverSoftLimit:  overSoft,
			OverHardLimit:  overHard,
			UpdatedMS:      md.UpdatedMS,
		})
		return nil
	}

	teamTarget, err := s.resolveMemoryTarget(entry, MemoryScopeTeam, "", "", false)
	if err != nil {
		return MemoryStatusReport{}, err
	}
	if err := checkTarget(teamTarget); err != nil {
		return MemoryStatusReport{}, err
	}

	for _, m := range members {
		if m.Slug == "" {
			continue
		}
		mTarget, err := s.resolveMemoryTarget(entry, MemoryScopeMember, m.ID, "", false)
		if err != nil {
			return MemoryStatusReport{}, err
		}
		if err := checkTarget(mTarget); err != nil {
			return MemoryStatusReport{}, err
		}
	}

	report.Items = items
	report.Scopes = items
	return report, nil
}

func (s *Service) writeMemoryLocked(entry SwarmEntry, target resolvedMemoryTarget, newContent, expectedSHA string) (MemoryDocument, error) {
	if err := verifyNoSymlinkComponents(entry.ProjectDir, target.relPath); err != nil {
		return MemoryDocument{}, err
	}
	existing, currentSHA, _, _, exists, err := readMemoryFile(target.absPath)
	if err != nil {
		return MemoryDocument{}, err
	}
	if expectedSHA != "" && expectedSHA != currentSHA {
		return MemoryDocument{}, fmt.Errorf("%w: memory %s changed concurrently (expected %s, actual %s)", ErrConflict, target.relPath, expectedSHA, currentSHA)
	}

	// Phase 1 (pure in-memory): plan compaction and enforce hard capacity BEFORE writing any archive.
	finalContent := newContent
	var plannedArchives map[string][]string
	compacted := false
	size := int64(len(finalContent))
	lines := countMemoryLines(finalContent)

	if size >= target.softBytes || lines >= target.softLines {
		targetBytes := target.maxBytes * memoryTargetRatioPercent / 100
		targetLines := target.maxLines * memoryTargetRatioPercent / 100
		cContent, archivedByMonth, archivedCount := compactMemoryContent(finalContent, targetBytes, targetLines, s.nowTime().Format("2006-01"), false)
		if archivedCount > 0 {
			finalContent = cContent
			plannedArchives = archivedByMonth
			compacted = true
			size = int64(len(finalContent))
			lines = countMemoryLines(finalContent)
		}
	}

	if size > target.maxBytes || lines > target.maxLines {
		return MemoryDocument{}, fmt.Errorf("%w: %s exceeds capacity (%d/%d bytes, %d/%d lines); compact or trim content first",
			ErrMemoryCapacity, target.relPath, size, target.maxBytes, lines, target.maxLines)
	}

	// Phase 2 (disk persistence): only write archives once capacity check has passed.
	archivedTo := ""
	if compacted && len(plannedArchives) > 0 {
		archPath, archErr := writeMemoryArchives(entry.ProjectDir, target.archiveRel, target.archiveDir, plannedArchives)
		if archErr != nil {
			return MemoryDocument{}, archErr
		}
		archivedTo = archPath
	}

	return s.persistMemoryLocked(entry, target, existing, exists, finalContent, compacted, archivedTo)
}

func (s *Service) persistMemoryLocked(
	entry SwarmEntry,
	target resolvedMemoryTarget,
	previousContent string,
	hadPrevious bool,
	newContent string,
	compacted bool,
	archivedTo string,
) (MemoryDocument, error) {
	if err := verifyNoSymlinkComponents(entry.ProjectDir, target.relPath); err != nil {
		return MemoryDocument{}, err
	}
	if hadPrevious {
		if err := s.rotateMemoryRollback(entry.ID, target.scopeKey, previousContent); err != nil {
			return MemoryDocument{}, err
		}
	}
	if err := atomicWriteFile(target.absPath, []byte(newContent), 0644); err != nil {
		return MemoryDocument{}, err
	}

	sum := sha256.Sum256([]byte(newContent))
	digest := hex.EncodeToString(sum[:])
	size := int64(len(newContent))
	lines := countMemoryLines(newContent)
	nowMS := s.nowTime().UnixMilli()

	err := s.store.WithInstance(entry.ID, func(db *InstanceDB) error {
		_, uErr := db.UpsertMemoryDigest(MemoryDigest{
			ScopeKey:  target.scopeKey,
			Path:      target.relPath,
			SHA256:    digest,
			Bytes:     size,
			Lines:     lines,
			UpdatedMS: nowMS,
		})
		return uErr
	})
	if err != nil {
		return MemoryDocument{}, err
	}

	return MemoryDocument{
		Scope:      target.scope,
		ScopeKey:   target.scopeKey,
		MemberSlug: target.memberSlug,
		Path:       target.relPath,
		Content:    newContent,
		SHA256:     digest,
		Bytes:      size,
		Lines:      lines,
		Exists:     true,
		MaxBytes:   target.maxBytes,
		MaxLines:   target.maxLines,
		Compacted:  compacted,
		ArchivedTo: archivedTo,
		UpdatedMS:  nowMS,
	}, nil
}

func (s *Service) rotateMemoryRollback(swarmID, scopeKey, previousContent string) error {
	swarmDir, err := s.store.SwarmDir(swarmID)
	if err != nil {
		return err
	}
	rbDir := filepath.Join(swarmDir, "memory-rollback")
	if err := os.MkdirAll(rbDir, 0700); err != nil {
		return fmt.Errorf("create memory rollback dir: %w", err)
	}
	safeKey := strings.ReplaceAll(scopeKey, ":", "_")
	for slot := memoryRollbackSlots; slot >= 2; slot-- {
		src := filepath.Join(rbDir, fmt.Sprintf("%s.prev.%d.md", safeKey, slot-1))
		dst := filepath.Join(rbDir, fmt.Sprintf("%s.prev.%d.md", safeKey, slot))
		if _, err := os.Stat(src); err == nil {
			_ = os.Rename(src, dst)
		}
	}
	slot1 := filepath.Join(rbDir, fmt.Sprintf("%s.prev.1.md", safeKey))
	return atomicWriteFile(slot1, []byte(previousContent), 0600)
}

func readMemoryFile(absPath string) (content, digest string, size int64, lines int, exists bool, err error) {
	data, err := os.ReadFile(absPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", "", 0, 0, false, nil
		}
		return "", "", 0, 0, false, err
	}
	sum := sha256.Sum256(data)
	content = string(data)
	return content, hex.EncodeToString(sum[:]), int64(len(data)), countMemoryLines(content), true, nil
}

func countMemoryLines(s string) int {
	if s == "" {
		return 0
	}
	trimmed := strings.TrimSuffix(s, "\n")
	if trimmed == "" {
		return 1
	}
	return strings.Count(trimmed, "\n") + 1
}

func atomicWriteFile(targetPath string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create parent dir %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".roami-mem-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp memory file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp memory file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp memory file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp memory file: %w", err)
	}
	_ = os.Chmod(tmpPath, perm)
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return fmt.Errorf("atomic rename memory file: %w", err)
	}
	cleanup = false
	return nil
}

func appendEntryToSection(content, sectionHeading, entry string) string {
	lines := strings.Split(strings.TrimRight(content, "\n"), "\n")
	entryLine := entry
	if !strings.HasPrefix(entryLine, "- ") && !strings.HasPrefix(entryLine, "* ") && !strings.HasPrefix(entryLine, "#") {
		entryLine = "- " + entryLine
	}

	sectionIdx := -1
	for i, line := range lines {
		if strings.TrimSpace(line) == sectionHeading {
			sectionIdx = i
			break
		}
	}
	if sectionIdx == -1 {
		if len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) != "" {
			lines = append(lines, "")
		}
		lines = append(lines, sectionHeading, entryLine)
		return strings.Join(lines, "\n") + "\n"
	}

	insertIdx := len(lines)
	for i := sectionIdx + 1; i < len(lines); i++ {
		if strings.HasPrefix(strings.TrimSpace(lines[i]), "## ") {
			insertIdx = i
			break
		}
	}
	for insertIdx > sectionIdx+1 && strings.TrimSpace(lines[insertIdx-1]) == "" {
		insertIdx--
	}

	out := make([]string, 0, len(lines)+1)
	out = append(out, lines[:insertIdx]...)
	out = append(out, entryLine)
	out = append(out, lines[insertIdx:]...)
	return strings.Join(out, "\n") + "\n"
}

func classifyMemorySection(heading string) (protected bool, priority int) {
	h := strings.TrimSpace(heading)
	// Chinese headings remain compatible; common English headings receive the same policy.
	lower := strings.ToLower(h)
	for _, kw := range []string{
		"现行口径", "现行规则", "长期保留",
		"职责", "关键产物", "产物铁律", "实测 CLI", "交付与放行", "经验自固化", "红线", "工作流程", "验收标准",
	} {
		if strings.Contains(h, kw) {
			return true, 99
		}
	}
	if strings.Contains(lower, "current") || strings.Contains(lower, "rules") {
		return true, 99
	}
	if strings.Contains(h, "当前交接上下文") || strings.Contains(h, "交接上下文") || strings.Contains(lower, "handoff") {
		return false, 0 // highest archive priority (rolling handoff context)
	}
	if strings.Contains(h, "实操避坑") || strings.Contains(h, "实操经验沉淀") || strings.Contains(h, "有效命令") || strings.Contains(lower, "pitfalls") || strings.Contains(lower, "lessons") {
		return false, 1
	}
	return false, 2
}

// compactMemoryContent protects "现行口径与约束" and static role-guide sections by default,
// prioritizes archiving "当前交接上下文" then "实操避坑/实操经验沉淀" entries chronologically,
// keeps indented continuation lines attached to their bullet, and prunes empty ### subheadings.
func compactMemoryContent(content string, targetBytes int64, targetLines int, fallbackMonth string, force bool) (string, map[string][]string, int) {
	lines := strings.Split(strings.TrimRight(content, "\n"), "\n")
	archivedByMonth := make(map[string][]string)

	type archCandidate struct {
		startIdx int
		endIdx   int // exclusive
		priority int
		isDated  bool
		dateKey  string // YYYY-MM-DD or YYYY-MM for chronological sort
		month    string // YYYY-MM
		block    string
	}

	var candidates []archCandidate
	currentHeadingMonth := ""
	currentProtected := false
	currentPriority := 2

	for i := 0; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "## ") {
			currentProtected, currentPriority = classifyMemorySection(trimmed)
			if m := memoryDatedHeadingRe.FindStringSubmatch(trimmed); len(m) == 2 {
				currentHeadingMonth = m[1]
			} else {
				currentHeadingMonth = ""
			}
			continue
		}
		if currentProtected {
			continue
		}

		isTopBullet := (strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* "))
		var isDated bool
		var dateKey, month string
		if m := memoryDatedEntryRe.FindStringSubmatch(trimmed); len(m) == 2 && isTopBullet {
			isDated = true
			dateKey = m[1]
			month = dateKey
			if len(month) > 7 {
				month = month[:7]
			}
		} else if isTopBullet {
			month = currentHeadingMonth
			if month == "" {
				month = fallbackMonth
			}
			dateKey = "9999-99-99"
		} else {
			continue
		}

		// Attach any indented continuation lines immediately following this bullet.
		end := i + 1
		for end < len(lines) {
			next := lines[end]
			if len(next) > 0 && (next[0] == ' ' || next[0] == '\t') {
				end++
				continue
			}
			break
		}
		candidates = append(candidates, archCandidate{
			startIdx: i,
			endIdx:   end,
			priority: currentPriority,
			isDated:  isDated,
			dateKey:  dateKey,
			month:    month,
			block:    strings.Join(lines[i:end], "\n"),
		})
		i = end - 1
	}

	if len(candidates) == 0 {
		return content, archivedByMonth, 0
	}

	// Sort by: section priority ASC -> dated before undated -> chronological date ASC -> line order ASC.
	sort.Slice(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.priority != b.priority {
			return a.priority < b.priority
		}
		if a.isDated != b.isDated {
			return a.isDated
		}
		if a.dateKey != b.dateKey {
			return a.dateKey < b.dateKey
		}
		return a.startIdx < b.startIdx
	})

	datedCount := 0
	for _, c := range candidates {
		if c.isDated {
			datedCount++
		}
	}

	removeIdx := make(map[int]bool)
	curBytes := int64(len(content))
	curLines := len(lines)
	archivedCount := 0

	minToArchive := 0
	if force && datedCount > 0 {
		minToArchive = (datedCount + 1) / 2
	}

	for _, c := range candidates {
		needMore := curBytes > targetBytes || curLines > targetLines || archivedCount < minToArchive
		if !needMore {
			break
		}
		span := c.endIdx - c.startIdx
		if curLines-span < 3 {
			break
		}
		for idx := c.startIdx; idx < c.endIdx; idx++ {
			removeIdx[idx] = true
		}
		archivedByMonth[c.month] = append(archivedByMonth[c.month], c.block)
		curBytes -= int64(len(c.block) + 1)
		curLines -= span
		archivedCount++
	}

	if archivedCount == 0 {
		return content, archivedByMonth, 0
	}

	kept := make([]string, 0, len(lines)-archivedCount)
	for i, line := range lines {
		if !removeIdx[i] {
			kept = append(kept, line)
		}
	}
	kept = pruneEmptySubheadings(kept)
	return strings.Join(kept, "\n") + "\n", archivedByMonth, archivedCount
}

// pruneEmptySubheadings removes level-3+ headings (### / ####) that have no remaining
// body content before the next heading or EOF, and collapses runs of blank lines.
func pruneEmptySubheadings(lines []string) []string {
	out := make([]string, 0, len(lines))
	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if strings.HasPrefix(trimmed, "### ") || strings.HasPrefix(trimmed, "#### ") {
			hasBody := false
			for j := i + 1; j < len(lines); j++ {
				t := strings.TrimSpace(lines[j])
				if t == "" {
					continue
				}
				if strings.HasPrefix(t, "#") {
					break
				}
				hasBody = true
				break
			}
			if !hasBody {
				continue
			}
		}
		if trimmed == "" && len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
			continue
		}
		out = append(out, lines[i])
	}
	for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
		out = out[:len(out)-1]
	}
	return out
}

func writeMemoryArchives(projectDir, archiveRel, archiveDir string, archivedByMonth map[string][]string) (string, error) {
	if len(archivedByMonth) == 0 {
		return "", nil
	}
	if err := verifyNoSymlinkComponents(projectDir, archiveRel); err != nil {
		return "", err
	}
	if err := os.MkdirAll(archiveDir, 0755); err != nil {
		return "", fmt.Errorf("create memory archive dir %s: %w", archiveDir, err)
	}

	months := make([]string, 0, len(archivedByMonth))
	for month := range archivedByMonth {
		if len(archivedByMonth[month]) > 0 {
			months = append(months, month)
		}
	}
	slices.Sort(months)

	var lastRel string
	for _, month := range months {
		entries := archivedByMonth[month]
		archRelFile := filepath.ToSlash(filepath.Join(archiveRel, month+".md"))
		if err := verifyNoSymlinkComponents(projectDir, archRelFile); err != nil {
			return "", err
		}
		archPath := filepath.Join(archiveDir, month+".md")
		existing, err := os.ReadFile(archPath)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("read existing memory archive %s: %w", archPath, err)
		}
		var b strings.Builder
		if len(existing) == 0 {
			fmt.Fprintf(&b, "# 归档记忆 (%s)\n\n", month)
		} else {
			b.Write(existing)
			if !strings.HasSuffix(string(existing), "\n") {
				b.WriteByte('\n')
			}
		}
		for _, e := range entries {
			b.WriteString(e)
			b.WriteByte('\n')
		}
		if err := atomicWriteFile(archPath, []byte(b.String()), 0644); err != nil {
			return "", err
		}
		if rel, err := filepath.Rel(projectDir, archPath); err == nil {
			lastRel = filepath.ToSlash(rel)
		} else {
			lastRel = filepath.ToSlash(archPath)
		}
	}
	return lastRel, nil
}

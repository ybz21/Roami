package swarm

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ybz21/Roami/internal/storage"
)

const defaultLegacyMessageLimit = 200

// LegacyMigrateOptions configures an idempotent, read-only migration from an older
// agent-runtime SQLite database (runtime.db) into an isolated Go-native swarm.db.
type LegacyMigrateOptions struct {
	LegacyDBPath  string
	LegacySwarmID string
	TargetSwarmID string
	ProjectDir    string
	ProjectID     string
	MessageLimit  int
}

// LegacyMigrateResult summarizes what was imported vs skipped during migration.
type LegacyMigrateResult struct {
	Swarm            SwarmEntry `json:"swarm"`
	AlreadyExisted   bool       `json:"alreadyExisted"`
	MembersImported  int        `json:"membersImported"`
	MembersSkipped   int        `json:"membersSkipped"`
	MessagesImported int        `json:"messagesImported"`
	MessagesSkipped  int        `json:"messagesSkipped"`
	TasksImported    int        `json:"tasksImported"`
	TasksSkipped     int        `json:"tasksSkipped"`
}

type legacySwarmRecord struct {
	id         string
	name       string
	projectID  string
	projectDir string
	paused     bool
	archived   bool
	createdMS  int64
	updatedMS  int64
}

type legacyWorkRecord struct {
	id            string
	memberID      string
	memberName    string
	title         string
	goal          string
	acceptance    string
	dispatchError string
	taskState     string
	createdMS     int64
	updatedMS     int64
}

// MigrateLegacySwarm opens LegacyDBPath read-only and idempotently imports the specified
// legacy Swarm's active non-legacy members (preserving original member_id and importing
// duty into mission), recent messages (default 200), and active work items into the
// target isolated swarm.db and swarm-catalog.db without modifying the legacy database.
func (s *Store) MigrateLegacySwarm(opts LegacyMigrateOptions) (LegacyMigrateResult, error) {
	opts.LegacyDBPath = strings.TrimSpace(opts.LegacyDBPath)
	opts.LegacySwarmID = strings.TrimSpace(opts.LegacySwarmID)
	opts.TargetSwarmID = strings.TrimSpace(opts.TargetSwarmID)
	opts.ProjectDir = strings.TrimSpace(opts.ProjectDir)
	opts.ProjectID = strings.TrimSpace(opts.ProjectID)

	if opts.LegacyDBPath == "" {
		return LegacyMigrateResult{}, fmt.Errorf("%w: legacyDbPath is required", ErrInvalid)
	}
	if opts.LegacySwarmID == "" {
		return LegacyMigrateResult{}, fmt.Errorf("%w: legacySwarmId is required", ErrInvalid)
	}
	if _, err := os.Stat(opts.LegacyDBPath); err != nil {
		return LegacyMigrateResult{}, fmt.Errorf("stat legacy db: %w", err)
	}

	targetSwarmID := opts.TargetSwarmID
	if targetSwarmID == "" {
		targetSwarmID = opts.LegacySwarmID
	}
	if err := ValidateSwarmID(targetSwarmID); err != nil {
		return LegacyMigrateResult{}, err
	}

	msgLimit := opts.MessageLimit
	if msgLimit <= 0 {
		msgLimit = defaultLegacyMessageLimit
	}

	legacyDB, err := storage.OpenReadOnly(opts.LegacyDBPath)
	if err != nil {
		return LegacyMigrateResult{}, fmt.Errorf("open legacy db read-only: %w", err)
	}
	defer legacyDB.Close()

	group, err := readLegacySwarmGroup(legacyDB, opts.LegacySwarmID)
	if err != nil {
		return LegacyMigrateResult{}, err
	}
	if opts.ProjectID != "" {
		group.projectID = opts.ProjectID
	}
	if opts.ProjectDir != "" {
		group.projectDir = opts.ProjectDir
	}
	if group.projectDir == "" || !filepath.IsAbs(group.projectDir) {
		return LegacyMigrateResult{}, fmt.Errorf("%w: could not resolve absolute projectDir for legacy swarm %q", ErrInvalid, opts.LegacySwarmID)
	}
	group.projectDir = filepath.Clean(group.projectDir)

	members, inactiveMemberIDs, err := readLegacyActiveMembers(legacyDB, opts.LegacySwarmID)
	if err != nil {
		return LegacyMigrateResult{}, err
	}
	memberIDByName := make(map[string]string, len(members))
	activeMemberIDs := make(map[string]bool, len(members))
	for _, m := range members {
		activeMemberIDs[m.ID] = true
		memberIDByName[strings.ToLower(m.Name)] = m.ID
	}

	messages, err := readLegacyRecentMessages(legacyDB, opts.LegacySwarmID, msgLimit, memberIDByName)
	if err != nil {
		return LegacyMigrateResult{}, err
	}

	workItems, err := readLegacyActiveWorkItems(legacyDB, opts.LegacySwarmID, inactiveMemberIDs)
	if err != nil {
		return LegacyMigrateResult{}, err
	}

	var result LegacyMigrateResult
	restoreArchived := false
	existing, err := s.GetSwarm(targetSwarmID)
	switch {
	case err == nil:
		result.Swarm = existing
		result.AlreadyExisted = true
		if existing.Archived {
			unarchived := false
			if _, err := s.UpdateSwarm(targetSwarmID, SwarmPatch{Archived: &unarchived}); err != nil {
				return LegacyMigrateResult{}, err
			}
			restoreArchived = true
		}
	case errors.Is(err, ErrNotFound):
		created, createErr := s.CreateSwarm(SwarmEntry{
			ID:         targetSwarmID,
			Name:       group.name,
			ProjectID:  group.projectID,
			ProjectDir: group.projectDir,
			Paused:     group.paused,
			Archived:   false,
			CreatedMS:  group.createdMS,
			UpdatedMS:  group.updatedMS,
		}, nil)
		if createErr != nil {
			return LegacyMigrateResult{}, createErr
		}
		result.Swarm = created
		restoreArchived = group.archived
	default:
		return LegacyMigrateResult{}, err
	}

	err = s.WithInstance(targetSwarmID, func(inst *InstanceDB) error {
		return inst.Tx(func(tx *sql.Tx) error {
			now := inst.nowMS()

			existingMemberIDs, existingMemberNames, err := loadExistingMemberKeysTx(tx)
			if err != nil {
				return err
			}
			for _, m := range members {
				if existingMemberIDs[m.ID] || existingMemberNames[strings.ToLower(m.Name)] {
					result.MembersSkipped++
					continue
				}
				inserted, err := insertMemberTx(tx, m, now)
				if err != nil {
					return err
				}
				existingMemberIDs[inserted.ID] = true
				existingMemberNames[strings.ToLower(inserted.Name)] = true
				result.MembersImported++
			}

			existingTaskIDs, err := loadExistingStringIDsTx(tx, `SELECT id FROM tasks`)
			if err != nil {
				return err
			}
			for _, w := range workItems {
				if existingTaskIDs[w.id] {
					result.TasksSkipped++
					continue
				}
				assignee := ""
				if w.memberID != "" && existingMemberIDs[w.memberID] {
					assignee = w.memberID
				} else if id, ok := memberIDByName[strings.ToLower(strings.TrimSpace(w.memberName))]; ok && existingMemberIDs[id] {
					assignee = id
				}
				status, needHuman := mapLegacyWorkStatus(w.taskState, w.dispatchError)
				title := strings.TrimSpace(w.title)
				if title == "" {
					title = strings.TrimSpace(w.memberName)
				}
				if title == "" {
					title = w.id
				}
				desc := strings.TrimSpace(w.goal)
				if acc := strings.TrimSpace(w.acceptance); acc != "" {
					if desc != "" {
						desc += "\n\nAcceptance:\n" + acc
					} else {
						desc = acc
					}
				}
				_, err := insertTaskTx(tx, Task{
					ID:               w.id,
					Title:            title,
					Description:      desc,
					AssigneeMemberID: assignee,
					Status:           status,
					NeedHuman:        needHuman,
					Version:          1,
					CreatedBy:        "legacy-migration",
					CreatedMS:        w.createdMS,
					UpdatedMS:        w.updatedMS,
				}, now)
				if err != nil {
					return err
				}
				existingTaskIDs[w.id] = true
				result.TasksImported++
			}

			existingMsgIDs, err := loadExistingInt64IDsTx(tx, `SELECT id FROM messages`)
			if err != nil {
				return err
			}
			for _, msg := range messages {
				if existingMsgIDs[msg.ID] {
					result.MessagesSkipped++
					continue
				}
				if _, err := insertMessageTx(tx, msg, now); err != nil {
					return err
				}
				existingMsgIDs[msg.ID] = true
				result.MessagesImported++
			}
			return nil
		})
	})
	if err != nil {
		return LegacyMigrateResult{}, err
	}
	if restoreArchived {
		archived := true
		updated, err := s.UpdateSwarm(targetSwarmID, SwarmPatch{Archived: &archived})
		if err != nil {
			return LegacyMigrateResult{}, err
		}
		result.Swarm = updated
	}
	return result, nil
}

func readLegacySwarmGroup(db *sql.DB, swarmID string) (legacySwarmRecord, error) {
	if !storage.HasTable(db, "swarm_groups") {
		return legacySwarmRecord{}, fmt.Errorf("%w: legacy table swarm_groups not found", ErrNotFound)
	}
	cols, err := storage.Columns(db, "swarm_groups")
	if err != nil {
		return legacySwarmRecord{}, err
	}

	scopeKindExpr := "''"
	scopeIDExpr := "''"
	if cols["scope_kind"] && cols["scope_id"] {
		scopeKindExpr = "COALESCE(scope_kind, '')"
		scopeIDExpr = "COALESCE(scope_id, '')"
	} else if cols["scope_project_id"] {
		scopeKindExpr = "CASE WHEN COALESCE(scope_project_id, '') != '' THEN 'project' ELSE '' END"
		scopeIDExpr = "COALESCE(scope_project_id, '')"
	}

	pausedExpr := "0"
	if cols["paused"] {
		pausedExpr = "COALESCE(paused, 0)"
	}
	archivedExpr := "0"
	if cols["archived"] {
		archivedExpr = "COALESCE(archived, 0)"
	}
	targetExpr := "'{}'"
	if cols["target_json"] {
		targetExpr = "COALESCE(target_json, '{}')"
	}

	query := fmt.Sprintf(
		`SELECT id, name, %s, %s, %s, %s, %s, created_ms, updated_ms
		 FROM swarm_groups WHERE id = ?`,
		targetExpr, scopeKindExpr, scopeIDExpr, pausedExpr, archivedExpr,
	)

	var rec legacySwarmRecord
	var targetJSON, scopeKind, scopeID string
	var paused, archived int
	err = db.QueryRow(query, swarmID).Scan(
		&rec.id, &rec.name, &targetJSON, &scopeKind, &scopeID,
		&paused, &archived, &rec.createdMS, &rec.updatedMS,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return legacySwarmRecord{}, fmt.Errorf("%w: legacy swarm %q", ErrNotFound, swarmID)
	}
	if err != nil {
		return legacySwarmRecord{}, err
	}
	rec.paused = paused != 0
	rec.archived = archived != 0

	if scopeKind == "project" && scopeID != "" {
		rec.projectID = scopeID
	}
	projID, projDir := extractLegacyTarget(targetJSON)
	if rec.projectID == "" {
		rec.projectID = projID
	}
	rec.projectDir = projDir
	return rec, nil
}

func extractLegacyTarget(raw string) (projectID, projectDir string) {
	if strings.TrimSpace(raw) == "" {
		return "", ""
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(raw), &obj); err != nil {
		return "", ""
	}
	for _, key := range []string{"projectId", "project_id"} {
		if v, ok := obj[key].(string); ok && strings.TrimSpace(v) != "" {
			projectID = strings.TrimSpace(v)
			break
		}
	}
	for _, key := range []string{"directory", "projectDir", "project_dir", "cwd", "workdir"} {
		if v, ok := obj[key].(string); ok && strings.TrimSpace(v) != "" {
			projectDir = strings.TrimSpace(v)
			break
		}
	}
	if projectDir == "" {
		if ws, ok := obj["workspace"].(map[string]any); ok {
			for _, key := range []string{"directory", "path", "root", "cwd"} {
				if v, ok := ws[key].(string); ok && strings.TrimSpace(v) != "" {
					projectDir = strings.TrimSpace(v)
					break
				}
			}
		}
	}
	return projectID, projectDir
}

func readLegacyActiveMembers(db *sql.DB, swarmID string) ([]Member, map[string]bool, error) {
	if !storage.HasTable(db, "swarm_members") {
		return nil, map[string]bool{}, nil
	}
	cols, err := storage.Columns(db, "swarm_members")
	if err != nil {
		return nil, nil, err
	}

	modelExpr := "''"
	if cols["model"] {
		modelExpr = "COALESCE(model, '')"
	}
	legacyExpr := "0"
	if cols["legacy"] {
		legacyExpr = "COALESCE(legacy, 0)"
	}
	retiredExpr := "NULL"
	if cols["retired_ms"] {
		retiredExpr = "retired_ms"
	}

	query := fmt.Sprintf(
		`SELECT id, name, executor, %s, COALESCE(duty, ''), created_ms, %s, %s
		 FROM swarm_members
		 WHERE swarm_id = ?
		 ORDER BY created_ms ASC, id ASC`,
		modelExpr, legacyExpr, retiredExpr,
	)

	rows, err := db.Query(query, swarmID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	active := []Member{}
	inactiveIDs := map[string]bool{}
	for rows.Next() {
		var id, name, executor, model, duty string
		var createdMS int64
		var isLegacy int
		var retiredMS sql.NullInt64
		if err := rows.Scan(&id, &name, &executor, &model, &duty, &createdMS, &isLegacy, &retiredMS); err != nil {
			return nil, nil, err
		}
		if isLegacy != 0 || retiredMS.Valid {
			inactiveIDs[id] = true
			continue
		}
		role := RoleMember
		if strings.EqualFold(strings.TrimSpace(name), "main") {
			role = RoleMain
		}
		if strings.TrimSpace(executor) == "" {
			executor = "native"
		}
		active = append(active, Member{
			ID:             id,
			Name:           strings.TrimSpace(name),
			Role:           role,
			Mission:        duty,
			MissionVersion: 1,
			Executor:       strings.TrimSpace(executor),
			Model:          strings.TrimSpace(model),
			CreatedMS:      createdMS,
			UpdatedMS:      createdMS,
		})
	}
	return active, inactiveIDs, rows.Err()
}

func readLegacyRecentMessages(db *sql.DB, swarmID string, limit int, memberIDByName map[string]string) ([]Message, error) {
	if !storage.HasTable(db, "swarm_posts") {
		return nil, nil
	}
	postCols, err := storage.Columns(db, "swarm_posts")
	if err != nil {
		return nil, err
	}
	hasRoutes := storage.HasTable(db, "swarm_post_routes")

	privateExpr := "''"
	if postCols["private_member_id"] {
		privateExpr = "COALESCE(p.private_member_id, '')"
	}

	var query string
	if hasRoutes {
		query = fmt.Sprintf(
			`SELECT p.id, p.author, p.text, p.created_ms, %s,
			        COALESCE(r.author_kind, ''), COALESCE(r.author_member_id, ''), COALESCE(r.recipient_member_id, '')
			 FROM swarm_posts p
			 LEFT JOIN swarm_post_routes r ON r.post_id = p.id
			 WHERE p.swarm_id = ?
			 ORDER BY p.id DESC
			 LIMIT ?`,
			privateExpr,
		)
	} else {
		query = fmt.Sprintf(
			`SELECT p.id, p.author, p.text, p.created_ms, %s, '', '', ''
			 FROM swarm_posts p
			 WHERE p.swarm_id = ?
			 ORDER BY p.id DESC
			 LIMIT ?`,
			privateExpr,
		)
	}

	rows, err := db.Query(query, swarmID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []Message{}
	for rows.Next() {
		var id, createdMS int64
		var author, body, privateMemberID, routeAuthorKind, routeAuthorMemberID, routeRecipientMemberID string
		if err := rows.Scan(&id, &author, &body, &createdMS, &privateMemberID, &routeAuthorKind, &routeAuthorMemberID, &routeRecipientMemberID); err != nil {
			return nil, err
		}
		if strings.TrimSpace(body) == "" {
			continue
		}

		recipient := strings.TrimSpace(routeRecipientMemberID)
		if recipient == "" {
			recipient = strings.TrimSpace(privateMemberID)
		}
		kind := MsgGroup
		if recipient != "" {
			kind = MsgDirect
		}

		authorName := strings.TrimSpace(author)
		if authorName == "" {
			authorName = "system"
		}
		authorKind := mapLegacyAuthorKind(routeAuthorKind, authorName)
		authorMemberID := strings.TrimSpace(routeAuthorMemberID)
		if authorMemberID == "" && authorKind == AuthorMember {
			authorMemberID = memberIDByName[strings.ToLower(authorName)]
		}

		out = append(out, Message{
			ID:                id,
			Kind:              kind,
			AuthorKind:        authorKind,
			AuthorMemberID:    authorMemberID,
			AuthorName:        authorName,
			RecipientMemberID: recipient,
			Body:              body,
			Mentions:          []string{},
			HopCount:          0,
			CreatedMS:         createdMS,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slices.Reverse(out)
	return out, nil
}

func mapLegacyAuthorKind(routeKind, authorName string) AuthorKind {
	switch strings.ToLower(strings.TrimSpace(routeKind)) {
	case "human":
		return AuthorHuman
	case "member", "main":
		return AuthorMember
	}
	switch strings.ToLower(strings.TrimSpace(authorName)) {
	case "human", "user":
		return AuthorHuman
	case "system":
		return AuthorSystem
	default:
		return AuthorMember
	}
}

func readLegacyActiveWorkItems(db *sql.DB, swarmID string, inactiveMemberIDs map[string]bool) ([]legacyWorkRecord, error) {
	if !storage.HasTable(db, "swarm_work_items") {
		return nil, nil
	}
	cols, err := storage.Columns(db, "swarm_work_items")
	if err != nil {
		return nil, err
	}
	hasMemberWork := storage.HasTable(db, "swarm_member_work")
	hasTasks := storage.HasTable(db, "tasks")

	dispatchErrExpr := "''"
	if cols["dispatch_error"] {
		dispatchErrExpr = "COALESCE(w.dispatch_error, '')"
	}
	goalExpr := "''"
	if cols["goal"] {
		goalExpr = "COALESCE(w.goal, '')"
	}
	accExpr := "''"
	if cols["acceptance"] {
		accExpr = "COALESCE(w.acceptance, '')"
	}

	memberJoin := ""
	memberIDExpr := "''"
	if hasMemberWork {
		memberJoin = "LEFT JOIN swarm_member_work mw ON mw.work_id = w.id"
		memberIDExpr = "COALESCE(mw.member_id, '')"
	}

	taskJoin := ""
	taskStateExpr := "''"
	createdExpr := "0"
	updatedExpr := "0"
	if hasTasks && cols["task_id"] {
		taskJoin = "LEFT JOIN tasks t ON t.id = w.task_id"
		taskStateExpr = "COALESCE(t.state, '')"
		createdExpr = "COALESCE(t.created_ms, 0)"
		updatedExpr = "COALESCE(t.updated_ms, 0)"
	}

	query := fmt.Sprintf(
		`SELECT w.id, %s, COALESCE(w.member_name, ''), COALESCE(w.title, ''), %s, %s, %s, %s, %s, %s
		 FROM swarm_work_items w
		 %s
		 %s
		 WHERE w.swarm_id = ?
		 ORDER BY w.rowid ASC`,
		memberIDExpr, goalExpr, accExpr, dispatchErrExpr, taskStateExpr, createdExpr, updatedExpr,
		memberJoin, taskJoin,
	)

	rows, err := db.Query(query, swarmID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []legacyWorkRecord{}
	for rows.Next() {
		var w legacyWorkRecord
		if err := rows.Scan(
			&w.id, &w.memberID, &w.memberName, &w.title, &w.goal, &w.acceptance,
			&w.dispatchError, &w.taskState, &w.createdMS, &w.updatedMS,
		); err != nil {
			return nil, err
		}
		if w.memberID != "" && inactiveMemberIDs[w.memberID] {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(w.taskState)) {
		case "succeeded", "cancelled":
			continue
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func mapLegacyWorkStatus(taskState, dispatchErr string) (TaskStatus, bool) {
	if strings.TrimSpace(dispatchErr) != "" {
		return TaskBlocked, false
	}
	switch strings.ToLower(strings.TrimSpace(taskState)) {
	case "running", "preparing", "verifying":
		return TaskDoing, false
	case "waiting_user":
		return TaskBlocked, true
	case "failed", "interrupted":
		return TaskBlocked, false
	default:
		return TaskTodo, false
	}
}

func loadExistingMemberKeysTx(tx *sql.Tx) (map[string]bool, map[string]bool, error) {
	rows, err := tx.Query(`SELECT id, name FROM members`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	ids := map[string]bool{}
	names := map[string]bool{}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, nil, err
		}
		ids[id] = true
		names[strings.ToLower(name)] = true
	}
	return ids, names, rows.Err()
}

func loadExistingStringIDsTx(tx *sql.Tx, query string) (map[string]bool, error) {
	rows, err := tx.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

func loadExistingInt64IDsTx(tx *sql.Tx, query string) (map[int64]bool, error) {
	rows, err := tx.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

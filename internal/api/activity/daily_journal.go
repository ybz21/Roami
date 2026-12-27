package activity

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	maxTodoTitleRunes = 500
	maxNoteRunes      = 10000
)

var (
	errInvalidDay   = errors.New("invalid day")
	errInvalidTitle = errors.New("invalid title")
	errTodoNotFound = errors.New("todo not found")
)

type DailyTodo struct {
	ID         string `json:"id"`
	Day        string `json:"day"`
	Title      string `json:"title"`
	Done       bool   `json:"done"`
	Dispatched bool   `json:"dispatched,omitempty"`
	CreatedAt  int64  `json:"createdAt"`
	DoneAt     int64  `json:"doneAt,omitempty"`
}

type DayJournalSummary struct {
	Total   int  `json:"total"`
	Done    int  `json:"done"`
	HasNote bool `json:"hasNote,omitempty"`
}

type TodoPatch struct {
	Title      *string `json:"title,omitempty"`
	Done       *bool   `json:"done,omitempty"`
	Dispatched *bool   `json:"dispatched,omitempty"`
	Day        *string `json:"day,omitempty"`
}

type journalData struct {
	Todos []DailyTodo       `json:"todos"`
	Notes map[string]string `json:"notes"`
}

// DailyJournalStore persists per-day todos and notes in a single JSON file.
type DailyJournalStore struct {
	mu   sync.Mutex
	file string
	data journalData
}

func NewDailyJournalStore(dataDir string) *DailyJournalStore {
	s := &DailyJournalStore{
		file: filepath.Join(dataDir, "daily-journal.json"),
		data: journalData{Todos: []DailyTodo{}, Notes: map[string]string{}},
	}
	_ = os.MkdirAll(dataDir, 0o755)
	b, err := os.ReadFile(s.file)
	if err != nil {
		return s
	}
	var loaded journalData
	if err := json.Unmarshal(b, &loaded); err == nil {
		if loaded.Todos != nil {
			s.data.Todos = loaded.Todos
		}
		if loaded.Notes != nil {
			s.data.Notes = loaded.Notes
		}
	}
	return s
}

func validDayKey(day string) bool {
	if len(day) != 10 {
		return false
	}
	t, err := time.Parse("2006-01-02", day)
	return err == nil && t.Format("2006-01-02") == day
}

func newTodoID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "todo-" + hex.EncodeToString(b[:])
}

func (s *DailyJournalStore) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(s.file), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.file + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.file)
}

func (s *DailyJournalStore) Summary() map[string]DayJournalSummary {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]DayJournalSummary{}
	for _, t := range s.data.Todos {
		entry := out[t.Day]
		entry.Total++
		if t.Done {
			entry.Done++
		}
		out[t.Day] = entry
	}
	for day, note := range s.data.Notes {
		if strings.TrimSpace(note) == "" {
			continue
		}
		entry := out[day]
		entry.HasNote = true
		out[day] = entry
	}
	return out
}

func (s *DailyJournalStore) Day(day string) ([]DailyTodo, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	todos := []DailyTodo{}
	for _, t := range s.data.Todos {
		if t.Day == day {
			todos = append(todos, t)
		}
	}
	return todos, s.data.Notes[day]
}

func (s *DailyJournalStore) CreateTodo(day, title string) (DailyTodo, error) {
	if !validDayKey(day) {
		return DailyTodo{}, errInvalidDay
	}
	title = strings.TrimSpace(title)
	if title == "" || len([]rune(title)) > maxTodoTitleRunes {
		return DailyTodo{}, errInvalidTitle
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	todo := DailyTodo{
		ID:        newTodoID(),
		Day:       day,
		Title:     title,
		CreatedAt: time.Now().Unix(),
	}
	s.data.Todos = append([]DailyTodo{todo}, s.data.Todos...)
	if err := s.saveLocked(); err != nil {
		return DailyTodo{}, err
	}
	return todo, nil
}

func (s *DailyJournalStore) UpdateTodo(id string, patch TodoPatch) (DailyTodo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.data.Todos {
		if s.data.Todos[i].ID != id {
			continue
		}
		next := s.data.Todos[i]
		if patch.Title != nil {
			title := strings.TrimSpace(*patch.Title)
			if title == "" || len([]rune(title)) > maxTodoTitleRunes {
				return DailyTodo{}, errInvalidTitle
			}
			next.Title = title
		}
		if patch.Day != nil {
			if !validDayKey(*patch.Day) {
				return DailyTodo{}, errInvalidDay
			}
			next.Day = *patch.Day
		}
		if patch.Done != nil {
			next.Done = *patch.Done
			if next.Done {
				next.DoneAt = time.Now().Unix()
			} else {
				next.DoneAt = 0
			}
		}
		if patch.Dispatched != nil {
			next.Dispatched = *patch.Dispatched
		}
		s.data.Todos[i] = next
		if err := s.saveLocked(); err != nil {
			return DailyTodo{}, err
		}
		return next, nil
	}
	return DailyTodo{}, errTodoNotFound
}

func (s *DailyJournalStore) DeleteTodo(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.data.Todos {
		if s.data.Todos[i].ID != id {
			continue
		}
		s.data.Todos = append(s.data.Todos[:i], s.data.Todos[i+1:]...)
		return s.saveLocked()
	}
	return errTodoNotFound
}

func (s *DailyJournalStore) SetNote(day, content string) error {
	if !validDayKey(day) {
		return errInvalidDay
	}
	if len([]rune(content)) > maxNoteRunes {
		content = string([]rune(content)[:maxNoteRunes])
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(content) == "" {
		delete(s.data.Notes, day)
	} else {
		s.data.Notes[day] = content
	}
	return s.saveLocked()
}

func (a *Handler) DailyJournal(c *gin.Context) {
	if a.Journal == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "JOURNAL_UNAVAILABLE"}})
		return
	}
	day := strings.TrimSpace(c.Query("date"))
	if day != "" && !validDayKey(day) {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_DATE"}})
		return
	}
	resp := gin.H{"summary": a.Journal.Summary()}
	if day != "" {
		todos, note := a.Journal.Day(day)
		resp["day"] = day
		resp["todos"] = todos
		resp["note"] = note
	}
	c.JSON(http.StatusOK, gin.H{"data": resp})
}

func (a *Handler) CreateTodo(c *gin.Context) {
	if a.Journal == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "JOURNAL_UNAVAILABLE"}})
		return
	}
	var req struct {
		Day   string `json:"day"`
		Title string `json:"title"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST"}})
		return
	}
	todo, err := a.Journal.CreateTodo(req.Day, req.Title)
	if errors.Is(err, errInvalidDay) {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_DATE"}})
		return
	}
	if errors.Is(err, errInvalidTitle) {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_TITLE"}})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "SAVE_FAILED"}})
		return
	}
	c.JSON(http.StatusCreated, gin.H{"data": todo})
}

func (a *Handler) UpdateTodo(c *gin.Context) {
	if a.Journal == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "JOURNAL_UNAVAILABLE"}})
		return
	}
	var patch TodoPatch
	if err := c.ShouldBindJSON(&patch); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST"}})
		return
	}
	todo, err := a.Journal.UpdateTodo(c.Param("id"), patch)
	if errors.Is(err, errTodoNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "NOT_FOUND"}})
		return
	}
	if errors.Is(err, errInvalidDay) {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_DATE"}})
		return
	}
	if errors.Is(err, errInvalidTitle) {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_TITLE"}})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "SAVE_FAILED"}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": todo})
}

func (a *Handler) DeleteTodo(c *gin.Context) {
	if a.Journal == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "JOURNAL_UNAVAILABLE"}})
		return
	}
	err := a.Journal.DeleteTodo(c.Param("id"))
	if errors.Is(err, errTodoNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "NOT_FOUND"}})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "SAVE_FAILED"}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"deleted": true}})
}

func (a *Handler) SetDailyNote(c *gin.Context) {
	if a.Journal == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "JOURNAL_UNAVAILABLE"}})
		return
	}
	day := c.Param("date")
	var req struct {
		Content string `json:"content"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST"}})
		return
	}
	err := a.Journal.SetNote(day, req.Content)
	if errors.Is(err, errInvalidDay) {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_DATE"}})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "SAVE_FAILED"}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"day": day, "content": req.Content}})
}

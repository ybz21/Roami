package activity

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestDailyJournalCRUDAndPersistence(t *testing.T) {
	gin.SetMode(gin.TestMode)
	dir := t.TempDir()
	h := &Handler{Journal: NewDailyJournalStore(dir)}

	// Create todo
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/activity/todos", bytes.NewBufferString(`{"day":"2026-12-26","title":"Ship home calendar"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	h.CreateTodo(c)
	if w.Code != http.StatusCreated {
		t.Fatalf("create status: %d %s", w.Code, w.Body.String())
	}
	var created struct {
		Data DailyTodo `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Data.ID == "" || created.Data.Title != "Ship home calendar" || created.Data.Done {
		t.Fatalf("unexpected created todo: %+v", created.Data)
	}

	// Update todo (toggle done + dispatched)
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Params = gin.Params{{Key: "id", Value: created.Data.ID}}
	c.Request = httptest.NewRequest(http.MethodPatch, "/activity/todos/"+created.Data.ID, bytes.NewBufferString(`{"done":true,"dispatched":true}`))
	c.Request.Header.Set("Content-Type", "application/json")
	h.UpdateTodo(c)
	if w.Code != http.StatusOK {
		t.Fatalf("update status: %d %s", w.Code, w.Body.String())
	}

	// Save daily note
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Params = gin.Params{{Key: "date", Value: "2026-12-26"}}
	c.Request = httptest.NewRequest(http.MethodPut, "/activity/notes/2026-12-26", bytes.NewBufferString(`{"content":"Finished calendar backend"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	h.SetDailyNote(c)
	if w.Code != http.StatusOK {
		t.Fatalf("note status: %d %s", w.Code, w.Body.String())
	}

	// Reload store from disk to verify persistence
	reloaded := &Handler{Journal: NewDailyJournalStore(dir)}
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/activity/journal?date=2026-12-26", nil)
	reloaded.DailyJournal(c)
	if w.Code != http.StatusOK {
		t.Fatalf("journal get status: %d %s", w.Code, w.Body.String())
	}
	var snap struct {
		Data struct {
			Summary map[string]DayJournalSummary `json:"summary"`
			Todos   []DailyTodo                  `json:"todos"`
			Note    string                       `json:"note"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	if len(snap.Data.Todos) != 1 || !snap.Data.Todos[0].Done || !snap.Data.Todos[0].Dispatched {
		t.Fatalf("unexpected reloaded todos: %+v", snap.Data.Todos)
	}
	if snap.Data.Note != "Finished calendar backend" {
		t.Fatalf("unexpected note: %q", snap.Data.Note)
	}
	sum := snap.Data.Summary["2026-12-26"]
	if sum.Total != 1 || sum.Done != 1 || !sum.HasNote {
		t.Fatalf("unexpected summary: %+v", sum)
	}

	// Delete todo
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Params = gin.Params{{Key: "id", Value: created.Data.ID}}
	c.Request = httptest.NewRequest(http.MethodDelete, "/activity/todos/"+created.Data.ID, nil)
	reloaded.DeleteTodo(c)
	if w.Code != http.StatusOK {
		t.Fatalf("delete status: %d %s", w.Code, w.Body.String())
	}
}

func TestDailyJournalValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &Handler{Journal: NewDailyJournalStore(t.TempDir())}

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/activity/todos", bytes.NewBufferString(`{"day":"2026-99-99","title":"Bad date"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	h.CreateTodo(c)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for bad date, got %d", w.Code)
	}

	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/activity/todos", bytes.NewBufferString(`{"day":"2026-12-26","title":"   "}`))
	c.Request.Header.Set("Content-Type", "application/json")
	h.CreateTodo(c)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty title, got %d", w.Code)
	}
}

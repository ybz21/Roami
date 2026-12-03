package sessions

import (
	"bytes"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/api/activity"
	"github.com/ybz21/Roami/internal/api/internal/apitest"
)

func TestAIFootprintsCountSuccessfulSubmissions(t *testing.T) {
	for _, tc := range []struct {
		name, body, kind string
		want, status     int
		submitErr        error
	}{
		{"dialogue", `{"sess":"2026-0101-0000-tabc","msg":"hello","activity":"dialogue"}`, "dialogue", 1, 200, nil},
		{"task", `{"sess":"2026-0101-0000-tabc","msg":"launch","activity":"task"}`, "task", 1, 200, nil},
		{"shell", `{"sess":"2026-0101-0000-tabc","msg":"ls"}`, "", 0, 200, nil},
		{"paste failed", `{"sess":"2026-0101-0000-tabc","msg":"hello","activity":"dialogue"}`, "", 0, 500, errors.New("paste failed")},
		{"enter failed", `{"sess":"2026-0101-0000-tabc","msg":"hello","activity":"dialogue"}`, "", 0, 500, errors.New("enter failed")},
		{"invalid kind", `{"sess":"2026-0101-0000-tabc","msg":"hello","activity":"invalid"}`, "", 0, 400, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			terminal := &inputSessionBackend{name: "2026-0101-0000-tabc", submitErr: tc.submitErr}
			store := activity.NewAIFootprintStore(dir)
			a := &Handler{NativeBackend: terminal, Footprints: store}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest("POST", "/tasks/_/send", bytes.NewBufferString(tc.body))
			a.Send(c)
			events, failed := store.Snapshot()
			if recorder.Code != tc.status || failed || len(events) != tc.want {
				t.Fatalf("status=%d events=%+v failed=%v", recorder.Code, events, failed)
			}
			if len(events) > 0 && ((tc.kind == "dialogue" && events[0].Dialogues != 1) || (tc.kind == "task" && events[0].Tasks != 1)) {
				t.Fatalf("wrong kind: %+v", events[0])
			}
		})
	}
}

func TestAIFootprintsCountEachSpawnedAITask(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "ttmux")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	store := activity.NewAIFootprintStore(dir)
	a := &Handler{CLI: apitest.Command{Bin: bin}, Footprints: store}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("POST", "/tasks", bytes.NewBufferString(`{"group":"test","type":"agent","tasks":[{"name":"a","task":"one"},{"name":"b","task":"two"}]}`))
	a.Spawn(c)
	events, failed := store.Snapshot()
	if recorder.Code != 200 || failed || len(events) != 1 || events[0].Tasks != 2 {
		t.Fatalf("status=%d events=%+v", recorder.Code, events)
	}
}

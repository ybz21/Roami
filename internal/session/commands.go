package session

import (
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/ybz21/Roami/internal/session/store"
	"github.com/ybz21/Roami/internal/terminal/ui"
)

// List renders the human-readable session table, hiding excluded sessions.
func List(meta *sessmeta.Store, exclude map[string]bool, w io.Writer) error {
	return WriteSessionList(Collect(meta, exclude), false, w)
}

func WriteSessionList(sessions []Session, asJSON bool, w io.Writer) error {
	if asJSON {
		return json.NewEncoder(w).Encode(sessions)
	}
	p := ui.P()
	fmt.Fprintln(w)
	live, dormant := 0, 0
	for _, s := range sessions {
		ts := s.Created
		created, _ := strconv.ParseInt(s.Created, 10, 64)
		if created > 0 {
			ts = time.Unix(created, 0).Format("01-02 15:04")
		}
		label := ui.Bold(s.Label)
		if s.ID != "" && s.ID != s.Label {
			label += p.Dim + "(" + s.ID + ")" + p.Reset
		}
		if s.State == "dormant" {
			hint := "休眠 · attach 即恢复"
			if s.Resumable {
				hint = "休眠 · 可接回对话"
			}
			fmt.Fprintf(w, "   %s %s  %s%s  [%s]%s\n", ui.IconSessionDormant, label, p.Dim, ts, hint, p.Reset)
			dormant++
			continue
		}
		att := ui.Dim("[空闲]")
		if s.State == "exited" {
			att = ui.Dim("[已退出]")
		} else if s.State == "unknown" {
			att = ui.Dim("[未知]")
		} else if s.Attached > 0 {
			att = p.Green + "[已连接]" + p.Reset
		}
		tag := ""
		if s.Backend == "native" {
			tag = "  " + ui.Dim("[native]")
		}
		fmt.Fprintf(w, "   %s %s  %s%d 个窗口  %s%s  %s%s\n",
			ui.IconSession, label, p.Dim, s.Windows, ts, p.Reset, att, tag)
		live++
	}
	if live == 0 && dormant == 0 {
		ui.Info(w, "没有活跃会话")
		return nil
	}
	fmt.Fprintln(w)
	if dormant > 0 {
		fmt.Fprintf(w, "   %s共 %d 个会话 · %d 个休眠（attach 即恢复）%s\n\n", p.Dim, live, dormant, p.Reset)
	} else {
		fmt.Fprintf(w, "   %s共 %d 个会话%s\n\n", p.Dim, live, p.Reset)
	}
	return nil
}

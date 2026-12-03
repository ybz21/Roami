package conversations

import (
	"strconv"
	"strings"
)

type Pane struct {
	Session, Identity, ID, Dir string
	PID                        int
	Activity, ConfirmedAt      int64
	Width, Height              int
	Active                     bool
	Agent                      AgentProcess
}

func ParseSessionPanes(out string) []Pane {
	var panes []Pane
	for _, line := range strings.Split(out, "\n") {
		parts := strings.SplitN(line, "\t", 9)
		if len(parts) != 9 {
			continue
		}
		pid, _ := strconv.Atoi(parts[3])
		activity, _ := strconv.ParseInt(parts[4], 10, 64)
		width, _ := strconv.Atoi(parts[6])
		height, _ := strconv.Atoi(parts[7])
		panes = append(panes, Pane{
			Session: parts[0], Identity: parts[1], ID: parts[2], PID: pid,
			Activity: activity, Active: parts[5] == "1", Width: width, Height: height, Dir: parts[8],
		})
	}
	return panes
}

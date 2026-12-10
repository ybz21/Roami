package conversations

import (
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

// ClaudeTranscriptFromRoot reads an isolated SDK Claude session JSONL directly from projectsRoot
// using its explicit providerSessionID (works for both live and hibernated sessions, never touching host ~/.claude).
func (a *Handler) ClaudeTranscriptFromRoot(c *gin.Context, projectsRoot, workdir, providerSessionID string) {
	if strings.TrimSpace(projectsRoot) == "" {
		c.JSON(http.StatusOK, gin.H{"data": gin.H{"messages": []cMsg{}, "nextOffset": 0, "file": ""}})
		return
	}
	hint := c.Query("file")
	if hint != "" && !transcriptFileWithin(projectsRoot, hint) {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_FILE"}})
		return
	}

	var file string
	pdir := filepath.Join(projectsRoot, encodeProject(workdir))
	if pid := strings.TrimSpace(providerSessionID); pid != "" {
		candidate := filepath.Join(pdir, pid+".jsonl")
		if _, err := os.Stat(candidate); err == nil {
			file = candidate
		} else {
			file = findTranscript(projectsRoot, pdir, pid)
		}
	}
	if file == "" {
		if st, err := os.Stat(pdir); err == nil && st.IsDir() {
			file = newestJSONL(pdir)
		}
	}
	if file == "" {
		c.JSON(http.StatusOK, gin.H{"data": gin.H{"messages": []cMsg{}, "nextOffset": 0, "file": ""}})
		return
	}
	relative, err := filepath.Rel(projectsRoot, file)
	if err != nil || !transcriptFileWithin(projectsRoot, file) {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_FILE"}})
		return
	}

	offset, _ := strconv.ParseInt(c.Query("offset"), 10, 64)
	before, _ := strconv.ParseInt(c.Query("before"), 10, 64)
	if hint != "" && filepath.Clean(hint) != file {
		offset, before = 0, 0
	}
	if before > 0 {
		offset = 0
	}
	if offset > 0 && c.Query("boff") != "1" {
		offset = 0
	}

	root, err := os.OpenRoot(projectsRoot)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"data": gin.H{"messages": []cMsg{}, "nextOffset": 0, "file": file}})
		return
	}
	defer root.Close()
	f, err := root.Open(relative)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"data": gin.H{"messages": []cMsg{}, "nextOffset": 0, "file": file}})
		return
	}
	defer f.Close()

	tail := tailLimit(c, int(offset))
	st := cStatus{}
	var lines []transcriptLine
	var size int64
	var more bool
	if before > 0 {
		lines, size, more, err = readTailBefore(f, tail*tailLineFactor, before)
	} else if offset > 0 {
		if fi, e := f.Stat(); e == nil {
			size = fi.Size()
		}
		if size < offset {
			offset = 0
			tail = tailLimit(c, 0)
			lines, size, more, err = readTail(f, tail*tailLineFactor)
		} else {
			lines, err = readFrom(f, offset, size)
		}
	} else {
		lines, size, more, err = readTail(f, tail*tailLineFactor)
	}
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"data": gin.H{"messages": []cMsg{}, "nextOffset": offset, "file": file}})
		return
	}
	win := newTranscriptWindow(tail)
	for _, ln := range lines {
		text := string(ln.Text)
		st = scanStatus(text, st)
		if m := parseLine(text); m != nil {
			m.at = ln.At
			if m.ID == "" {
				m.ID = strconv.FormatInt(ln.At, 10)
			}
			win.add(*m)
		}
	}
	if more {
		win.dropped = true
	}
	n := lastComplete(lines, offset)
	msgs, truncated := win.out()
	c.JSON(http.StatusOK, gin.H{"data": gin.H{
		"messages":   msgs,
		"nextOffset": n,
		"file":       file,
		"status":     st,
		"truncated":  truncated,
		"before":     transcriptBefore(msgs, lines),
	}})
}

package conversations

import "encoding/json"

func parsePiActivityLine(text string) *cMsg {
	var entry piEntry
	if json.Unmarshal([]byte(text), &entry) != nil || entry.Type != "message" {
		return nil
	}
	message, _ := parsePiMessage(entry)
	if message.Role != "user" && message.Role != "assistant" {
		return nil
	}
	return &message
}

func piActivityTranscriptFile(p AgentProcess) string {
	if p.Dir == "" {
		return ""
	}
	return pickPiTranscript(piSessionsRoot(), p.Dir, processArgv(p.Pid), processStart(p.Pid))
}

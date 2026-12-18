package projects

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/okr"
)

var okrSwarmID = regexp.MustCompile(`^sw-(?:[a-f0-9]{32}|[a-z0-9]{8})$`)

// A role references an existing runtime member; it never creates or rehomes an instance.
func (a *OKRHandler) validateOKRTeamBinding(ctx context.Context, projectID, conversationID string, config *okr.Config) error {
	if config.Swarm == "" {
		return nil
	}
	if a.CLI == nil {
		return okr.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if !okrSwarmID.MatchString(config.Swarm) {
		if strings.HasPrefix(config.Swarm, "sw-") {
			return okr.ErrInvalid
		}
		id, err := a.resolveLegacyOKRSwarm(ctx, projectID, config.Swarm, conversationID)
		if err != nil {
			return err
		}
		config.Swarm = id
	}
	out, err := a.CLI.RunCtx(ctx, "swarm", "status", config.Swarm, "--json")
	if err != nil {
		if strings.Contains(out, "SWARM_NOT_FOUND") || strings.Contains(err.Error(), "SWARM_NOT_FOUND") {
			return okr.ErrInvalid
		}
		return err
	}
	var response struct {
		Data *struct {
			Swarm *struct {
				ID        string `json:"id"`
				ProjectID string `json:"projectId"`
				Archived  bool   `json:"archived"`
			} `json:"swarm"`
			ID                 string `json:"id"`
			Archived           bool   `json:"archived"`
			MemberProtocol     int    `json:"memberProtocol"`
			MainConversationID string `json:"mainConversationId"`
			Target             struct {
				Kind      string `json:"kind"`
				ProjectID string `json:"projectId"`
			} `json:"target"`
			Members []struct {
				ID       string `json:"id"`
				SwarmID  string `json:"swarm_id"`
				Executor string `json:"executor"`
			} `json:"members"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &response); err != nil {
		return err
	}
	data := response.Data
	if data == nil {
		return okr.ErrInvalid
	}
	// Swarm v2 nests metadata under data.swarm and allows members/executors to change freely.
	if data.Swarm != nil {
		if data.Swarm.ID != config.Swarm || data.Swarm.Archived || data.Swarm.ProjectID != projectID {
			return okr.ErrInvalid
		}
		return nil
	}
	if data.ID != config.Swarm || data.Archived || data.Target.Kind != "project" || data.Target.ProjectID != projectID {
		return okr.ErrInvalid
	}
	if conversationID != "" && conversationID != data.MainConversationID {
		return okr.ErrInvalid
	}
	if config.Team == nil {
		return nil
	}
	for _, role := range config.Team.Roles {
		if role.MemberID == nil || *role.MemberID == "" {
			continue
		}
		if data.MemberProtocol != 1 {
			return okr.ErrInvalid
		}
		matches := 0
		for _, member := range data.Members {
			if member.ID != *role.MemberID {
				continue
			}
			if member.SwarmID != data.ID || member.Executor != role.Executor {
				return okr.ErrInvalid
			}
			matches++
		}
		if matches != 1 {
			return okr.ErrInvalid
		}
	}
	return nil
}

// Older clients can submit a name. Confirm the resolved ID with a separate lookup.
func (a *OKRHandler) resolveLegacyOKRSwarm(ctx context.Context, projectID, key, conversationID string) (string, error) {
	out, err := a.CLI.RunCtx(ctx, "swarm", "ls", "--json")
	if err != nil {
		return "", err
	}
	var response struct {
		Data []struct {
			ID                 string `json:"id"`
			Name               string `json:"name"`
			Archived           bool   `json:"archived"`
			MainConversationID string `json:"mainConversationId"`
			Target             struct {
				Kind      string `json:"kind"`
				ProjectID string `json:"projectId"`
			} `json:"target"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &response); err != nil {
		return "", err
	}
	resolved := ""
	ambiguous := false
	for _, s := range response.Data {
		eligible := s.Target.Kind == "project" && s.Target.ProjectID == projectID && !s.Archived
		eligible = eligible && (conversationID == "" || s.MainConversationID == conversationID)
		if eligible && key == s.Name && okrSwarmID.MatchString(s.ID) {
			ambiguous = ambiguous || resolved != ""
			resolved = s.ID
		}
	}
	if resolved != "" && !ambiguous {
		return resolved, nil
	}
	return "", okr.ErrInvalid
}

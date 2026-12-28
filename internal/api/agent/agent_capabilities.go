package agent

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/server/config"
	"github.com/ybz21/Roami/prompts"
)

const agentCapabilitiesFile = "agent-capabilities.md"

var agentCapabilitiesMu sync.Mutex

func agentCapabilitiesPath() string {
	return filepath.Join(config.Home(), agentCapabilitiesFile)
}

func ReadCapabilities() (string, error) {
	agentCapabilitiesMu.Lock()
	defer agentCapabilitiesMu.Unlock()
	path := agentCapabilitiesPath()
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return "", err
		}
		data, err = prompts.Files.ReadFile(agentCapabilitiesFile)
		if err != nil {
			return "", err
		}
		f, createErr := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(createErr, os.ErrExist) {
			data, err = os.ReadFile(path)
		} else if createErr != nil {
			return "", createErr
		} else {
			_, err = f.Write(data)
			if closeErr := f.Close(); err == nil {
				err = closeErr
			}
		}
	}
	if err == nil && isShippedAgentCapabilities(data) {
		data, err = prompts.Files.ReadFile(agentCapabilitiesFile)
		if err == nil {
			err = replaceAgentCapabilities(path, data)
		}
	}
	return string(data), err
}

// Match shipped defaults exactly so upgrades never overwrite an edited guide.
func isShippedAgentCapabilities(data []byte) bool {
	content := strings.TrimSpace(strings.ReplaceAll(string(data), "\r\n", "\n"))
	switch fmt.Sprintf("%x", sha256.Sum256([]byte(content))) {
	case "7f9f63b412b44843ec3240351815ca8cd56c273786a8e6060f57a89ea6425251", // Fork-first session policy
		"0d50a9e28f927ed484a75c9fe898ec72d47823574f2f71b1f4f8d92f9ee66786", // #317
		"8774efb02f7ffef268c3cfa6cdd51a5b2eb8af9be5969ee529302e6095894dda", // #328
		"a7b402f283e8182fedbd330dd5ca775ad9d210985a148f364cdbbc3e19af6aec", // #399
		"731ca3553ff6cfedc7f5560ae54351c362a388a7d4913adfeda1478b03dea849", // #403
		"b6ca3cf275e11f89c1b0a062dbb998bf5352fc6c0f73f6942b30c8bbd84cc70d", // Main collaboration protocol
		"321c6e5618f393dad5e9c177ffbbb629020b0cbf5ff96c5e337f075cdf2d4974", // Top-level swarm CLI
		"24488ffb7a7ab4b31419ea1184ad4b900c70d3975433ce2b680116e2225ac486", // Detailed command guide
		"d72215d48670c826d6581b8ef7319804f6f4982125ccf0896a10cf080e42eb85", // Pre-native-only terminal wording
		"e2a568a10484a0496c57740cc45da266857bc045c02cd24683d5f42986f8588a", // roami-session skill guide (native-only)
		"6e8a251ba545f79c07ef018b3828a94bc35f1c3968c7b2b2f33bc516abf20f93", // roami skill guide (pre-orchestration keystone)
		"9fdb21172747691b9095c16f1c171920b6e8f057db6b78959bbbab8757ec35da", // orchestration keystone (pre-connector)
		"89e46e5c3c16168757d568d3a666b3a17524a579f40ff73c3fbb96a2c6834754", // connector CLI (pre-doctor)
		"6090b939a6b6982aca85f135cf28b24155d917995b0533176ff4d84c8e80b310": // doctor + connector CLI (pre-im-bridge SOP)
		return true
	}
	return false
}

func replaceAgentCapabilities(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".agent-capabilities-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func ReadSessionExecutionGuide() (string, error) {
	guide, guideErr := prompts.Files.ReadFile("task-execution.md")
	channel, channelErr := prompts.Files.ReadFile("task-report-session.md")
	if guideErr != nil || channelErr != nil {
		return "", errors.Join(guideErr, channelErr)
	}
	return strings.TrimSpace(string(guide)) + "\n\n" + strings.TrimSpace(string(channel)), nil
}

func (a *Handler) AgentCapabilities(c *gin.Context) {
	content, err := ReadCapabilities()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "CAPABILITIES_READ_ERROR", "message": err.Error()}})
		return
	}
	guide, err := ReadSessionExecutionGuide()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "CAPABILITIES_READ_ERROR"}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"content": content, "executionGuide": guide}})
}

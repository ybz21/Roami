package okrcli

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/ybz21/Roami/internal/cli/webclient"
	"github.com/ybz21/Roami/internal/okr"
)

type apiClient struct {
	conn *webclient.Connection
}

func connectAPI(server string) (*apiClient, error) {
	conn, err := webclient.Connect(server)
	if err != nil {
		return nil, err
	}
	return &apiClient{conn: conn}, nil
}

func (c *apiClient) projectBasePath(projectID string) string {
	return "/api/projects/" + url.PathEscape(projectID) + "/okr"
}

func (c *apiClient) GetWorkspace(projectID string) (*okr.Workspace, error) {
	raw, err := c.conn.Request("GET", c.projectBasePath(projectID), nil)
	if err != nil {
		return nil, err
	}
	var envelope struct {
		Data *okr.Workspace `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, fmt.Errorf("解析 OKR 工作区响应失败: %w", err)
	}
	return envelope.Data, nil
}

func (c *apiClient) RecordMetric(projectID string, req okr.RecordMetricRequest) (*okr.RecordMetricResult, error) {
	raw, err := c.conn.Request("POST", c.projectBasePath(projectID)+"/metrics/record", req)
	if err != nil {
		return nil, err
	}
	var envelope struct {
		Data *okr.RecordMetricResult `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil || envelope.Data == nil {
		return nil, fmt.Errorf("解析指标写入响应失败: %w", err)
	}
	return envelope.Data, nil
}

func (c *apiClient) SaveConfig(projectID string, payload map[string]json.RawMessage) (*okr.Workspace, error) {
	raw, err := c.conn.Request("PUT", c.projectBasePath(projectID), payload)
	if err != nil {
		return nil, err
	}
	var envelope struct {
		Data *okr.Workspace `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil || envelope.Data == nil {
		return nil, fmt.Errorf("解析 OKR 保存响应失败: %w", err)
	}
	return envelope.Data, nil
}

func (c *apiClient) SyncWorkspace(projectID string, revision int64) (*okr.Workspace, error) {
	raw, err := c.conn.Request("POST", c.projectBasePath(projectID)+"/sync", map[string]int64{"revision": revision})
	if err != nil {
		return nil, err
	}
	var envelope struct {
		Data *okr.Workspace `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil || envelope.Data == nil {
		return nil, fmt.Errorf("解析 OKR 同步响应失败: %w", err)
	}
	return envelope.Data, nil
}

func apiErrorCode(err error) string {
	var failure *webclient.Failure
	if !errors.As(err, &failure) {
		return ""
	}
	var flat struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(failure.Raw, &flat) == nil && flat.Error != "" {
		return flat.Error
	}
	var nested struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(failure.Raw, &nested) == nil {
		return nested.Error.Code
	}
	return ""
}

func isAPIErrorCode(err error, code string) bool {
	return strings.EqualFold(apiErrorCode(err), code)
}

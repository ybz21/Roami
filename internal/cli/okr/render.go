package okrcli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/ybz21/Roami/internal/cli/webclient"
	"github.com/ybz21/Roami/internal/okr"
)

var shanghaiZone = time.FixedZone("Asia/Shanghai", 8*60*60)

type LatestObservation struct {
	ID             string  `json:"id"`
	Date           string  `json:"date"`
	Value          float64 `json:"value"`
	CapturedAt     string  `json:"capturedAt,omitempty"`
	EvidencePath   string  `json:"evidencePath,omitempty"`
	EvidenceSHA256 string  `json:"evidenceSha256,omitempty"`
	Note           string  `json:"note,omitempty"`
}

type MetricSummary struct {
	ID        string             `json:"id"`
	Name      string             `json:"name"`
	Unit      string             `json:"unit"`
	Source    string             `json:"source"`
	Repo      string             `json:"repo,omitempty"`
	Field     string             `json:"field,omitempty"`
	SourceKey string             `json:"sourceKey,omitempty"`
	Latest    *LatestObservation `json:"latest,omitempty"`
}

type KeyResultSummary struct {
	ID       string             `json:"id"`
	Title    string             `json:"title"`
	Horizon  string             `json:"horizon"`
	MetricID string             `json:"metricId"`
	Unit     string             `json:"unit,omitempty"`
	Mode     string             `json:"mode"`
	Target   float64            `json:"target"`
	DueDate  string             `json:"dueDate"`
	Latest   *LatestObservation `json:"latest,omitempty"`
}

type ShowView struct {
	ProjectID      string             `json:"projectId"`
	Configured     bool               `json:"configured"`
	Revision       int64              `json:"revision"`
	Objective      string             `json:"objective"`
	StartDate      string             `json:"startDate,omitempty"`
	EndDate        string             `json:"endDate,omitempty"`
	Swarm          string             `json:"swarm,omitempty"`
	UpdatedAt      string             `json:"updatedAt,omitempty"`
	PendingChanges bool               `json:"pendingChanges,omitempty"`
	Synced         bool               `json:"synced,omitempty"`
	KeyResults     []KeyResultSummary `json:"keyResults"`
	Metrics        []MetricSummary    `json:"metrics"`
}

type MetricPoint struct {
	ID             string  `json:"id"`
	MetricID       string  `json:"metricId"`
	MetricName     string  `json:"metricName"`
	Unit           string  `json:"unit"`
	Date           string  `json:"date"`
	Value          float64 `json:"value"`
	Source         string  `json:"source"`
	CapturedAt     string  `json:"capturedAt"`
	EvidencePath   string  `json:"evidencePath,omitempty"`
	EvidenceSHA256 string  `json:"evidenceSha256,omitempty"`
	Note           string  `json:"note,omitempty"`
}

type MetricReadView struct {
	ProjectID    string        `json:"projectId"`
	Configured   bool          `json:"configured"`
	Revision     int64         `json:"revision"`
	MetricFilter string        `json:"metricId,omitempty"`
	Days         int           `json:"days,omitempty"`
	Count        int           `json:"count"`
	Observations []MetricPoint `json:"observations"`
}

func expectedMetricSourceKey(m okr.Metric) string {
	if m.SourceKey != "" {
		return m.SourceKey
	}
	if m.Source == "manual" {
		return "manual:" + m.ID
	}
	return ""
}

func observationMatchesMetric(obs okr.Observation, m okr.Metric) bool {
	if obs.MetricID != m.ID || math.IsNaN(obs.Value) || math.IsInf(obs.Value, 0) {
		return false
	}
	if m.Source != "" && obs.Source != m.Source {
		return false
	}
	key := expectedMetricSourceKey(m)
	if key != "" && obs.SourceKey != key {
		return false
	}
	return true
}

func latestMetricObservations(w *okr.Workspace) map[string]*LatestObservation {
	latest := make(map[string]*LatestObservation, len(w.Metrics))
	byID := make(map[string]okr.Metric, len(w.Metrics))
	for _, m := range w.Metrics {
		byID[m.ID] = m
	}
	for _, obs := range w.Observations {
		m, ok := byID[obs.MetricID]
		if !ok || !observationMatchesMetric(obs, m) {
			continue
		}
		cur := latest[m.ID]
		if cur == nil || obs.Date > cur.Date || (obs.Date == cur.Date && obs.CapturedAt >= cur.CapturedAt) {
			latest[m.ID] = &LatestObservation{
				ID:             obs.ID,
				Date:           obs.Date,
				Value:          obs.Value,
				CapturedAt:     obs.CapturedAt,
				EvidencePath:   obs.EvidencePath,
				EvidenceSHA256: obs.EvidenceSHA256,
				Note:           obs.Note,
			}
		}
	}
	return latest
}

func buildShowView(projectID string, w *okr.Workspace) ShowView {
	if w == nil {
		return ShowView{
			ProjectID:  projectID,
			Configured: false,
			KeyResults: []KeyResultSummary{},
			Metrics:    []MetricSummary{},
		}
	}
	latest := latestMetricObservations(w)
	metricUnits := make(map[string]string, len(w.Metrics))
	metrics := make([]MetricSummary, 0, len(w.Metrics))
	for _, m := range w.Metrics {
		metricUnits[m.ID] = m.Unit
		metrics = append(metrics, MetricSummary{
			ID:        m.ID,
			Name:      m.Name,
			Unit:      m.Unit,
			Source:    m.Source,
			Repo:      m.Repo,
			Field:     m.Field,
			SourceKey: m.SourceKey,
			Latest:    latest[m.ID],
		})
	}
	krs := make([]KeyResultSummary, 0, len(w.KeyResults))
	for _, kr := range w.KeyResults {
		krs = append(krs, KeyResultSummary{
			ID:       kr.ID,
			Title:    kr.Title,
			Horizon:  kr.Horizon,
			MetricID: kr.MetricID,
			Unit:     metricUnits[kr.MetricID],
			Mode:     kr.Mode,
			Target:   kr.Target,
			DueDate:  kr.DueDate,
			Latest:   latest[kr.MetricID],
		})
	}
	view := ShowView{
		ProjectID:  w.ProjectID,
		Configured: true,
		Revision:   w.Revision,
		Objective:  w.Objective,
		StartDate:  w.StartDate,
		EndDate:    w.EndDate,
		Swarm:      w.Swarm,
		UpdatedAt:  w.UpdatedAt,
		KeyResults: krs,
		Metrics:    metrics,
	}
	if view.ProjectID == "" {
		view.ProjectID = projectID
	}
	if w.ProjectFiles != nil {
		view.PendingChanges = w.ProjectFiles.PendingChanges
	}
	return view
}

func buildMetricReadView(projectID string, w *okr.Workspace, metricID string, days int, now time.Time) (MetricReadView, error) {
	if w == nil {
		return MetricReadView{
			ProjectID:    projectID,
			Configured:   false,
			MetricFilter: metricID,
			Days:         days,
			Observations: []MetricPoint{},
		}, nil
	}
	byID := make(map[string]okr.Metric, len(w.Metrics))
	metricIDs := make([]string, 0, len(w.Metrics))
	for _, m := range w.Metrics {
		byID[m.ID] = m
		metricIDs = append(metricIDs, m.ID)
	}
	if metricID != "" {
		if _, ok := byID[metricID]; !ok {
			sort.Strings(metricIDs)
			return MetricReadView{}, fmt.Errorf("未找到指标 %q（可用指标: %s）", metricID, strings.Join(metricIDs, ", "))
		}
	}
	cutoff := ""
	if days > 0 {
		cutoff = now.In(shanghaiZone).AddDate(0, 0, -(days - 1)).Format(time.DateOnly)
	}
	points := make([]MetricPoint, 0)
	for _, obs := range w.Observations {
		if metricID != "" && obs.MetricID != metricID {
			continue
		}
		m, ok := byID[obs.MetricID]
		if !ok || !observationMatchesMetric(obs, m) {
			continue
		}
		if cutoff != "" && obs.Date < cutoff {
			continue
		}
		points = append(points, MetricPoint{
			ID:             obs.ID,
			MetricID:       obs.MetricID,
			MetricName:     m.Name,
			Unit:           m.Unit,
			Date:           obs.Date,
			Value:          obs.Value,
			Source:         obs.Source,
			CapturedAt:     obs.CapturedAt,
			EvidencePath:   obs.EvidencePath,
			EvidenceSHA256: obs.EvidenceSHA256,
			Note:           obs.Note,
		})
	}
	sort.SliceStable(points, func(i, j int) bool {
		if points[i].Date != points[j].Date {
			return points[i].Date < points[j].Date
		}
		if points[i].CapturedAt != points[j].CapturedAt {
			return points[i].CapturedAt < points[j].CapturedAt
		}
		return points[i].MetricID < points[j].MetricID
	})
	pid := w.ProjectID
	if pid == "" {
		pid = projectID
	}
	return MetricReadView{
		ProjectID:    pid,
		Configured:   true,
		Revision:     w.Revision,
		MetricFilter: metricID,
		Days:         days,
		Count:        len(points),
		Observations: points,
	}, nil
}

func formatNumber(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func formatValueWithUnit(v float64, unit string) string {
	s := formatNumber(v)
	if strings.TrimSpace(unit) == "" {
		return s
	}
	return s + " " + unit
}

func encodeJSON(out io.Writer, value any) error {
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	return enc.Encode(value)
}

func renderShow(out io.Writer, view ShowView, asJSON bool) error {
	if asJSON {
		return encodeJSON(out, view)
	}
	if !view.Configured {
		_, err := fmt.Fprintf(out, "项目 %s 尚未配置 OKR\n", view.ProjectID)
		return err
	}
	fmt.Fprintf(out, "项目: %s  修订: r%d  周期: %s ~ %s\n", view.ProjectID, view.Revision, view.StartDate, view.EndDate)
	fmt.Fprintf(out, "目标 (O): %s\n", view.Objective)
	if view.PendingChanges {
		fmt.Fprintln(out, "提示: .roami/okr/ 存在未同步的本地文件变更")
	}
	fmt.Fprintln(out, "\n关键结果 (KR):")
	krTable := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(krTable, "ID\t标题\t指标\t当前值\t目标\t模式\t截止日期")
	for _, kr := range view.KeyResults {
		current := "-"
		if kr.Latest != nil {
			current = formatValueWithUnit(kr.Latest.Value, kr.Unit)
		}
		fmt.Fprintf(krTable, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			kr.ID, kr.Title, kr.MetricID, current, formatValueWithUnit(kr.Target, kr.Unit), kr.Mode, kr.DueDate)
	}
	if err := krTable.Flush(); err != nil {
		return err
	}
	fmt.Fprintln(out, "\n指标定义:")
	mTable := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(mTable, "ID\t名称\t来源\t最新值\t日期\t证据/备注")
	for _, m := range view.Metrics {
		latestVal, latestDate, detail := "-", "-", "-"
		if m.Latest != nil {
			latestVal = formatValueWithUnit(m.Latest.Value, m.Unit)
			latestDate = m.Latest.Date
			parts := []string{}
			if m.Latest.EvidencePath != "" {
				parts = append(parts, m.Latest.EvidencePath)
			}
			if m.Latest.Note != "" {
				parts = append(parts, m.Latest.Note)
			}
			if len(parts) > 0 {
				detail = strings.Join(parts, " | ")
			}
		}
		fmt.Fprintf(mTable, "%s\t%s\t%s\t%s\t%s\t%s\n", m.ID, m.Name, m.Source, latestVal, latestDate, detail)
	}
	return mTable.Flush()
}

func renderMetricRead(out io.Writer, view MetricReadView, asJSON bool) error {
	if asJSON {
		return encodeJSON(out, view)
	}
	if !view.Configured {
		_, err := fmt.Fprintf(out, "项目 %s 尚未配置 OKR\n", view.ProjectID)
		return err
	}
	if len(view.Observations) == 0 {
		_, err := fmt.Fprintln(out, "暂无确认指标观测记录")
		return err
	}
	table := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(table, "日期\t指标\t数值\t单位\t证据\t备注")
	for _, p := range view.Observations {
		unit := p.Unit
		if unit == "" {
			unit = "-"
		}
		evidence := p.EvidencePath
		if evidence == "" {
			evidence = "-"
		}
		note := p.Note
		if note == "" {
			note = "-"
		}
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\t%s\n", p.Date, p.MetricID, formatNumber(p.Value), unit, evidence, note)
	}
	return table.Flush()
}

func renderMetricRecord(out io.Writer, result *okr.RecordMetricResult, asJSON bool) error {
	if asJSON {
		return encodeJSON(out, result)
	}
	obs := result.Observation
	prefix := "已记录指标"
	if result.Deduplicated {
		prefix = "指标观测已存在（幂等去重）"
	}
	line := fmt.Sprintf("%s: %s = %s (%s)，修订 r%d", prefix, obs.MetricID, formatNumber(obs.Value), obs.Date, result.Revision)
	if obs.EvidencePath != "" {
		if len(obs.EvidenceSHA256) >= 12 {
			line += fmt.Sprintf("，证据: %s (%s)", obs.EvidencePath, obs.EvidenceSHA256[:12])
		} else {
			line += fmt.Sprintf("，证据: %s", obs.EvidencePath)
		}
	}
	_, err := fmt.Fprintln(out, line)
	return err
}

func renderUpdate(out io.Writer, view ShowView, asJSON bool) error {
	if asJSON {
		return encodeJSON(out, view)
	}
	_, err := fmt.Fprintf(out, "已同步 OKR：项目 %s，修订 r%d，目标: %s（%d 个 KR，%d 个指标）\n",
		view.ProjectID, view.Revision, view.Objective, len(view.KeyResults), len(view.Metrics))
	return err
}

func writeError(out, stderr io.Writer, asJSON bool, code string, err error) {
	if asJSON {
		var failure *webclient.Failure
		if errors.As(err, &failure) && len(failure.Raw) > 0 && json.Valid(failure.Raw) {
			fmt.Fprintln(out, string(failure.Raw))
			return
		}
		_ = encodeJSON(out, map[string]any{
			"error": map[string]string{
				"code":    code,
				"message": err.Error(),
			},
		})
		return
	}
	var failure *webclient.Failure
	if errors.As(err, &failure) && len(failure.Raw) > 0 {
		var flat struct {
			Error   string `json:"error"`
			Message string `json:"message"`
		}
		if json.Unmarshal(failure.Raw, &flat) == nil && flat.Message != "" {
			fmt.Fprintf(stderr, "%s: %s\n", flat.Error, flat.Message)
			return
		}
	}
	fmt.Fprintln(stderr, err)
}

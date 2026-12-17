package okr

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"sort"
	"strings"
)

type MetricSeries struct {
	Metric Metric        `json:"metric"`
	Latest *Observation  `json:"latest,omitempty"`
	Points []Observation `json:"points"`
}

type DashboardView struct {
	ProjectID       string         `json:"projectId"`
	Revision        int64          `json:"revision"`
	StartDate       string         `json:"startDate"`
	EndDate         string         `json:"endDate"`
	Dashboard       Dashboard      `json:"dashboard"`
	DashboardDigest string         `json:"dashboardDigest,omitempty"`
	PendingChanges  bool           `json:"pendingChanges,omitempty"`
	Metrics         []MetricSeries `json:"metrics"`
}

type UpsertMetricRequest struct {
	ID                 string   `json:"id"`
	Name               string   `json:"name,omitempty"`
	Unit               *string  `json:"unit,omitempty"`
	Source             string   `json:"source,omitempty"`
	Repo               *string  `json:"repo,omitempty"`
	Field              *string  `json:"field,omitempty"`
	Target             *float64 `json:"target,omitempty"`
	ClearTarget        bool     `json:"clearTarget,omitempty"`
	Direction          *string  `json:"direction,omitempty"`
	Description        *string  `json:"description,omitempty"`
	IncludeInDashboard *bool    `json:"includeInDashboard,omitempty"`
	WidgetID           string   `json:"widgetId,omitempty"`
	ChartType          string   `json:"chartType,omitempty"`
	Group              string   `json:"group,omitempty"`
}

type MetricMutationResult struct {
	ProjectID string    `json:"projectId"`
	Revision  int64     `json:"revision"`
	Created   bool      `json:"created"`
	Metric    Metric    `json:"metric"`
	Dashboard Dashboard `json:"dashboard"`
}

type DashboardWidgetMutationResult struct {
	ProjectID string          `json:"projectId"`
	Revision  int64           `json:"revision"`
	Created   bool            `json:"created"`
	Widget    DashboardWidget `json:"widget"`
	Dashboard Dashboard       `json:"dashboard"`
}

func effectiveSourceKey(m Metric) string {
	if m.SourceKey != "" {
		return m.SourceKey
	}
	if m.Source == "manual" {
		return "manual:" + m.ID
	}
	return ""
}

func metricObservationsInPeriod(w *Workspace, m Metric) []Observation {
	key := effectiveSourceKey(m)
	if key == "" {
		return []Observation{}
	}
	byDate := map[string]Observation{}
	for _, o := range w.Observations {
		if o.MetricID != m.ID || o.Source != m.Source || o.SourceKey != key || !finite(o.Value) {
			continue
		}
		if o.Date < w.StartDate || o.Date > w.EndDate {
			continue
		}
		// Retain latest appended observation for each day (matching frontend dailyHistory).
		byDate[o.Date] = o
	}
	dates := make([]string, 0, len(byDate))
	for d := range byDate {
		dates = append(dates, d)
	}
	sort.Strings(dates)
	points := make([]Observation, 0, len(dates))
	for _, d := range dates {
		points = append(points, byDate[d])
	}
	return points
}

// DashboardView returns the confirmed dashboard structure alongside metric definitions and
// daily time-series points inside the configured OKR period.
func (s *Store) DashboardView(projectID string) (*DashboardView, error) {
	w, err := s.Get(projectID)
	if err != nil {
		return nil, err
	}
	if w == nil {
		return nil, ErrNotFound
	}
	dash := w.Dashboard
	if dash == nil {
		dash = defaultDashboard()
	}
	series := make([]MetricSeries, 0, len(w.Metrics))
	for _, m := range w.Metrics {
		points := metricObservationsInPeriod(w, m)
		var latest *Observation
		if len(points) > 0 {
			last := points[len(points)-1]
			latest = &last
		}
		series = append(series, MetricSeries{
			Metric: m,
			Latest: latest,
			Points: points,
		})
	}
	view := &DashboardView{
		ProjectID: w.ProjectID,
		Revision:  w.Revision,
		StartDate: w.StartDate,
		EndDate:   w.EndDate,
		Dashboard: *dash,
		Metrics:   series,
	}
	if view.ProjectID == "" {
		view.ProjectID = projectID
	}
	if w.ProjectFiles != nil {
		view.DashboardDigest = w.ProjectFiles.DashboardDigest
		view.PendingChanges = w.ProjectFiles.PendingChanges
	}
	return view, nil
}

func cloneConfig(c Config) (Config, error) {
	raw, err := json.Marshal(c)
	if err != nil {
		return Config{}, err
	}
	var out Config
	if err := json.Unmarshal(raw, &out); err != nil {
		return Config{}, err
	}
	return out, nil
}

func (s *Store) mutateDefinitions(projectID string, change func(*Workspace) error) (*Workspace, error) {
	if s.projects != nil {
		existing, err := s.Get(projectID)
		if err != nil {
			return nil, err
		}
		if existing == nil {
			return nil, ErrNotFound
		}
		return s.writeBundle(projectID, false, func(root *os.Root) (*Workspace, error) {
			snapshot, err := loadSnapshot(root)
			if errors.Is(err, fs.ErrNotExist) {
				return nil, ErrNotFound
			}
			if err != nil {
				return nil, err
			}
			w := &snapshot.Workspace
			w.ProjectID = projectID
			if err := s.decorateConfirmed(root, w, snapshot); err != nil {
				return nil, err
			}
			if w.ProjectFiles != nil && w.ProjectFiles.PendingChanges {
				return nil, ErrPending
			}
			originalConfig, err := cloneConfig(w.Config)
			if err != nil {
				return nil, err
			}
			if err := change(w); err != nil {
				w.Config = originalConfig
				return nil, err
			}
			if err := validate(&w.Config); err != nil {
				w.Config = originalConfig
				return nil, err
			}
			if len(w.Connectors) > 0 {
				if err := confirmConnectorPackages(root, &w.Config, true); err != nil {
					w.Config = originalConfig
					return nil, err
				}
			}
			w.Revision++
			w.UpdatedAt = timestamp(s.now())
			if err := s.publish(root, snapshot, map[string]Workspace{}, true); err != nil {
				return nil, err
			}
			if err := s.decorateConfirmed(root, w, snapshot); err != nil {
				return nil, err
			}
			return w, nil
		})
	}

	var result *Workspace
	err := s.db.Tx(func(tx *sql.Tx) error {
		w, err := read(tx, projectID)
		if err != nil {
			return err
		}
		if w == nil {
			return ErrNotFound
		}
		if err := change(w); err != nil {
			return err
		}
		if err := validate(&w.Config); err != nil {
			return err
		}
		w.Revision++
		w.UpdatedAt = timestamp(s.now())
		body, err := json.Marshal(w)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO workspaces(project_id,revision,body) VALUES(?,?,?) ON CONFLICT(project_id) DO UPDATE SET revision=excluded.revision,body=excluded.body`, projectID, w.Revision, string(body)); err != nil {
			return err
		}
		result = w
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func sortWidgetsByOrder(widgets []DashboardWidget) {
	sort.SliceStable(widgets, func(i, j int) bool {
		return widgets[i].Order < widgets[j].Order
	})
}

func ensureMetricInDashboard(w *Workspace, metricID, widgetID, chartType, group string) error {
	if w.Dashboard == nil {
		w.Dashboard = defaultDashboard()
	}
	if w.Dashboard.HTML != nil {
		if !slices.Contains(w.Dashboard.HTML.MetricIDs, metricID) {
			if len(w.Dashboard.HTML.MetricIDs) >= 64 {
				return fmt.Errorf("%w: HTML dashboard metricIds limit (64) reached", ErrInvalid)
			}
			w.Dashboard.HTML.MetricIDs = append(w.Dashboard.HTML.MetricIDs, metricID)
		}
		return nil
	}
	if widgetID != "" {
		if !identifier.MatchString(widgetID) {
			return fmt.Errorf("%w: invalid widget id %q", ErrInvalid, widgetID)
		}
		for i := range w.Dashboard.Widgets {
			if w.Dashboard.Widgets[i].ID == widgetID {
				if w.Dashboard.Widgets[i].Type != "metricTrend" {
					return fmt.Errorf("%w: widget %q is type %q, not metricTrend", ErrInvalid, widgetID, w.Dashboard.Widgets[i].Type)
				}
				if len(w.Dashboard.Widgets[i].MetricIDs) > 0 && !slices.Contains(w.Dashboard.Widgets[i].MetricIDs, metricID) {
					w.Dashboard.Widgets[i].MetricIDs = append(w.Dashboard.Widgets[i].MetricIDs, metricID)
				}
				if chartType != "" {
					w.Dashboard.Widgets[i].ChartType = chartType
				}
				if group != "" {
					w.Dashboard.Widgets[i].Group = group
				}
				return nil
			}
		}
		w.Dashboard.Widgets = append(w.Dashboard.Widgets, DashboardWidget{
			ID:        widgetID,
			Type:      "metricTrend",
			MetricIDs: []string{metricID},
			ChartType: chartType,
			Group:     group,
		})
		return nil
	}
	// If any metricTrend widget already displays all metrics (empty MetricIDs) or explicitly lists
	// this metric, no widget modification is needed unless chartType/group was explicitly requested.
	if chartType == "" && group == "" {
		for _, widget := range w.Dashboard.Widgets {
			if widget.Type == "metricTrend" && (len(widget.MetricIDs) == 0 || slices.Contains(widget.MetricIDs, metricID)) {
				return nil
			}
		}
	}
	// Create a dedicated metricTrend widget with a non-colliding ID.
	baseID := "trend-" + metricID
	if !identifier.MatchString(baseID) || len(baseID) > 64 {
		baseID = metricID
	}
	candidate := baseID
	for suffix := 2; widgetExists(w.Dashboard.Widgets, candidate); suffix++ {
		candidate = fmt.Sprintf("%s-%d", baseID, suffix)
	}
	w.Dashboard.Widgets = append(w.Dashboard.Widgets, DashboardWidget{
		ID:        candidate,
		Type:      "metricTrend",
		MetricIDs: []string{metricID},
		ChartType: chartType,
		Group:     group,
	})
	return nil
}

func widgetExists(widgets []DashboardWidget, id string) bool {
	for _, w := range widgets {
		if w.ID == id {
			return true
		}
	}
	return false
}

// UpsertMetric creates a new metric definition or updates an existing one, optionally
// adding it to the project's confirmed dashboard (widgets or HTML allowlist).
func (s *Store) UpsertMetric(projectID string, req UpsertMetricRequest) (*MetricMutationResult, error) {
	metricID := strings.TrimSpace(req.ID)
	if !identifier.MatchString(metricID) {
		return nil, fmt.Errorf("%w: invalid metric id %q", ErrInvalid, req.ID)
	}
	if req.Target != nil && !finite(*req.Target) {
		return nil, fmt.Errorf("%w: target must be a finite number", ErrInvalid)
	}
	if req.Direction != nil && *req.Direction != "" && *req.Direction != "up" && *req.Direction != "down" {
		return nil, fmt.Errorf("%w: direction must be up, down, or empty", ErrInvalid)
	}
	if req.ChartType != "" && req.ChartType != "line" && req.ChartType != "bar" {
		return nil, fmt.Errorf("%w: chartType must be line or bar", ErrInvalid)
	}

	var created bool
	var savedMetric Metric
	w, err := s.mutateDefinitions(projectID, func(w *Workspace) error {
		idx := -1
		for i := range w.Metrics {
			if w.Metrics[i].ID == metricID {
				idx = i
				break
			}
		}
		if idx < 0 {
			created = true
			name := strings.TrimSpace(req.Name)
			if name == "" {
				return fmt.Errorf("%w: name is required when creating metric %q", ErrInvalid, metricID)
			}
			source := strings.TrimSpace(req.Source)
			if source == "" {
				source = "manual"
			}
			m := Metric{
				ID:     metricID,
				Name:   name,
				Source: source,
			}
			if req.Unit != nil {
				m.Unit = strings.TrimSpace(*req.Unit)
			}
			if req.Repo != nil {
				m.Repo = strings.TrimSpace(*req.Repo)
			}
			if req.Field != nil {
				m.Field = strings.TrimSpace(*req.Field)
			}
			if req.Target != nil && !req.ClearTarget {
				val := *req.Target
				m.Target = &val
			}
			if req.Direction != nil {
				m.Direction = *req.Direction
			}
			if req.Description != nil {
				m.Description = strings.TrimSpace(*req.Description)
			}
			if m.Source == "manual" {
				m.SourceKey = "manual:" + m.ID
			}
			w.Metrics = append(w.Metrics, m)
			savedMetric = m
		} else {
			created = false
			m := w.Metrics[idx]
			oldSource, oldRepo, oldField, oldKey := m.Source, m.Repo, m.Field, m.SourceKey
			if name := strings.TrimSpace(req.Name); name != "" {
				m.Name = name
			}
			if req.Unit != nil {
				m.Unit = strings.TrimSpace(*req.Unit)
			}
			if source := strings.TrimSpace(req.Source); source != "" {
				m.Source = source
			}
			if req.Repo != nil {
				m.Repo = strings.TrimSpace(*req.Repo)
			}
			if req.Field != nil {
				m.Field = strings.TrimSpace(*req.Field)
			}
			if req.ClearTarget {
				m.Target = nil
			} else if req.Target != nil {
				val := *req.Target
				m.Target = &val
			}
			if req.Direction != nil {
				m.Direction = *req.Direction
			}
			if req.Description != nil {
				m.Description = strings.TrimSpace(*req.Description)
			}
			if connector, field := connectorMetric(&w.Config, m.ID); connector != nil {
				m.SourceKey = connectorSourceKey(*connector, field, m)
			} else if m.Source == "manual" {
				m.Repo, m.Field = "", ""
				m.SourceKey = "manual:" + m.ID
			} else if m.Source == oldSource && strings.EqualFold(m.Repo, oldRepo) && m.Field == oldField {
				m.SourceKey = oldKey
			} else {
				m.SourceKey = ""
			}
			w.Metrics[idx] = m
			savedMetric = m
		}

		include := created || req.WidgetID != "" || req.ChartType != "" || req.Group != ""
		if req.IncludeInDashboard != nil {
			include = *req.IncludeInDashboard
		}
		if include {
			if err := ensureMetricInDashboard(w, metricID, strings.TrimSpace(req.WidgetID), req.ChartType, strings.TrimSpace(req.Group)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	dash := w.Dashboard
	if dash == nil {
		dash = defaultDashboard()
	}
	return &MetricMutationResult{
		ProjectID: projectID,
		Revision:  w.Revision,
		Created:   created,
		Metric:    savedMetric,
		Dashboard: *dash,
	}, nil
}

// DeleteMetric removes an unreferenced metric definition and cleans up dashboard references,
// preserving historical observations in the ledger.
func (s *Store) DeleteMetric(projectID, metricID string) (*Workspace, error) {
	metricID = strings.TrimSpace(metricID)
	if !identifier.MatchString(metricID) {
		return nil, fmt.Errorf("%w: invalid metric id %q", ErrInvalid, metricID)
	}
	return s.mutateDefinitions(projectID, func(w *Workspace) error {
		idx := -1
		for i, m := range w.Metrics {
			if m.ID == metricID {
				idx = i
				break
			}
		}
		if idx < 0 {
			return fmt.Errorf("%w: metric %q not found", ErrNotFound, metricID)
		}
		if len(w.Metrics) <= 1 {
			return fmt.Errorf("%w: cannot delete the last remaining metric %q", ErrInvalid, metricID)
		}
		for _, kr := range w.KeyResults {
			if kr.MetricID == metricID {
				return fmt.Errorf("%w: metric %q is referenced by key result %q", ErrInvalid, metricID, kr.ID)
			}
		}
		if connector, _ := connectorMetric(&w.Config, metricID); connector != nil {
			return fmt.Errorf("%w: metric %q is bound to connector %q", ErrInvalid, metricID, connector.ID)
		}
		w.Metrics = append(w.Metrics[:idx], w.Metrics[idx+1:]...)

		if w.Dashboard != nil {
			if w.Dashboard.HTML != nil {
				filtered := make([]string, 0, len(w.Dashboard.HTML.MetricIDs))
				for _, id := range w.Dashboard.HTML.MetricIDs {
					if id != metricID {
						filtered = append(filtered, id)
					}
				}
				if len(filtered) == 0 {
					return fmt.Errorf("%w: cannot remove the last metric %q from HTML dashboard allowlist", ErrInvalid, metricID)
				}
				w.Dashboard.HTML.MetricIDs = filtered
			} else {
				kept := make([]DashboardWidget, 0, len(w.Dashboard.Widgets))
				for _, widget := range w.Dashboard.Widgets {
					if len(widget.MetricIDs) > 0 {
						next := make([]string, 0, len(widget.MetricIDs))
						for _, id := range widget.MetricIDs {
							if id != metricID {
								next = append(next, id)
							}
						}
						if len(next) == 0 && widget.Type == "metricTrend" {
							continue
						}
						widget.MetricIDs = next
					}
					kept = append(kept, widget)
				}
				w.Dashboard.Widgets = kept
			}
		}
		return nil
	})
}

// UpsertDashboardWidget adds or updates a Schema 1 dashboard widget.
func (s *Store) UpsertDashboardWidget(projectID string, widget DashboardWidget) (*DashboardWidgetMutationResult, error) {
	widget.ID = strings.TrimSpace(widget.ID)
	widget.Type = strings.TrimSpace(widget.Type)
	widget.Title = strings.TrimSpace(widget.Title)
	widget.ChartType = strings.TrimSpace(widget.ChartType)
	widget.Group = strings.TrimSpace(widget.Group)
	widget.Description = strings.TrimSpace(widget.Description)
	if !identifier.MatchString(widget.ID) {
		return nil, fmt.Errorf("%w: invalid widget id %q", ErrInvalid, widget.ID)
	}
	if widget.Type == "" {
		widget.Type = "metricTrend"
	}

	var created bool
	w, err := s.mutateDefinitions(projectID, func(w *Workspace) error {
		if w.Dashboard == nil {
			w.Dashboard = defaultDashboard()
		}
		if w.Dashboard.HTML != nil {
			return fmt.Errorf("%w: project uses a schema2 HTML dashboard; update html.metricIds or dashboard/ files instead of schema1 widgets", ErrInvalid)
		}
		updated := false
		for i := range w.Dashboard.Widgets {
			if w.Dashboard.Widgets[i].ID == widget.ID {
				w.Dashboard.Widgets[i] = widget
				updated = true
				break
			}
		}
		if !updated {
			created = true
			w.Dashboard.Widgets = append(w.Dashboard.Widgets, widget)
		}
		sortWidgetsByOrder(w.Dashboard.Widgets)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &DashboardWidgetMutationResult{
		ProjectID: projectID,
		Revision:  w.Revision,
		Created:   created,
		Widget:    widget,
		Dashboard: *w.Dashboard,
	}, nil
}

// DeleteDashboardWidget removes a Schema 1 dashboard widget by ID.
func (s *Store) DeleteDashboardWidget(projectID, widgetID string) (*Workspace, error) {
	widgetID = strings.TrimSpace(widgetID)
	if !identifier.MatchString(widgetID) {
		return nil, fmt.Errorf("%w: invalid widget id %q", ErrInvalid, widgetID)
	}
	return s.mutateDefinitions(projectID, func(w *Workspace) error {
		if w.Dashboard == nil {
			w.Dashboard = defaultDashboard()
		}
		if w.Dashboard.HTML != nil {
			return fmt.Errorf("%w: project uses a schema2 HTML dashboard; use HTML metric allowlist instead of widgets", ErrInvalid)
		}
		idx := -1
		for i, widget := range w.Dashboard.Widgets {
			if widget.ID == widgetID {
				idx = i
				break
			}
		}
		if idx < 0 {
			return fmt.Errorf("%w: widget %q not found", ErrNotFound, widgetID)
		}
		w.Dashboard.Widgets = append(w.Dashboard.Widgets[:idx], w.Dashboard.Widgets[idx+1:]...)
		return nil
	})
}

// UpdateHTMLDashboardMetrics updates the metricIds allowlist of a Schema 2 HTML dashboard
// and re-captures its confirmed asset bundle.
func (s *Store) UpdateHTMLDashboardMetrics(projectID string, add, remove []string) (*Workspace, error) {
	if len(add) == 0 && len(remove) == 0 {
		return nil, fmt.Errorf("%w: specify at least one metric to add or remove", ErrInvalid)
	}
	return s.mutateDefinitions(projectID, func(w *Workspace) error {
		if w.Dashboard == nil || w.Dashboard.HTML == nil {
			return fmt.Errorf("%w: project does not use a schema2 HTML dashboard", ErrInvalid)
		}
		known := make(map[string]bool, len(w.Metrics))
		for _, m := range w.Metrics {
			known[m.ID] = true
		}
		removeSet := make(map[string]bool, len(remove))
		for _, id := range remove {
			id = strings.TrimSpace(id)
			if id != "" {
				removeSet[id] = true
			}
		}
		next := make([]string, 0, len(w.Dashboard.HTML.MetricIDs)+len(add))
		seen := map[string]bool{}
		for _, id := range w.Dashboard.HTML.MetricIDs {
			if removeSet[id] || seen[id] {
				continue
			}
			next = append(next, id)
			seen[id] = true
		}
		for _, raw := range add {
			id := strings.TrimSpace(raw)
			if id == "" {
				continue
			}
			if !known[id] {
				return fmt.Errorf("%w: unknown metric %q", ErrInvalid, id)
			}
			if !seen[id] {
				next = append(next, id)
				seen[id] = true
			}
		}
		if len(next) == 0 || len(next) > 64 {
			return fmt.Errorf("%w: HTML dashboard metricIds must contain 1..64 metrics", ErrInvalid)
		}
		w.Dashboard.HTML.MetricIDs = next
		return nil
	})
}

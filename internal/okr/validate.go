package okr

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
)

type ValidationIssue struct {
	Severity string `json:"severity"` // "error" or "warning"
	Code     string `json:"code"`
	Path     string `json:"path,omitempty"`
	Message  string `json:"message"`
}

type ValidationReport struct {
	ProjectID            string            `json:"projectId"`
	Configured           bool              `json:"configured"`
	Revision             int64             `json:"revision"`
	Valid                bool              `json:"valid"`
	PendingChanges       bool              `json:"pendingChanges"`
	DashboardMode        string            `json:"dashboardMode,omitempty"`
	LegacyEvidence       bool              `json:"legacyEvidence,omitempty"`
	MetricCount          int               `json:"metricCount"`
	ObservationCount     int               `json:"observationCount"`
	WidgetCount          int               `json:"widgetCount"`
	DashboardMetricCount int               `json:"dashboardMetricCount"`
	Issues               []ValidationIssue `json:"issues"`
}

// Validate inspects the project's OKR snapshot, working files (if project-file backed),
// dashboard bindings, and metric integrity without mutating any state.
func (s *Store) Validate(projectID string) (*ValidationReport, error) {
	report := &ValidationReport{
		ProjectID: projectID,
		Valid:     true,
		Issues:    []ValidationIssue{},
	}
	addIssue := func(severity, code, filePath, msg string) {
		report.Issues = append(report.Issues, ValidationIssue{
			Severity: severity,
			Code:     code,
			Path:     filePath,
			Message:  msg,
		})
		if severity == "error" {
			report.Valid = false
		}
	}

	if s.projects != nil {
		root, err := s.openBundle(projectID)
		if errors.Is(err, ErrNotFound) {
			return nil, ErrNotFound
		}
		if errors.Is(err, fs.ErrNotExist) {
			if marked, markErr := s.marked(projectID); markErr == nil && marked {
				addIssue("error", "SNAPSHOT_MISSING", bundleRoot, "OKR bundle directory .roami/okr is missing for a configured project")
			}
			return report, nil
		}
		if err != nil {
			addIssue("error", "BUNDLE_OPEN_FAILED", ".roami/okr", err.Error())
			return report, nil
		}
		defer root.Close()

		snapshot, err := loadSnapshot(root)
		if errors.Is(err, fs.ErrNotExist) {
			marked, _ := s.marked(projectID)
			if marked || bundleHasWorkingFiles(root) {
				addIssue("error", "SNAPSHOT_MISSING", currentRevisionFile, "confirmed snapshot state/current.json is missing in existing .roami/okr bundle")
			}
			return report, nil
		}
		if err != nil {
			addIssue("error", "SNAPSHOT_INVALID", currentRevisionFile, err.Error())
			return report, nil
		}
		w := &snapshot.Workspace
		w.ProjectID = projectID
		report.Configured = true
		report.Revision = w.Revision
		report.MetricCount = len(w.Metrics)
		report.ObservationCount = len(w.Observations)
		report.LegacyEvidence = snapshot.legacyEvidence != nil
		if report.LegacyEvidence {
			addIssue("warning", "LEGACY_EVIDENCE_SNAPSHOT", currentRevisionFile, "confirmed snapshot uses legacy inline review evidence; next write will migrate to evidenceSha256")
		}

		// Check review evidence readability.
		for _, review := range w.Reviews {
			if _, err := snapshot.reviewEvidence(root, review); err != nil {
				addIssue("error", "REVIEW_EVIDENCE_INVALID", evidenceFile(review.ID), err.Error())
			}
		}

		// Inspect working files vs confirmed snapshot.
		c, err := workingConfig(root, snapshot)
		if err != nil {
			report.PendingChanges = true
			addIssue("warning", "WORKING_FILES_DRIFT", ".roami/okr", fmt.Sprintf("working files differ or failed validation: %v", err))
		} else {
			c.Revision = 0
			for i := range c.Metrics {
				c.Metrics[i].SourceKey = ""
			}
			confirmedBytes, _ := json.Marshal(w.Config)
			var confirmed Config
			_ = json.Unmarshal(confirmedBytes, &confirmed)
			confirmed.Revision = 0
			for i := range confirmed.Metrics {
				confirmed.Metrics[i].SourceKey = ""
			}
			a, _ := json.Marshal(c)
			b, _ := json.Marshal(confirmed)
			if !bytes.Equal(a, b) {
				report.PendingChanges = true
				addIssue("warning", "PENDING_CONFIG_CHANGES", "okr.json", "working configuration differs from confirmed snapshot; run `roami okr sync` to confirm")
			}
		}

		if w.Dashboard != nil && w.Dashboard.HTML != nil {
			bundle, err := captureDashboard(root, w.Dashboard)
			if err != nil {
				report.PendingChanges = true
				addIssue("warning", "DASHBOARD_ASSETS_INVALID", "dashboard", fmt.Sprintf("working HTML dashboard assets failed validation: %v", err))
			} else if bundle == nil || bundle.Digest != snapshot.DashboardBundle {
				report.PendingChanges = true
				addIssue("warning", "DASHBOARD_ASSETS_PENDING", "dashboard", "working HTML dashboard files differ from confirmed digest; run `roami okr sync` to publish")
			}
		}

		if _, err := projectGuidanceSkills(root, w.Connectors, false); err != nil {
			report.PendingChanges = true
			addIssue("warning", "SKILLS_INVALID", "skills", fmt.Sprintf("project guidance skills failed validation: %v", err))
		}

		validateWorkspaceDashboardMetrics(w, report, addIssue)
		return report, nil
	}

	w, err := read(s.db, projectID)
	if err != nil {
		return nil, err
	}
	if w == nil {
		return report, nil
	}
	report.Configured = true
	report.Revision = w.Revision
	report.MetricCount = len(w.Metrics)
	report.ObservationCount = len(w.Observations)
	if err := validate(&w.Config); err != nil {
		addIssue("error", "CONFIG_INVALID", "", err.Error())
	}
	validateWorkspaceDashboardMetrics(w, report, addIssue)
	return report, nil
}

func bundleHasWorkingFiles(root *os.Root) bool {
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return true
	}
	for _, entry := range entries {
		if entry.Name() == ".lock" {
			continue
		}
		return true
	}
	return false
}

func validateWorkspaceDashboardMetrics(w *Workspace, report *ValidationReport, addIssue func(severity, code, path, msg string)) {
	dash := w.Dashboard
	if dash == nil {
		dash = defaultDashboard()
	}
	if dash.HTML != nil {
		report.DashboardMode = "html"
		report.DashboardMetricCount = len(dash.HTML.MetricIDs)
		for _, m := range w.Metrics {
			if !slices.Contains(dash.HTML.MetricIDs, m.ID) {
				addIssue("warning", "METRIC_NOT_ON_DASHBOARD", "dashboard.json", fmt.Sprintf("metric %q is not listed in dashboard.html.metricIds", m.ID))
			}
		}
	} else {
		report.DashboardMode = "widgets"
		report.WidgetCount = len(dash.Widgets)
		hasCatchAll := false
		covered := map[string]bool{}
		for _, widget := range dash.Widgets {
			if widget.Type == "metricTrend" {
				if len(widget.MetricIDs) == 0 {
					hasCatchAll = true
				}
				for _, id := range widget.MetricIDs {
					covered[id] = true
				}
			}
		}
		if hasCatchAll {
			report.DashboardMetricCount = len(w.Metrics)
		} else {
			report.DashboardMetricCount = len(covered)
			for _, m := range w.Metrics {
				if !covered[m.ID] {
					addIssue("warning", "METRIC_NOT_ON_DASHBOARD", "dashboard.json", fmt.Sprintf("metric %q is not referenced by any metricTrend widget", m.ID))
				}
			}
		}
	}
}

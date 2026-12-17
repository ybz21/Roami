package okr

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/ybz21/Roami/internal/id"
)

const maxMetricEvidenceBytes = 4 << 20

type RecordMetricRequest struct {
	MetricID string  `json:"metricId"`
	Date     string  `json:"date,omitempty"`
	Value    float64 `json:"value"`
	Evidence string  `json:"evidence,omitempty"`
	Note     string  `json:"note,omitempty"`
}

type RecordMetricResult struct {
	ProjectID    string      `json:"projectId"`
	Revision     int64       `json:"revision"`
	Observation  Observation `json:"observation"`
	Deduplicated bool        `json:"deduplicated"`
}

func normalizeEvidencePath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if strings.HasPrefix(trimmed, "/") || strings.ContainsAny(trimmed, `\:%?#`) {
		return "", ErrInvalid
	}
	cleaned := path.Clean(trimmed)
	if !fs.ValidPath(cleaned) || cleaned == "." {
		return "", ErrInvalid
	}
	return cleaned, nil
}

// RecordMetric appends a confirmed metric observation directly against the latest snapshot,
// deduplicating retries with identical (metricId, date, value, evidence, note).
func (s *Store) RecordMetric(projectID string, req RecordMetricRequest) (*RecordMetricResult, error) {
	metricID := strings.TrimSpace(req.MetricID)
	note := strings.TrimSpace(req.Note)
	if metricID == "" || !finite(req.Value) || len(note) > 4000 {
		return nil, ErrInvalid
	}
	date := strings.TrimSpace(req.Date)
	if date == "" {
		date = today(s.now())
	} else if !validDate(date) {
		return nil, ErrInvalid
	}
	evidencePath, err := normalizeEvidencePath(req.Evidence)
	if err != nil {
		return nil, err
	}

	if s.projects != nil {
		return s.recordMetricFiles(projectID, metricID, date, req.Value, evidencePath, note)
	}
	return s.recordMetricSQLite(projectID, metricID, date, req.Value, evidencePath, note)
}

func (s *Store) recordMetricFiles(projectID, metricID, date string, value float64, evidencePath, note string) (*RecordMetricResult, error) {
	existing, err := s.Get(projectID)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, ErrNotFound
	}
	var result *RecordMetricResult
	_, err = s.writeBundle(projectID, false, func(root *os.Root) (*Workspace, error) {
		snapshot, err := loadSnapshot(root)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ErrNotFound
		}
		if err != nil {
			return nil, err
		}
		w := &snapshot.Workspace
		w.ProjectID = projectID
		evidenceSHA, err := s.hashMetricEvidence(projectID, evidencePath)
		if err != nil {
			return nil, err
		}
		obs, deduplicated, err := s.applyMetricObservation(w, metricID, date, value, evidencePath, evidenceSHA, note)
		if err != nil {
			return nil, err
		}
		if deduplicated {
			result = &RecordMetricResult{ProjectID: projectID, Revision: w.Revision, Observation: obs, Deduplicated: true}
			return w, nil
		}
		w.Revision++
		w.UpdatedAt = timestamp(s.now())
		if err := s.publish(root, snapshot, map[string]Workspace{}, false); err != nil {
			return nil, err
		}
		result = &RecordMetricResult{ProjectID: projectID, Revision: w.Revision, Observation: obs, Deduplicated: false}
		return w, nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (s *Store) recordMetricSQLite(projectID, metricID, date string, value float64, evidencePath, note string) (*RecordMetricResult, error) {
	var result *RecordMetricResult
	err := s.db.Tx(func(tx *sql.Tx) error {
		w, err := read(tx, projectID)
		if err != nil {
			return err
		}
		if w == nil {
			return ErrNotFound
		}
		obs, deduplicated, err := s.applyMetricObservation(w, metricID, date, value, evidencePath, "", note)
		if err != nil {
			return err
		}
		if deduplicated {
			result = &RecordMetricResult{ProjectID: projectID, Revision: w.Revision, Observation: obs, Deduplicated: true}
			return nil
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
		result = &RecordMetricResult{ProjectID: projectID, Revision: w.Revision, Observation: obs, Deduplicated: false}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (s *Store) hashMetricEvidence(projectID, evidencePath string) (string, error) {
	if evidencePath == "" || s.projects == nil {
		return "", nil
	}
	dir, ok := s.projects()[projectID]
	if !ok {
		return "", ErrNotFound
	}
	projectRoot, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer projectRoot.Close()
	body, err := readFile(projectRoot, evidencePath, maxMetricEvidenceBytes)
	if err != nil {
		return "", fmt.Errorf("%w: evidence %s: %v", ErrInvalid, evidencePath, err)
	}
	return hashText(body), nil
}

func (s *Store) applyMetricObservation(w *Workspace, metricID, date string, value float64, evidencePath, evidenceSHA, note string) (Observation, bool, error) {
	if date < w.StartDate || date > w.EndDate || date > today(s.now()) {
		return Observation{}, false, ErrInvalid
	}
	var metric *Metric
	for i := range w.Metrics {
		if w.Metrics[i].ID == metricID {
			metric = &w.Metrics[i]
			break
		}
	}
	if metric == nil {
		return Observation{}, false, ErrInvalid
	}
	source := metric.Source
	if source == "" {
		source = "manual"
	}
	sourceKey := metric.SourceKey
	if sourceKey == "" && source == "manual" {
		sourceKey = "manual:" + metric.ID
	}

	// Idempotent against the latest confirmed observation for the same metric and date.
	for i := len(w.Observations) - 1; i >= 0; i-- {
		prev := w.Observations[i]
		if prev.MetricID != metric.ID || prev.Date != date || prev.Source != source || prev.SourceKey != sourceKey {
			continue
		}
		if prev.Value == value && prev.EvidencePath == evidencePath && prev.EvidenceSHA256 == evidenceSHA && prev.Note == note {
			return prev, true, nil
		}
		break
	}

	obs := Observation{
		ID:             id.New(),
		MetricID:       metric.ID,
		Date:           date,
		Value:          value,
		Source:         source,
		SourceKey:      sourceKey,
		CapturedAt:     timestamp(s.now()),
		Note:           note,
		EvidencePath:   evidencePath,
		EvidenceSHA256: evidenceSHA,
	}
	w.Observations = append(w.Observations, obs)
	return obs, false, nil
}

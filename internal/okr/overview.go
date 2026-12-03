package okr

import (
	"log"
	"slices"
	"strings"
	"time"
)

type EvidencePoint struct {
	Date  string  `json:"date"`
	Value float64 `json:"value"`
}

type ResultOverview struct {
	KeyResult
	Unit     string         `json:"unit"`
	Baseline *EvidencePoint `json:"baseline"`
	Latest   *EvidencePoint `json:"latest"`
	Delta    *float64       `json:"delta"`
}

type Overview struct {
	ProjectID  string           `json:"projectId"`
	Swarm      string           `json:"swarm,omitempty"`
	Objective  string           `json:"objective"`
	StartDate  string           `json:"startDate"`
	EndDate    string           `json:"endDate"`
	UpdatedAt  string           `json:"updatedAt"`
	Revision   int64            `json:"revision"`
	KeyResults []ResultOverview `json:"keyResults"`
}

func overview(w Workspace) Overview {
	type capturedObservation struct {
		Observation
		captured time.Time
	}
	observations := make([]capturedObservation, 0, len(w.Observations))
	for _, observation := range w.Observations {
		captured, _ := time.Parse(time.RFC3339Nano, observation.CapturedAt)
		observations = append(observations, capturedObservation{observation, captured})
	}
	slices.SortStableFunc(observations, func(a, b capturedObservation) int {
		if byDate := strings.Compare(a.Date, b.Date); byDate != 0 {
			return byDate
		}
		if byCapture := a.captured.Compare(b.captured); byCapture != 0 {
			return byCapture
		}
		return strings.Compare(a.ID, b.ID)
	})
	result := Overview{ProjectID: w.ProjectID, Swarm: w.Swarm, Objective: w.Objective, StartDate: w.StartDate, EndDate: w.EndDate, UpdatedAt: w.UpdatedAt, Revision: w.Revision, KeyResults: []ResultOverview{}}
	for _, kr := range w.KeyResults {
		r := ResultOverview{KeyResult: kr}
		for _, m := range w.Metrics {
			if m.ID != kr.MetricID {
				continue
			}
			r.Unit = m.Unit
			key := m.SourceKey
			if key == "" && m.Source == "manual" {
				key = "manual:" + m.ID
			}
			days := map[string]float64{}
			for _, o := range observations {
				if key == "" || o.MetricID != m.ID || o.Source != m.Source || o.SourceKey != key || o.Date < w.StartDate || o.Date > kr.DueDate || !finite(o.Value) {
					continue
				}
				if r.Baseline == nil {
					r.Baseline = &EvidencePoint{Date: o.Date, Value: o.Value}
				}
				r.Latest = &EvidencePoint{Date: o.Date, Value: o.Value}
				days[o.Date] = o.Value
			}
			if r.Latest != nil {
				date, _ := time.Parse(time.DateOnly, r.Latest.Date)
				if previous, ok := days[date.AddDate(0, 0, -1).Format(time.DateOnly)]; ok {
					delta := r.Latest.Value - previous
					r.Delta = &delta
				}
			}
		}
		result.KeyResults = append(result.KeyResults, r)
	}
	return result
}

// Overviews reads only saved objectives; browsing projects never creates a workspace.
func (s *Store) Overviews() ([]Overview, error) {
	workspaces, failures, err := s.workspaces()
	if err != nil {
		return nil, err
	}
	for _, failure := range failures {
		log.Printf("project OKR overview: %v", failure)
	}
	result := []Overview{}
	for _, w := range workspaces {
		result = append(result, overview(w))
	}
	return result, nil
}

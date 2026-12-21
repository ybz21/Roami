package monitor

import (
	"math"
	"slices"
	"sort"
)

type RequestFilter struct {
	From, To                          int64
	RouteIDs                          []string
	Caller, Outcome, Reason, Switched string
	IncludeLatestSwitch               bool
	IncludeSamples                    bool
}

type RequestSummaryRange struct {
	From int64 `json:"from"`
	To   int64 `json:"to"`
}

type RequestPercentiles struct {
	Samples int     `json:"samples"`
	P50     float64 `json:"p50"`
	P95     float64 `json:"p95"`
	P99     float64 `json:"p99"`
}

func summarizeRequestLatency(values []float64) *RequestPercentiles {
	if len(values) == 0 {
		return nil
	}
	slices.Sort(values)
	at := func(q float64) float64 { return values[int(math.Ceil(q*float64(len(values))))-1] }
	return &RequestPercentiles{Samples: len(values), P50: at(.50), P95: at(.95), P99: at(.99)}
}

type RequestTokenSummary struct {
	TokenUsage
	Samples int `json:"samples"`
}

type RequestSummaryGroup struct {
	ID             string        `json:"id"`
	Totals         RequestTotals `json:"totals"`
	FirstTokenP50  *float64      `json:"firstTokenP50,omitempty"`
	FirstTokenP95  *float64      `json:"firstTokenP95,omitempty"`
	OutputSpeedP50 *float64      `json:"outputSpeedP50,omitempty"`
	AvgInputTokens *float64      `json:"avgInputTokens,omitempty"`
}

type RequestCooldown struct {
	SourceID  string `json:"sourceId"`
	Model     string `json:"model,omitempty"`
	Status    int    `json:"status"`
	Until     int64  `json:"until"`
	Exhausted bool   `json:"exhausted,omitempty"`
}

type RequestLiveState struct {
	InFlight  int               `json:"inFlight"`
	Cooldowns []RequestCooldown `json:"cooldowns,omitempty"`
}

type RequestSample struct {
	RequestID    string   `json:"requestId"`
	At           int64    `json:"at"`
	RouteID      string   `json:"routeId"`
	Model        string   `json:"model"`
	SourceID     string   `json:"sourceId"`
	Caller       string   `json:"caller"`
	Outcome      string   `json:"outcome"`
	Reason       string   `json:"reason,omitempty"`
	Status       int      `json:"status"`
	Error        string   `json:"error,omitempty"`
	DurationMs   int64    `json:"durationMs"`
	FirstTokenMs *float64 `json:"firstTokenMs,omitempty"`
	InputTokens  int64    `json:"inputTokens,omitempty"`
	Attempts     int      `json:"attempts,omitempty"`
	Switch       string   `json:"switch,omitempty"`
}

type RequestSampleSets struct {
	Failed   []RequestSample `json:"failed"`
	Slow     []RequestSample `json:"slow"`
	Switched []RequestSample `json:"switched"`
}

type RequestSwitchAttempt struct {
	SourceID string `json:"sourceId"`
	Model    string `json:"model"`
	Status   int    `json:"status"`
	Error    string `json:"error,omitempty"`
	Success  bool   `json:"success"`
}

type RequestSwitchTransition struct {
	Before RequestSwitchAttempt `json:"before"`
	After  RequestSwitchAttempt `json:"after"`
}

type RequestSwitchPreview struct {
	RequestID  string                   `json:"requestId"`
	At         int64                    `json:"at"`
	Kind       string                   `json:"kind"`
	Outcome    string                   `json:"outcome"`
	Attempts   int                      `json:"attempts"`
	Transition *RequestSwitchTransition `json:"transition,omitempty"`
}

func requestSwitchPreview(rows []Record, request Record) *RequestSwitchPreview {
	preview := &RequestSwitchPreview{
		RequestID: request.RequestID, At: request.At, Kind: request.Switch, Outcome: request.Outcome, Attempts: request.Attempts,
	}
	_, attempts := FindRequest(rows, request.RequestID)
	slices.SortFunc(attempts, func(a, b Record) int { return a.Attempt - b.Attempt })
	previewAttempt := func(row Record) RequestSwitchAttempt {
		return RequestSwitchAttempt{SourceID: row.SourceID, Model: row.Model, Status: row.Status, Error: row.Error, Success: row.Success}
	}
	for i := len(attempts) - 1; i > 0; i-- {
		before, after := attempts[i-1], attempts[i]
		if before.Attempt < 1 || before.Attempt+1 != after.Attempt || before.SourceID == "" || after.SourceID == "" || before.Model == "" || after.Model == "" {
			continue
		}
		sourceChanged := before.SourceID != after.SourceID
		if request.Switch == "source" && sourceChanged || request.Switch == "model" && !sourceChanged && before.Model != after.Model {
			preview.Transition = &RequestSwitchTransition{Before: previewAttempt(before), After: previewAttempt(after)}
			break
		}
	}
	return preview
}

type groupAccum struct {
	totals       RequestTotals
	first        []float64
	speed        []float64
	inputTotal   int64
	inputSamples int
}

func requestSummaryGroups(groups map[string]*groupAccum) []RequestSummaryGroup {
	result := make([]RequestSummaryGroup, 0, len(groups))
	for id, acc := range groups {
		item := RequestSummaryGroup{ID: id, Totals: acc.totals}
		if p := summarizeRequestLatency(acc.first); p != nil {
			p50, p95 := p.P50, p.P95
			item.FirstTokenP50, item.FirstTokenP95 = &p50, &p95
		}
		if p := summarizeRequestLatency(acc.speed); p != nil {
			p50 := p.P50
			item.OutputSpeedP50 = &p50
		}
		if acc.inputSamples > 0 {
			avg := float64(acc.inputTotal) / float64(acc.inputSamples)
			item.AvgInputTokens = &avg
		}
		result = append(result, item)
	}
	sort.Slice(result, func(i, j int) bool {
		a, b := result[i], result[j]
		if a.Totals.Requests != b.Totals.Requests {
			return a.Totals.Requests > b.Totals.Requests
		}
		return a.ID < b.ID
	})
	return result
}

type RequestSummary struct {
	Now            int64                 `json:"now"`
	Range          RequestSummaryRange   `json:"range"`
	Totals         RequestTotals         `json:"totals"`
	Points         []RequestBucket       `json:"points"`
	Routes         map[string]string     `json:"routes"`
	Callers        map[string]bool       `json:"callers"`
	Outcomes       map[string]int        `json:"outcomes"`
	FailureReasons map[string]int        `json:"failureReasons"`
	FirstToken     *RequestPercentiles   `json:"firstToken"`
	Duration       *RequestPercentiles   `json:"duration"`
	OutputSpeed    *RequestPercentiles   `json:"outputSpeed,omitempty"`
	Tokens         RequestTokenSummary   `json:"tokens"`
	ByModel        []RequestSummaryGroup `json:"byModel"`
	BySource       []RequestSummaryGroup `json:"bySource"`
	ByCaller       []RequestSummaryGroup `json:"byCaller,omitempty"`
	Live           *RequestLiveState     `json:"live,omitempty"`
	Samples        *RequestSampleSets    `json:"samples,omitempty"`
	LatestSwitch   *RequestSwitchPreview `json:"latestSwitch,omitempty"`
}

func SummarizeRequests(rows []Record, points []RequestBucket, filter RequestFilter) RequestSummary {
	start, end := points[0].From, points[len(points)-1].To
	span := points[0].To - start
	result := RequestSummary{
		Now: end, Range: RequestSummaryRange{From: filter.From, To: filter.To}, Points: points,
		Routes: map[string]string{}, Callers: map[string]bool{}, Outcomes: map[string]int{}, FailureReasons: map[string]int{},
	}
	type attemptKey struct {
		request string
		attempt int
	}
	firstTokenByAttempt := map[attemptKey]float64{}
	speedByAttempt := map[attemptKey]float64{}
	for _, row := range rows {
		if row.Outcome == "" && row.Success && row.RequestID != "" {
			key := attemptKey{row.RequestID, row.Attempt}
			if row.FirstToken != nil {
				firstTokenByAttempt[key] = *row.FirstToken
			}
			if row.TokensPerSecond != nil && *row.TokensPerSecond > 0 {
				speedByAttempt[key] = *row.TokensPerSecond
			}
		}
	}

	type bucketPerf struct {
		first []float64
		dur   []float64
		speed []float64
	}
	bPerf := make([]bucketPerf, len(points))

	var first, duration, speed []float64
	var failedSamples, switchedSamples, slowCandidates []RequestSample
	latestSwitchIndex := -1
	models, sources, callers := map[string]*groupAccum{}, map[string]*groupAccum{}, map[string]*groupAccum{}
	addGroup := func(groups map[string]*groupAccum, id string, row Record, ft *float64, sp *float64, ok bool) {
		acc := groups[id]
		if acc == nil {
			acc = &groupAccum{}
			groups[id] = acc
		}
		acc.totals.add(row)
		if !ok {
			return
		}
		if ft != nil {
			acc.first = append(acc.first, *ft)
		}
		if sp != nil && *sp > 0 {
			acc.speed = append(acc.speed, *sp)
		}
		if row.TokenUsage != nil {
			acc.inputTotal += row.TokenUsage.Input
			acc.inputSamples++
		}
	}
	toSample := func(row Record, outcome, reason string, ft *float64) RequestSample {
		var inTok int64
		if row.TokenUsage != nil {
			inTok = row.TokenUsage.Input
		}
		return RequestSample{
			RequestID: row.RequestID, At: row.At, RouteID: row.RouteID, Model: row.Model,
			SourceID: row.SourceID, Caller: row.Caller, Outcome: outcome, Reason: reason,
			Status: row.Status, Error: row.Error, DurationMs: row.Duration, FirstTokenMs: ft,
			InputTokens: inTok, Attempts: row.Attempts, Switch: row.Switch,
		}
	}

	for index := len(rows) - 1; index >= 0; index-- {
		row := rows[index]
		if row.Outcome == "" {
			continue
		}
		if _, known := result.Routes[row.RouteID]; !known {
			result.Routes[row.RouteID] = row.Model
		}
		result.Callers[row.Caller] = true
		if row.At <= start || row.At > end || len(filter.RouteIDs) != 0 && !slices.Contains(filter.RouteIDs, row.RouteID) ||
			filter.Caller != "" && row.Caller != filter.Caller {
			continue
		}
		Outcome, Reason := requestOutcomeKey(row), FailureReason(row)
		inSample := row.At > filter.From && row.At <= filter.To
		// Keep sibling facet counts available while a result or Reason filter is selected.
		if inSample {
			result.Outcomes[Outcome]++
			if Reason != "" {
				result.FailureReasons[Reason]++
			}
		}
		if filter.Outcome != "" && Outcome != filter.Outcome || filter.Reason != "" && Reason != filter.Reason || !matchesRequestSwitch(row, filter.Switched, Reason) {
			continue
		}
		bucketIdx := int((row.At - start - 1) / span)
		if bucketIdx < 0 {
			bucketIdx = 0
		} else if bucketIdx >= len(points) {
			bucketIdx = len(points) - 1
		}
		points[bucketIdx].Totals.add(row)

		isSuccess := Outcome == "success" || Outcome == "recovered"
		var ftPtr, spPtr *float64
		if isSuccess {
			if row.FirstToken != nil {
				v := *row.FirstToken
				ftPtr = &v
			} else if latency, found := firstTokenByAttempt[attemptKey{row.RequestID, row.Attempts}]; found {
				v := latency
				ftPtr = &v
			}
			if row.TokensPerSecond != nil && *row.TokensPerSecond > 0 {
				v := *row.TokensPerSecond
				spPtr = &v
			} else if tps, found := speedByAttempt[attemptKey{row.RequestID, row.Attempts}]; found {
				v := tps
				spPtr = &v
			}
			bPerf[bucketIdx].dur = append(bPerf[bucketIdx].dur, float64(row.Duration))
			if ftPtr != nil {
				bPerf[bucketIdx].first = append(bPerf[bucketIdx].first, *ftPtr)
			}
			if spPtr != nil {
				bPerf[bucketIdx].speed = append(bPerf[bucketIdx].speed, *spPtr)
			}
		}

		if !inSample {
			continue
		}
		result.Totals.add(row)
		if filter.IncludeLatestSwitch && latestSwitchIndex == -1 && row.RequestID != "" && (row.Switch == "source" || row.Switch == "model") {
			latestSwitchIndex = index
		}
		addGroup(models, row.RouteID, row, ftPtr, spPtr, isSuccess)
		addGroup(sources, row.SourceID, row, ftPtr, spPtr, isSuccess)
		addGroup(callers, row.Caller, row, ftPtr, spPtr, isSuccess)

		if filter.IncludeSamples && row.RequestID != "" {
			if Reason != "" && len(failedSamples) < 5 {
				failedSamples = append(failedSamples, toSample(row, Outcome, Reason, ftPtr))
			}
			if row.Switch != "" && len(switchedSamples) < 5 {
				switchedSamples = append(switchedSamples, toSample(row, Outcome, Reason, ftPtr))
			}
			if isSuccess {
				slowCandidates = append(slowCandidates, toSample(row, Outcome, Reason, ftPtr))
			}
		}

		if !isSuccess {
			continue
		}
		duration = append(duration, float64(row.Duration))
		if ftPtr != nil {
			first = append(first, *ftPtr)
		}
		if spPtr != nil {
			speed = append(speed, *spPtr)
		}
		if usage := row.TokenUsage; usage != nil {
			result.Tokens.Samples++
			result.Tokens.Input += usage.Input
			result.Tokens.Output += usage.Output
			result.Tokens.Cached += usage.Cached
		}
	}

	for i := range points {
		if p := summarizeRequestLatency(bPerf[i].first); p != nil {
			p50, p95 := p.P50, p.P95
			points[i].FirstTokenP50, points[i].FirstTokenP95 = &p50, &p95
		}
		if p := summarizeRequestLatency(bPerf[i].dur); p != nil {
			p95 := p.P95
			points[i].DurationP95 = &p95
		}
		if p := summarizeRequestLatency(bPerf[i].speed); p != nil {
			p50, p95 := p.P50, p.P95
			points[i].OutputSpeedP50, points[i].OutputSpeedP95 = &p50, &p95
		}
	}

	result.FirstToken, result.Duration = summarizeRequestLatency(first), summarizeRequestLatency(duration)
	result.OutputSpeed = summarizeRequestLatency(speed)
	result.ByModel, result.BySource, result.ByCaller = requestSummaryGroups(models), requestSummaryGroups(sources), requestSummaryGroups(callers)
	if filter.IncludeSamples {
		sort.Slice(slowCandidates, func(i, j int) bool {
			ai, aj := float64(slowCandidates[i].DurationMs), float64(slowCandidates[j].DurationMs)
			if slowCandidates[i].FirstTokenMs != nil {
				ai = *slowCandidates[i].FirstTokenMs
			}
			if slowCandidates[j].FirstTokenMs != nil {
				aj = *slowCandidates[j].FirstTokenMs
			}
			if ai != aj {
				return ai > aj
			}
			return slowCandidates[i].At > slowCandidates[j].At
		})
		if len(slowCandidates) > 5 {
			slowCandidates = slowCandidates[:5]
		}
		if failedSamples == nil {
			failedSamples = []RequestSample{}
		}
		if switchedSamples == nil {
			switchedSamples = []RequestSample{}
		}
		if slowCandidates == nil {
			slowCandidates = []RequestSample{}
		}
		result.Samples = &RequestSampleSets{Failed: failedSamples, Slow: slowCandidates, Switched: switchedSamples}
	}
	if latestSwitchIndex >= 0 {
		result.LatestSwitch = requestSwitchPreview(rows, rows[latestSwitchIndex])
	}
	return result
}

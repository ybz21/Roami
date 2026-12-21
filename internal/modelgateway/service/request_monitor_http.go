package service

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	modelcatalog "github.com/ybz21/Roami/internal/modelgateway/catalog"
	"github.com/ybz21/Roami/internal/modelgateway/httpapi"
	"github.com/ybz21/Roami/internal/modelgateway/monitor"
)

func (h *Handler) requestRouteIDs(route string) []string {
	if route == "" {
		return nil
	}
	if h.Catalog != nil {
		h.Catalog.mu.Lock()
		defer h.Catalog.mu.Unlock()
		for _, model := range h.Catalog.value.Models {
			if model.Aggregate && model.ID == route {
				return append([]string{route}, model.AdditionalGatewayNames()...)
			}
		}
	}
	return []string{route}
}

func (h *Handler) requestMonitorManagement(w http.ResponseWriter, r *http.Request) bool {
	const path = "/v1/model-gateway/monitor"
	id, detail := strings.CutPrefix(r.URL.Path, path+"/requests/")
	query := r.URL.Query()
	view := query.Get("view")
	if !detail && !(r.URL.Path == path && (view == "requests" || view == "request-summary")) {
		return false
	}
	if r.Method != "GET" {
		httpapi.Reject(w, 405, "MODEL_GATEWAY_ROUTE_NOT_FOUND")
		return true
	}
	if h.Monitor == nil {
		httpapi.Reject(w, 503, "MODEL_MONITOR_UNAVAILABLE")
		return true
	}
	route := query.Get("routeId")
	if route != "" && !modelcatalog.ValidID(route) {
		httpapi.Reject(w, 400, "INVALID_MONITOR_QUERY")
		return true
	}
	routeIDs := h.requestRouteIDs(route)
	if detail {
		parsed, err := uuid.Parse(id)
		if err != nil || parsed.String() != id {
			httpapi.Reject(w, 404, "MODEL_REQUEST_NOT_FOUND")
			return true
		}
	}
	rows, storage, err := h.Monitor.Snapshot()
	if err != nil {
		httpapi.Reject(w, 503, "MODEL_MONITOR_UNAVAILABLE")
		return true
	}
	if detail {
		terminal, attempts := monitor.FindRequest(rows, id)
		if terminal == nil || len(routeIDs) != 0 && !slices.Contains(routeIDs, terminal.RouteID) {
			httpapi.Reject(w, 404, "MODEL_REQUEST_NOT_FOUND")
			return true
		}
		httpapi.WriteJSON(w, 200, map[string]any{"data": map[string]any{
			"request": terminal, "attempts": h.requestAttemptsWithBilling(r.Context(), *terminal, attempts), "complete": len(attempts) == terminal.Attempts,
		}})
		return true
	}
	windowDuration := 24 * time.Hour
	if value := query.Get("hours"); value != "" {
		switch value {
		case "0.25":
			windowDuration = 15 * time.Minute
		case "1":
			windowDuration = time.Hour
		case "6":
			windowDuration = 6 * time.Hour
		case "24":
			windowDuration = 24 * time.Hour
		default:
			httpapi.Reject(w, 400, "INVALID_MONITOR_QUERY")
			return true
		}
	}
	bucketCount := 6
	if value := query.Get("buckets"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 6 || parsed > 30 {
			httpapi.Reject(w, 400, "INVALID_MONITOR_QUERY")
			return true
		}
		bucketCount = parsed
	}
	caller, outcome, reason, switched := query.Get("caller"), query.Get("outcome"), query.Get("reason"), query.Get("switch")
	if len(caller) > 120 || switched != "" && !slices.Contains([]string{"any", "failed"}, switched) ||
		outcome != "" && !slices.Contains([]string{"success", "recovered", "blocked", "exhausted", "interrupted", "failed", "uncertain"}, outcome) ||
		reason != "" && !monitor.ValidFailureReason(reason) {
		httpapi.Reject(w, 400, "INVALID_MONITOR_QUERY")
		return true
	}
	nowTime := h.Monitor.Now()
	now := nowTime.UnixMilli()
	span := (windowDuration / time.Duration(bucketCount)).Milliseconds()
	end := now
	if value := query.Get("end"); value != "" {
		var err error
		end, err = strconv.ParseInt(value, 10, 64)
		if err != nil || end < 1 || end > now {
			httpapi.Reject(w, 400, "INVALID_MONITOR_QUERY")
			return true
		}
	}
	start := end - span*int64(bucketCount)
	sampleFrom, sampleTo := start, end
	if query.Has("from") || query.Has("to") {
		var errFrom, errTo error
		sampleFrom, errFrom = strconv.ParseInt(query.Get("from"), 10, 64)
		sampleTo, errTo = strconv.ParseInt(query.Get("to"), 10, 64)
		if errFrom != nil || errTo != nil || sampleFrom >= sampleTo || sampleTo > end || sampleFrom < start {
			httpapi.Reject(w, 400, "INVALID_MONITOR_QUERY")
			return true
		}
	}
	includes := strings.Split(query.Get("include"), ",")
	filter := monitor.RequestFilter{From: sampleFrom, To: sampleTo, RouteIDs: routeIDs,
		Caller: caller, Outcome: outcome, Reason: reason, Switched: switched,
		IncludeLatestSwitch: route != "" && slices.Contains(includes, "latest-switch"),
		IncludeSamples:      slices.Contains(includes, "samples")}
	points := monitor.RequestBucketsCount(start, span, bucketCount)
	if view == "request-summary" {
		summary := monitor.SummarizeRequests(rows, points, filter)
		h.mu.Lock()
		inFlight := h.upgrade.inFlight
		h.mu.Unlock()
		rawCooldowns := h.routing.ActiveCooldowns(nowTime)
		var cooldowns []monitor.RequestCooldown
		for _, c := range rawCooldowns {
			cooldowns = append(cooldowns, monitor.RequestCooldown{
				SourceID: c.SourceID, Model: c.Model, Status: c.Status, Until: c.Until, Exhausted: c.Exhausted,
			})
		}
		summary.Live = &monitor.RequestLiveState{InFlight: inFlight, Cooldowns: cooldowns}
		httpapi.WriteJSON(w, 200, map[string]any{"data": summary})
		return true
	}
	httpapi.WriteJSON(w, 200, map[string]any{"data": monitor.RequestReport(rows, storage, points, filter)})
	return true
}

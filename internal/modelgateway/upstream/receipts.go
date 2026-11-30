package upstream

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// OpenRouterFreeLimit distinguishes an account-wide limit from an upstream model's 429.
func OpenRouterFreeLimit(response *http.Response, now time.Time) (time.Duration, bool) {
	body := bufio.NewReaderSize(response.Body, 16<<10)
	response.Body = struct {
		io.Reader
		io.Closer
	}{body, response.Body}
	raw, err := body.Peek(body.Size())
	if err != io.EOF {
		return 0, false
	}
	var payload struct {
		Error struct {
			Metadata struct {
				LimitSource string            `json:"limit_source"`
				Headers     map[string]string `json:"headers"`
			} `json:"metadata"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		return 0, false
	}
	meta := payload.Error.Metadata
	daily := meta.LimitSource == "openrouter_free_tier_daily"
	if !daily && meta.LimitSource != "openrouter_free_tier_per_minute" {
		return 0, false
	}
	var wait time.Duration
	for _, value := range []string{response.Header.Get("X-RateLimit-Reset"), meta.Headers["X-RateLimit-Reset"]} {
		if ms, err := strconv.ParseInt(value, 10, 64); err == nil {
			wait = max(wait, time.UnixMilli(ms).Sub(now))
		}
	}
	if daily && wait == 0 && RetryDelay(response.Header.Get("Retry-After"), now) == 0 {
		wait = now.Truncate(24 * time.Hour).Add(24 * time.Hour).Sub(now)
	}
	return wait, true
}

var upstreamRequestID = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,200}$`)

func ResponseReceipt(response *http.Response) (int, string) {
	for _, header := range []string{"X-Request-Id", "Request-Id"} {
		if value := response.Header.Get(header); upstreamRequestID.MatchString(value) {
			return response.StatusCode, value
		}
	}
	return response.StatusCode, ""
}

func RetryDelay(value string, now time.Time) time.Duration {
	if seconds, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64); err == nil && seconds > 0 {
		if seconds > int64((1<<63-1)/int64(time.Second)) {
			return time.Duration(1<<63 - 1)
		}
		return time.Duration(seconds) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil && at.After(now) {
		return at.Sub(now)
	}
	return 0
}

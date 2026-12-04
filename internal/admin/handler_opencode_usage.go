package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/labstack/echo/v5"
)

// opencodeUsageURL is OpenCode Zen's quota endpoint for the Go subscription.
// It reports how much of each rolling window (5h/weekly/monthly) an API key
// has already consumed, which is what the dashboard's usage widget shows.
const opencodeUsageURL = "https://opencode.ai/zen/go/v1/usage"

// opencodeUsageType is the registered provider type of the OpenCode Zen (Go)
// adapter whose credentials carry the keys the quota applies to.
const opencodeUsageType = "opencode_go"

// opencodeUsageTimeout bounds one upstream quota probe so a slow provider does
// not hold the dashboard request open.
const opencodeUsageTimeout = 15 * time.Second

// opencodeUsageClient is shared because each probe is a single GET with no
// connection affinity, so the transport's pool is reused across requests.
var opencodeUsageClient = &http.Client{Timeout: opencodeUsageTimeout}

// opencodeUsageWindow is one quota window as OpenCode Zen reports it.
type opencodeUsageWindow struct {
	Status   string `json:"status"`
	Percent  int    `json:"percent"`
	ResetsAt string `json:"resetsAt"`
}

// opencodeUsagePayload is the upstream response shape.
type opencodeUsagePayload struct {
	Usage struct {
		Rolling opencodeUsageWindow `json:"rolling"`
		Weekly  opencodeUsageWindow `json:"weekly"`
		Monthly opencodeUsageWindow `json:"monthly"`
	} `json:"usage"`
}

// opencodeUsageKey identifies the key a probe ran with. Only a prefix is
// exposed: the key itself never leaves the gateway.
type opencodeUsageKey struct {
	Name   string `json:"name"`
	Prefix string `json:"prefix"`
}

// opencodeUsageAttempt reports one probed key without disclosing it.
type opencodeUsageAttempt struct {
	Prefix  string `json:"prefix"`
	Rolling int    `json:"rolling_percent"`
	Weekly  int    `json:"weekly_percent"`
	Monthly int    `json:"monthly_percent"`
	Error   string `json:"error,omitempty"`
}

// opencodeUsageResponse mirrors the quota contract the usage widget consumes:
// usage is the upstream body verbatim, so windows the gateway does not model
// survive the round trip.
type opencodeUsageResponse struct {
	Provider   string                 `json:"provider"`
	QueriedKey *opencodeUsageKey      `json:"queried_key,omitempty"`
	Usage      json.RawMessage        `json:"usage,omitempty"`
	Note       string                 `json:"note,omitempty"`
	Attempts   []opencodeUsageAttempt `json:"attempts,omitempty"`
}

// opencodeUsageProbe is one key queued for probing.
type opencodeUsageProbe struct {
	name string
	key  string
}

// opencodeUsageResult is the outcome of probing one key.
type opencodeUsageResult struct {
	name    string
	prefix  string
	raw     json.RawMessage
	rolling int
	weekly  int
	monthly int
	err     error
}

// OpenCodeUsage reports the quota windows of the OpenCode Zen (Go) keys the
// gateway holds. With key rotation every request may use a different key, so
// the answer is the most consumed key's windows: it is the one closest to
// limiting traffic.
func (h *Handler) OpenCodeUsage(c *echo.Context) error {
	if h.providerCredentials == nil {
		return handleError(c, featureUnavailableError("provider credentials feature is unavailable"))
	}
	rows, err := h.providerCredentials.List(c.Request().Context())
	if err != nil {
		return handleError(c, providerCredentialWriteError(err))
	}

	var probes []opencodeUsageProbe
	for _, row := range rows {
		if !row.Enabled || row.Type != opencodeUsageType {
			continue
		}
		for _, key := range row.APIKeys {
			if trimmed := strings.TrimSpace(key); trimmed != "" {
				probes = append(probes, opencodeUsageProbe{name: row.Name, key: trimmed})
			}
		}
	}
	if len(probes) == 0 {
		return handleError(c, featureUnavailableError("no enabled opencode_go provider credential holds an API key"))
	}

	ctx := c.Request().Context()
	results := make([]opencodeUsageResult, len(probes))
	var wg sync.WaitGroup
	for i, probe := range probes {
		wg.Add(1)
		go func(i int, probe opencodeUsageProbe) {
			defer wg.Done()
			results[i] = probeOpenCodeUsage(ctx, probe)
		}(i, probe)
	}
	wg.Wait()

	response := opencodeUsageResponse{
		Provider: "OpenCode Go",
		Note:     "Quota read from the opencode_go credentials; the windows shown belong to the most consumed key.",
	}
	var best *opencodeUsageResult
	for i := range results {
		result := &results[i]
		attempt := opencodeUsageAttempt{
			Prefix:  result.prefix,
			Rolling: result.rolling,
			Weekly:  result.weekly,
			Monthly: result.monthly,
		}
		if result.err != nil {
			attempt.Error = result.err.Error()
		} else if best == nil || moreConsumed(*result, *best) {
			// Only successful probes compete; ties keep the first key of the
			// credential's configured rotation order.
			best = result
		}
		response.Attempts = append(response.Attempts, attempt)
	}
	if best == nil {
		return handleError(c, featureUnavailableError("every opencode_go key rejected the quota probe"))
	}
	response.QueriedKey = &opencodeUsageKey{Name: best.name, Prefix: best.prefix}
	response.Usage = best.raw
	return c.JSON(http.StatusOK, response)
}

// moreConsumed reports whether candidate has burned more of its monthly window
// than current, falling back to the weekly and rolling windows so a tie in one
// window still separates the keys.
func moreConsumed(candidate, current opencodeUsageResult) bool {
	if candidate.monthly != current.monthly {
		return candidate.monthly > current.monthly
	}
	if candidate.weekly != current.weekly {
		return candidate.weekly > current.weekly
	}
	return candidate.rolling > current.rolling
}

// probeOpenCodeUsage asks OpenCode Zen for one key's quota windows. The key is
// never included in the returned error, only its masked prefix.
func probeOpenCodeUsage(ctx context.Context, probe opencodeUsageProbe) opencodeUsageResult {
	result := opencodeUsageResult{name: probe.name, prefix: maskOpenCodeKey(probe.key)}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, opencodeUsageURL, nil)
	if err != nil {
		result.err = fmt.Errorf("could not build the quota request")
		return result
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+probe.key)

	resp, err := opencodeUsageClient.Do(req)
	if err != nil {
		result.err = fmt.Errorf("quota request failed: %w", err)
		return result
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		result.err = fmt.Errorf("could not read the quota response")
		return result
	}
	if resp.StatusCode != http.StatusOK {
		result.err = fmt.Errorf("quota endpoint answered HTTP %d", resp.StatusCode)
		return result
	}

	var payload opencodeUsagePayload
	if err := json.Unmarshal(body, &payload); err != nil {
		result.err = fmt.Errorf("quota endpoint answered an unreadable body")
		return result
	}
	result.raw = json.RawMessage(body)
	result.rolling = payload.Usage.Rolling.Percent
	result.weekly = payload.Usage.Weekly.Percent
	result.monthly = payload.Usage.Monthly.Percent
	return result
}

// maskOpenCodeKey keeps enough of a key to tell rotation entries apart.
func maskOpenCodeKey(key string) string {
	if len(key) <= 8 {
		return "****"
	}
	return key[:4] + "****" + key[len(key)-4:]
}

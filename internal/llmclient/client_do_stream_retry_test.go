package llmclient

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/enterpilot/gomodel/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A streaming request that fails before any SSE bytes reach the caller must
// retry under the next key. This is what lets a 429 from an exhausted OpenCode
// Go key fall through to the next credential without changing models.
func TestDoStreamResponseRetries429WithNextKey(t *testing.T) {
	var attempts atomic.Int32
	var seen []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Get("Authorization"))
		if attempts.Add(1) <= 2 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"message":"monthly limit","type":"rate_limit_error"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"id\":\"1\",\"choices\":[]}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()

	keys := []string{"k1", "k2", "k3"}
	var index atomic.Int32
	cfg := DefaultConfig("rotating", server.URL)
	cfg.Retry = config.RetryConfig{
		MaxRetries:     2,
		RetryOnStatuses: []string{"429"},
		InitialBackoff: time.Millisecond,
		MaxBackoff:     2 * time.Millisecond,
		BackoffFactor:  1,
	}
	client := New(cfg, func(req *http.Request) {
		req.Header.Set("Authorization", "Bearer "+keys[index.Add(1)-1])
	})

	resp, err := client.DoStreamResponse(context.Background(), Request{
		Method:   http.MethodPost,
		Endpoint: "/v1/chat/completions",
		Stream:   true,
		Body:     map[string]any{"model": "test"},
	})
	require.NoError(t, err)
	require.NotNil(t, resp.Stream)
	defer resp.Stream.Close()
	body, err := io.ReadAll(resp.Stream)
	require.NoError(t, err)
	assert.Contains(t, string(body), "[DONE]")
	assert.Equal(t, []string{"Bearer k1", "Bearer k2", "Bearer k3"}, seen)
}

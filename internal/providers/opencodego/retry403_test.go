package opencodego

import (
	"context"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/enterpilot/gomodel/config"
	"github.com/enterpilot/gomodel/internal/core"
	"github.com/enterpilot/gomodel/internal/llmclient"
	"github.com/enterpilot/gomodel/internal/providers"
	"github.com/enterpilot/gomodel/internal/providers/providertest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// OpenCode Zen answers 403 when a key lacks an active subscription for the
// selected model. That is a per-key failure: the next credential must be
// tried instead of surfacing the error to the caller.
func TestChatCompletionRetries403WithNextKey(t *testing.T) {
	var attempts atomic.Int32
	var seen []string
	server, _ := providertest.Server(t, func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Get("Authorization"))
		if attempts.Add(1) == 1 {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"error":{"message":"An active OpenCode Go subscription is required to use OpenCode Go models."}}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"c1","object":"chat.completion","created":1,"model":"deepseek-v4.1-flash","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
	})

	opts := providertest.Options(llmclient.Hooks{})
	opts.HTTPClient = server.Client()
	opts.Keys = providers.NewKeyring("k1", "k2")
	opts.Resilience.Retry = config.RetryConfig{
		MaxRetries:     2,
		RetryOnStatuses: []string{"429"},
		InitialBackoff: time.Millisecond,
		MaxBackoff:     2 * time.Millisecond,
	}
	p := New(providers.ProviderConfig{APIKey: "k1", BaseURL: server.URL}, opts)

	resp, err := p.ChatCompletion(context.Background(), &core.ChatRequest{
		Model:    "deepseek-v4.1-flash",
		Messages: []core.Message{{Role: "user", Content: "hi"}},
	})
	require.NoError(t, err)
	require.Len(t, resp.Choices, 1)
	assert.Equal(t, "ok", resp.Choices[0].Message.Content)
	assert.Equal(t, []string{"Bearer k1", "Bearer k2"}, seen)
}

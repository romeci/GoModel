package admin

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func opencodeResults() []opencodeUsageResult {
	return []opencodeUsageResult{
		{name: "Opencode Go", key: "k-full", prefix: "oc_s****NAeP", rolling: 0, weekly: 5, monthly: 100},
		{name: "Opencode Go", key: "k-working", prefix: "oc_s****ONeP", rolling: 9, weekly: 63, monthly: 31},
		{name: "Opencode Go", key: "k-other", prefix: "oc_s****XXXX", rolling: 1, weekly: 4, monthly: 5},
		{name: "Opencode Go", key: "k-dead", prefix: "oc_s****cOmd", rolling: 0, weekly: 3, monthly: 2, err: errors.New("quota endpoint answered HTTP 429")},
	}
}

func TestSelectOpenCodeUsagePrefersLastUsedKeyWithQuota(t *testing.T) {
	// k-other has more quota left, but k-working is the key serving traffic.
	best := selectOpenCodeUsage(opencodeResults(), "k-working")
	require.NotNil(t, best)
	assert.Equal(t, "k-working", best.key)
	assert.Equal(t, "oc_s****ONeP", best.prefix)
}

func TestSelectOpenCodeUsageAvoidsExhaustedLastUsedKey(t *testing.T) {
	best := selectOpenCodeUsage(opencodeResults(), "k-full")
	require.NotNil(t, best)
	assert.Equal(t, "k-other", best.key)
}

func TestSelectOpenCodeUsageFallsBackToMostRemainingQuota(t *testing.T) {
	// With no traffic yet, the least consumed key is the useful answer; an
	// exhausted key must not win just because it was consumed more.
	best := selectOpenCodeUsage(opencodeResults(), "")
	require.NotNil(t, best)
	assert.Equal(t, "k-other", best.key)
}

func TestSelectOpenCodeUsageSkipsFailedProbes(t *testing.T) {
	results := []opencodeUsageResult{
		{key: "k-bad", monthly: 0, err: errors.New("unreachable")},
		{key: "k-full", monthly: 100},
	}
	best := selectOpenCodeUsage(results, "k-bad")
	require.NotNil(t, best)
	assert.Equal(t, "k-full", best.key)
}

func TestSelectOpenCodeUsageAllProbesFailed(t *testing.T) {
	results := []opencodeUsageResult{{key: "k", err: errors.New("unreachable")}}
	assert.Nil(t, selectOpenCodeUsage(results, "k"))
}

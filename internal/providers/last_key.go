package providers

import "sync"

// lastKeyMu guards lastKeys. The tracker is process-local on purpose: it
// describes which credential this gateway instance most recently sent on the
// wire, which the quota endpoint needs in order to report the account actually
// serving traffic instead of an arbitrary key from the rotation.
var (
	lastKeyMu sync.RWMutex
	lastKeys  = make(map[string]string)
)

// RecordKeyUse remembers the credential a provider just used for an outbound
// request. Keys and provider names stay in memory and are never logged.
func RecordKeyUse(provider, key string) {
	if provider == "" || key == "" {
		return
	}
	lastKeyMu.Lock()
	lastKeys[provider] = key
	lastKeyMu.Unlock()
}

// LastKey returns the credential most recently used by provider, or "" when
// this instance has not sent a request for it yet. The caller compares it with
// its configured keys; the credential itself is never exposed to clients.
func LastKey(provider string) string {
	lastKeyMu.RLock()
	defer lastKeyMu.RUnlock()
	return lastKeys[provider]
}

// ForgetLastKeys clears the tracker. It is intended for tests that reuse the
// process-wide registry between cases.
func ForgetLastKeys() {
	lastKeyMu.Lock()
	lastKeys = make(map[string]string)
	lastKeyMu.Unlock()
}

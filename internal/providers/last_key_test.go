package providers

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestLastKeyTracksMostRecentCredential(t *testing.T) {
	ForgetLastKeys()
	t.Cleanup(ForgetLastKeys)

	assert.Empty(t, LastKey("opencode_go"))

	RecordKeyUse("opencode_go", "k1")
	RecordKeyUse("opencode_go", "k2")
	RecordKeyUse("Opencode Go", "k3")

	assert.Equal(t, "k2", LastKey("opencode_go"))
	assert.Equal(t, "k3", LastKey("Opencode Go"))
	assert.Empty(t, LastKey("other"))

	ForgetLastKeys()
	assert.Empty(t, LastKey("opencode_go"))
}

func TestRecordKeyUseIgnoresEmptyValues(t *testing.T) {
	ForgetLastKeys()
	t.Cleanup(ForgetLastKeys)

	RecordKeyUse("", "k1")
	RecordKeyUse("opencode_go", "")
	assert.Empty(t, LastKey(""))
	assert.Empty(t, LastKey("opencode_go"))
}

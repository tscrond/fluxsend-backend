package metrics

import (
	"testing"

	promtest "github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
)

func TestVersionRetentionMetrics(t *testing.T) {
	m := New()
	m.RecordRetentionRun("live", "failed", 2, 1, 4096)
	m.SetRetentionBacklog("personal", 3, 8192)
	m.SetRetentionReleaseBacklog(1, 2048)

	assert.Equal(t, 1.0, promtest.ToFloat64(m.retentionRunsTotal.WithLabelValues("live", "failed")))
	assert.Equal(t, 2.0, promtest.ToFloat64(m.retentionVersionsTotal.WithLabelValues("live", "deleted")))
	assert.Equal(t, 1.0, promtest.ToFloat64(m.retentionVersionsTotal.WithLabelValues("live", "failed")))
	assert.Equal(t, 4096.0, promtest.ToFloat64(m.retentionReleasedBytesTotal.WithLabelValues("live")))
	assert.Equal(t, 3.0, promtest.ToFloat64(m.retentionBacklogVersions.WithLabelValues("personal")))
	assert.Equal(t, 8192.0, promtest.ToFloat64(m.retentionBacklogBytes.WithLabelValues("personal")))
	assert.Equal(t, 1.0, promtest.ToFloat64(m.retentionReleaseBacklogVersions))
	assert.Equal(t, 2048.0, promtest.ToFloat64(m.retentionReleaseBacklogBytes))
}

func TestDisabledVersionRetentionMetricsAreNoops(t *testing.T) {
	m := NewDisabled()
	m.RecordRetentionRun("dry_run", "succeeded", 1, 0, 10)
	m.SetRetentionBacklog("workspace", 1, 10)
	m.SetRetentionReleaseBacklog(1, 10)
}

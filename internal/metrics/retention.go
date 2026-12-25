package metrics

func (m *Metrics) RecordRetentionRun(mode, outcome string, deleted, failed int, releasedBytes int64) {
	if m == nil || !m.Enabled() {
		return
	}
	m.retentionRunsTotal.WithLabelValues(mode, outcome).Inc()
	m.retentionVersionsTotal.WithLabelValues(mode, "deleted").Add(float64(deleted))
	m.retentionVersionsTotal.WithLabelValues(mode, "failed").Add(float64(failed))
	if releasedBytes > 0 {
		m.retentionReleasedBytesTotal.WithLabelValues(mode).Add(float64(releasedBytes))
	}
}

func (m *Metrics) SetRetentionBacklog(scope string, versions, bytes int64) {
	if m == nil || !m.Enabled() {
		return
	}
	m.retentionBacklogVersions.WithLabelValues(scope).Set(float64(versions))
	m.retentionBacklogBytes.WithLabelValues(scope).Set(float64(bytes))
}

func (m *Metrics) SetRetentionReleaseBacklog(versions, bytes int64) {
	if m == nil || !m.Enabled() {
		return
	}
	m.retentionReleaseBacklogVersions.Set(float64(versions))
	m.retentionReleaseBacklogBytes.Set(float64(bytes))
}

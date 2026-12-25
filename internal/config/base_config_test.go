package config

import (
	"testing"
	"time"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVersionRetentionDisabledByDefaultWithLowBounds(t *testing.T) {
	v := viper.New()
	setDefaults(v)
	setBaseRuntimeRequiredValues(v)

	cfg, err := NewBaseRuntimeConfig(v)

	require.NoError(t, err)
	assert.False(t, cfg.VersionRetention.Enabled)
	assert.Equal(t, 6*time.Hour, cfg.VersionRetention.Interval)
	assert.Equal(t, 25, cfg.VersionRetention.BatchSize)
	assert.Equal(t, int64(100<<20), cfg.VersionRetention.MaxBytes)
	assert.Equal(t, time.Hour, cfg.VersionRetention.RetryDelay)
}

func TestVersionRetentionRejectsNonPositiveLimits(t *testing.T) {
	for _, key := range []string{
		"api.version_retention.interval",
		"api.version_retention.batch_size",
		"api.version_retention.max_bytes",
		"api.version_retention.retry_delay",
	} {
		t.Run(key, func(t *testing.T) {
			v := viper.New()
			setDefaults(v)
			setBaseRuntimeRequiredValues(v)
			v.Set(key, 0)
			_, err := NewBaseRuntimeConfig(v)
			require.ErrorContains(t, err, "must be positive")
		})
	}
}

func setBaseRuntimeRequiredValues(v *viper.Viper) {
	v.Set("api.db.host", "localhost")
	v.Set("api.db.user", "test")
	v.Set("api.db.password", "test")
	v.Set("api.db.name", "test")
	v.Set("api.backend_endpoint", "http://localhost:3000")
	v.Set("api.frontend_endpoint", "http://localhost:8000")
	v.Set("api.mail_from", "test@example.test")
}

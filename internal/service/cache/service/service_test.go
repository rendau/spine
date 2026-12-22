package service_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cacheSvc "github.com/rendau/spine/internal/service/cache/service"
)

func TestRedisCacheRoundTrip(t *testing.T) {
	addr := os.Getenv("TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("TEST_REDIS_ADDR is not set; skipping redis integration test")
	}

	c := cacheSvc.New(addr, 0, "")
	defer func() { _ = c.Close() }()

	ctx := context.Background()
	key := "spine:test:roundtrip"

	_, ok, err := c.Get(ctx, key+":missing")
	require.NoError(t, err)
	assert.False(t, ok)

	require.NoError(t, c.Set(ctx, key, []byte(`{"ok":true}`), 5*time.Second))

	raw, ok, err := c.Get(ctx, key)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, `{"ok":true}`, string(raw))
}

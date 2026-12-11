package core_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	appCore "github.com/rendau/spine/internal/app/core"
)

func TestWebHandlerWrap_BrotliETagSPAAndAPISplit(t *testing.T) {
	origWd, err := os.Getwd()
	require.NoError(t, err)
	repoRoot, err := filepath.Abs("../../..")
	require.NoError(t, err)
	require.NoError(t, os.Chdir(repoRoot))
	t.Cleanup(func() { _ = os.Chdir(origWd) })

	if _, statErr := os.Stat(filepath.Join(repoRoot, "web", "dist", "index.html")); statErr != nil {
		t.Skip("web/dist is not built")
	}

	apiMux := http.NewServeMux()
	apiMux.HandleFunc("/snapshot/version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version":"1"}`))
	})

	h, err := appCore.WebHandlerWrap(apiMux)
	require.NoError(t, err)

	// 1. index.html с Accept-Encoding: br -> Content-Encoding: br, Cache-Control: no-cache, ETag
	req1 := httptest.NewRequest(http.MethodGet, "/", nil)
	req1.Header.Set("Accept-Encoding", "gzip, deflate, br")
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	require.Equal(t, http.StatusOK, rec1.Code)
	assert.Equal(t, "br", rec1.Header().Get("Content-Encoding"))
	assert.Equal(t, "no-cache", rec1.Header().Get("Cache-Control"))
	etag := rec1.Header().Get("ETag")
	require.NotEmpty(t, etag)

	// 2. Повторный запрос с If-None-Match -> 304 Not Modified без тела
	req2 := httptest.NewRequest(http.MethodGet, "/", nil)
	req2.Header.Set("Accept-Encoding", "br")
	req2.Header.Set("If-None-Match", etag)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	assert.Equal(t, http.StatusNotModified, rec2.Code)
	assert.Empty(t, rec2.Body.Bytes())

	// 3. SPA маршрут /topology -> 200 OK (index.html)
	req3 := httptest.NewRequest(http.MethodGet, "/topology", nil)
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	assert.Equal(t, http.StatusOK, rec3.Code)
	assert.Contains(t, rec3.Body.String(), `<div id="app"></div>`)

	// 4. Несуществующий файл в /assets/* -> 404 (а не index.html!)
	req4 := httptest.NewRequest(http.MethodGet, "/assets/old-chunk-deadbeef.js", nil)
	rec4 := httptest.NewRecorder()
	h.ServeHTTP(rec4, req4)
	assert.Equal(t, http.StatusNotFound, rec4.Code)

	// 5. Существующий файл в /assets/* -> immutable кэш на год
	entries, err := os.ReadDir(filepath.Join(repoRoot, "web", "dist", "assets"))
	require.NoError(t, err)
	var jsAsset string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".js") {
			jsAsset = e.Name()
			break
		}
	}
	require.NotEmpty(t, jsAsset)
	req5 := httptest.NewRequest(http.MethodGet, "/assets/"+jsAsset, nil)
	req5.Header.Set("Accept-Encoding", "br")
	rec5 := httptest.NewRecorder()
	h.ServeHTTP(rec5, req5)
	assert.Equal(t, http.StatusOK, rec5.Code)
	assert.Equal(t, "br", rec5.Header().Get("Content-Encoding"))
	assert.Equal(t, "public, max-age=31536000, immutable", rec5.Header().Get("Cache-Control"))

	// 6. Запрос к /api/* уходит в api со срезанным префиксом /api
	req6 := httptest.NewRequest(http.MethodGet, "/api/snapshot/version", nil)
	rec6 := httptest.NewRecorder()
	h.ServeHTTP(rec6, req6)
	assert.Equal(t, http.StatusOK, rec6.Code)
	assert.Equal(t, `{"version":"1"}`, rec6.Body.String())
}

package core

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

const webDir = "./web"

type webFile struct {
	contentType string
	cacheCtl    string
	variants    map[string]webVariant
}

type webVariant struct {
	data []byte
	etag string
}

// WebHandlerWrap отдаёт запросы /api/* в api (без префикса /api), остальное — фронт из webDir.
// Папки нет (или в ней нет index.html, напр. исходники ./web в репо до сборки в ./web/dist) —
// проверяет также ./web/dist для локального запуска, иначе возвращает api с /api/* и без фронта.
func WebHandlerWrap(api http.Handler) (http.Handler, error) {
	dir := resolveWebDir()
	apiStripped := http.StripPrefix("/api", api)

	if dir == "" {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				apiStripped.ServeHTTP(w, r)
				return
			}
			api.ServeHTTP(w, r)
		}), nil
	}

	files, err := webLoad(dir)
	if err != nil {
		return nil, fmt.Errorf("load %s: %w", dir, err)
	}

	index, ok := files["/index.html"]
	if !ok {
		return nil, fmt.Errorf("%s/index.html not found", dir)
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			apiStripped.ServeHTTP(w, r)
			return
		}

		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return
		}

		if f, ok := files[r.URL.Path]; ok {
			webServe(w, r, f)
			return
		}

		// файла сборки нет (старая вкладка после выкатки просит прежний хэш) — 404, а не index.html
		if strings.HasPrefix(r.URL.Path, "/assets/") {
			http.NotFound(w, r)
			return
		}

		webServe(w, r, index)
	}), nil
}

// resolveWebDir выбирает папку собранного фронта:
// в Docker-образе файлы лежат в ./web (COPY ./web/dist ./web),
// а при локальном запуске из корня репозитория ./web содержит исходники Vite, а сборка лежит в ./web/dist.
func resolveWebDir() string {
	if st, err := os.Stat(filepath.Join(webDir, "dist", "index.html")); err == nil && !st.IsDir() {
		return filepath.Join(webDir, "dist")
	}
	if st, err := os.Stat(filepath.Join(webDir, "index.html")); err == nil && !st.IsDir() {
		if _, srcErr := os.Stat(filepath.Join(webDir, "package.json")); errors.Is(srcErr, fs.ErrNotExist) {
			return webDir
		}
	}
	return ""
}

func webLoad(dir string) (map[string]*webFile, error) {
	files := map[string]*webFile{}

	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}

		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		urlPath := "/" + filepath.ToSlash(rel)

		encoding := ""
		if orig, ok := strings.CutSuffix(urlPath, ".br"); ok {
			urlPath, encoding = orig, "br"
		} else if orig, ok = strings.CutSuffix(urlPath, ".gz"); ok {
			urlPath, encoding = orig, "gzip"
		}

		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}

		f := files[urlPath]
		if f == nil {
			f = &webFile{
				contentType: mime.TypeByExtension(path.Ext(urlPath)),
				cacheCtl:    "no-cache",
				variants:    map[string]webVariant{},
			}
			if strings.HasPrefix(urlPath, "/assets/") {
				f.cacheCtl = "public, max-age=31536000, immutable"
			}
			files[urlPath] = f
		}

		sum := sha256.Sum256(data)
		f.variants[encoding] = webVariant{
			data: data,
			etag: `"` + hex.EncodeToString(sum[:16]) + `"`,
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	for p, f := range files {
		if _, ok := f.variants[""]; !ok {
			return nil, fmt.Errorf("%s: only compressed variants, original not found", p)
		}
	}

	return files, nil
}

func webServe(w http.ResponseWriter, r *http.Request, f *webFile) {
	encoding := webPickEncoding(r.Header.Get("Accept-Encoding"), f)
	v := f.variants[encoding]

	h := w.Header()
	h.Set("Cache-Control", f.cacheCtl)
	h.Set("ETag", v.etag)
	h.Add("Vary", "Accept-Encoding")
	if f.contentType != "" {
		h.Set("Content-Type", f.contentType)
	}
	if encoding != "" {
		h.Set("Content-Encoding", encoding)
	}

	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(v.data))
}

func webPickEncoding(accept string, f *webFile) string {
	for _, enc := range []string{"br", "gzip"} {
		if _, ok := f.variants[enc]; !ok {
			continue
		}
		for part := range strings.SplitSeq(accept, ",") {
			name, _, _ := strings.Cut(part, ";")
			if strings.TrimSpace(name) == enc {
				return enc
			}
		}
	}
	return ""
}

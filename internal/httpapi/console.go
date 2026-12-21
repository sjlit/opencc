package httpapi

import (
	"bytes"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"
)

// consoleHandler serves the embedded SPA under /console/. Static files are
// served as-is (hashed assets under static/ are immutable); unknown paths
// fall back to index.html so client-side routes survive a page refresh.
func consoleHandler(assets fs.FS) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", consoleContentSecurityPolicy)
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")

		raw := strings.TrimPrefix(r.URL.Path, "/console/")
		for _, segment := range strings.Split(raw, "/") {
			if segment == ".." {
				http.NotFound(w, r)
				return
			}
		}
		rel := strings.TrimPrefix(path.Clean("/"+raw), "/")

		if rel != "" {
			if data, ok := readConsoleAsset(assets, rel); ok {
				setConsoleCacheHeaders(w, rel)
				http.ServeContent(w, r, path.Base(rel), time.Time{}, bytes.NewReader(data))
				return
			}
			// Missing hashed assets or files with an extension must not
			// silently return an HTML page.
			if strings.HasPrefix(rel, "static/") || path.Ext(rel) != "" {
				http.NotFound(w, r)
				return
			}
		}

		data, ok := readConsoleAsset(assets, "index.html")
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeContent(w, r, "index.html", time.Time{}, bytes.NewReader(data))
	})
}

func readConsoleAsset(assets fs.FS, name string) ([]byte, bool) {
	if !fs.ValidPath(name) {
		return nil, false
	}
	info, err := fs.Stat(assets, name)
	if err != nil || info.IsDir() {
		return nil, false
	}
	data, err := fs.ReadFile(assets, name)
	if err != nil {
		return nil, false
	}
	return data, true
}

func setConsoleCacheHeaders(w http.ResponseWriter, rel string) {
	if strings.HasPrefix(rel, "static/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
}

const consoleContentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:; media-src 'self' blob:; connect-src 'self' ws: wss:; object-src 'none'; base-uri 'self'; frame-ancestors 'none'; form-action 'self'"

func redirectToConsole(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/console/", http.StatusFound)
}

package auth

import (
	"crypto/subtle"
	"encoding/json"
	"net/http"
)

const HeaderAPIKey = "X-API-Key"

// APIKey 对 /api 路由做简单 API Key 鉴权。
// key 为空时放行，便于本地开发；生产必须配置。
func APIKey(key string, next http.Handler) http.Handler {
	if key == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := r.Header.Get(HeaderAPIKey)
		if subtle.ConstantTimeCompare([]byte(got), []byte(key)) != 1 {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"code":       "UNAUTHORIZED",
				"message":    "invalid api key",
				"request_id": r.Header.Get("X-Request-ID"),
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}

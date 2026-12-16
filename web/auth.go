package web

import (
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
)

// BasicAuth 为 next 增加 HTTP Basic 认证。
// username 或 password 为空时不做校验, 直接返回 next。
// 认证失败返回 401 和 WWW-Authenticate: Basic, 浏览器会弹出登录框并缓存凭据。
func BasicAuth(next http.Handler, username, password string) http.Handler {
	if username == "" || password == "" {
		return next
	}

	expectedUser := sha256.Sum256([]byte(username))
	expectedPass := sha256.Sum256([]byte(password))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		userHash := sha256.Sum256([]byte(user))
		passHash := sha256.Sum256([]byte(pass))
		if !ok ||
			subtle.ConstantTimeCompare(userHash[:], expectedUser[:]) != 1 ||
			subtle.ConstantTimeCompare(passHash[:], expectedPass[:]) != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="Binance Spot Dashboard", charset="UTF-8"`)
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

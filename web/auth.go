package web

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	authCookieName = "binance_spot_auth"
	authCookieTTL  = 30 * 24 * time.Hour
)

// BasicAuth 为 next 增加 HTTP Basic 认证。
// username 或 password 为空时不做校验, 直接返回 next。
// 认证失败返回 401 和 WWW-Authenticate: Basic, 浏览器会弹出登录框并缓存凭据。
// Basic 认证成功后同时下发签名 HttpOnly Cookie: iOS 浏览器不会复用 Basic 凭据
// 完成 WebSocket 握手或新页面导航, 通过 Cookie 可避免重复弹框。
func BasicAuth(next http.Handler, username, password string) http.Handler {
	if username == "" || password == "" {
		return next
	}

	expectedUser := sha256.Sum256([]byte(username))
	expectedPass := sha256.Sum256([]byte(password))
	cookieKey := deriveCookieKey(username, password)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		now := time.Now()
		if validAuthCookie(r, cookieKey, username, now) {
			next.ServeHTTP(w, r)
			return
		}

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

		issueAuthCookie(w, r, cookieKey, username, now)
		next.ServeHTTP(w, r)
	})
}

func deriveCookieKey(username, password string) []byte {
	h := sha256.New()
	h.Write([]byte("binance-spot-auth-cookie-v1"))
	h.Write([]byte{0})
	h.Write([]byte(username))
	h.Write([]byte{0})
	h.Write([]byte(password))
	return h.Sum(nil)
}

func signAuthCookie(key []byte, username string, expires int64) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("v1"))
	mac.Write([]byte{0})
	mac.Write([]byte(username))
	mac.Write([]byte{0})
	mac.Write([]byte(strconv.FormatInt(expires, 10)))
	return hex.EncodeToString(mac.Sum(nil))
}

func validAuthCookie(r *http.Request, key []byte, username string, now time.Time) bool {
	cookie, err := r.Cookie(authCookieName)
	if err != nil || cookie.Value == "" {
		return false
	}
	expiresPart, sig, ok := strings.Cut(cookie.Value, ".")
	if !ok || expiresPart == "" || sig == "" {
		return false
	}
	expires, err := strconv.ParseInt(expiresPart, 10, 64)
	if err != nil || now.Unix() >= expires {
		return false
	}
	expected := signAuthCookie(key, username, expires)
	return subtle.ConstantTimeCompare([]byte(sig), []byte(expected)) == 1
}

func issueAuthCookie(w http.ResponseWriter, r *http.Request, key []byte, username string, now time.Time) {
	expiresAt := now.Add(authCookieTTL)
	expires := expiresAt.Unix()
	http.SetCookie(w, &http.Cookie{
		Name:     authCookieName,
		Value:    strconv.FormatInt(expires, 10) + "." + signAuthCookie(key, username, expires),
		Path:     "/",
		Expires:  expiresAt,
		MaxAge:   int(authCookieTTL / time.Second),
		HttpOnly: true,
		Secure:   isHTTPSRequest(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func isHTTPSRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	proto := r.Header.Get("X-Forwarded-Proto")
	if i := strings.IndexByte(proto, ','); i >= 0 {
		proto = proto[:i]
	}
	return strings.EqualFold(strings.TrimSpace(proto), "https")
}

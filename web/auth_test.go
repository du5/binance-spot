package web

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestBasicAuth(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	handler := BasicAuth(next, "admin", "s3cret")

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("no credentials status = %d, want 401", recorder.Code)
	}
	if challenge := recorder.Header().Get("WWW-Authenticate"); !strings.HasPrefix(challenge, "Basic ") {
		t.Fatalf("WWW-Authenticate = %q, want Basic challenge", challenge)
	}
	if cookies := recorder.Result().Cookies(); len(cookies) != 0 {
		t.Fatalf("unauthorized response set cookies: %v", cookies)
	}

	recorder = httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.SetBasicAuth("admin", "wrong")
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password status = %d, want 401", recorder.Code)
	}

	recorder = httptest.NewRecorder()
	request = httptest.NewRequest(http.MethodGet, "/", nil)
	request.SetBasicAuth("admin", "s3cret")
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("valid credentials status = %d, want 200", recorder.Code)
	}
	cookies := recorder.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("cookies = %d, want 1 auth cookie", len(cookies))
	}
	cookie := cookies[0]
	if cookie.Name != authCookieName || !cookie.HttpOnly || cookie.Path != "/" ||
		cookie.SameSite != http.SameSiteLaxMode || cookie.Secure || cookie.MaxAge <= 0 {
		t.Fatalf("unexpected auth cookie: %+v", cookie)
	}
}

func TestBasicAuthCookieReuse(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	handler := BasicAuth(next, "admin", "s3cret")

	login := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.SetBasicAuth("admin", "s3cret")
	handler.ServeHTTP(login, request)
	if login.Code != http.StatusOK {
		t.Fatalf("login status = %d, want 200", login.Code)
	}
	cookies := login.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("login cookies = %d, want 1", len(cookies))
	}
	authCookie := cookies[0]

	// 仅携带 Cookie (模拟 iOS 点击 /kline 或 /ws 握手) 应通过认证。
	recorder := httptest.NewRecorder()
	request = httptest.NewRequest(http.MethodGet, "/kline", nil)
	request.AddCookie(authCookie)
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("cookie-only status = %d, want 200", recorder.Code)
	}
	if setCookies := recorder.Result().Cookies(); len(setCookies) != 0 {
		t.Fatalf("cookie reuse should not reissue cookie, got %v", setCookies)
	}

	// 被篡改的 Cookie 必须拒绝。
	tampered := *authCookie
	if strings.HasSuffix(tampered.Value, "0") {
		tampered.Value = tampered.Value[:len(tampered.Value)-1] + "1"
	} else {
		tampered.Value = tampered.Value[:len(tampered.Value)-1] + "0"
	}
	recorder = httptest.NewRecorder()
	request = httptest.NewRequest(http.MethodGet, "/kline", nil)
	request.AddCookie(&tampered)
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("tampered cookie status = %d, want 401", recorder.Code)
	}

	// 过期 Cookie 必须拒绝。
	key := deriveCookieKey("admin", "s3cret")
	expiredAt := time.Now().Add(-time.Second).Unix()
	expired := &http.Cookie{
		Name:  authCookieName,
		Value: strconv.FormatInt(expiredAt, 10) + "." + signAuthCookie(key, "admin", expiredAt),
	}
	recorder = httptest.NewRecorder()
	request = httptest.NewRequest(http.MethodGet, "/kline", nil)
	request.AddCookie(expired)
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("expired cookie status = %d, want 401", recorder.Code)
	}

	// 由其他密码签发的 Cookie 必须拒绝。
	otherKey := deriveCookieKey("admin", "other")
	future := time.Now().Add(time.Hour).Unix()
	other := &http.Cookie{
		Name:  authCookieName,
		Value: strconv.FormatInt(future, 10) + "." + signAuthCookie(otherKey, "admin", future),
	}
	recorder = httptest.NewRecorder()
	request = httptest.NewRequest(http.MethodGet, "/kline", nil)
	request.AddCookie(other)
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("foreign cookie status = %d, want 401", recorder.Code)
	}

	// 无效 Cookie 但 Basic 凭据有效时应重新通过并发新 Cookie。
	recorder = httptest.NewRecorder()
	request = httptest.NewRequest(http.MethodGet, "/kline", nil)
	request.AddCookie(&tampered)
	request.SetBasicAuth("admin", "s3cret")
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("bad cookie + basic status = %d, want 200", recorder.Code)
	}
	if setCookies := recorder.Result().Cookies(); len(setCookies) != 1 {
		t.Fatalf("reissued cookies = %d, want 1", len(setCookies))
	}
}

func TestBasicAuthCookieSecureBehindProxy(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	handler := BasicAuth(next, "admin", "s3cret")

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.Header.Set("X-Forwarded-Proto", "https, http")
	request.SetBasicAuth("admin", "s3cret")
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", recorder.Code)
	}
	cookies := recorder.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].Secure {
		t.Fatalf("cookies = %+v, want one Secure cookie", cookies)
	}
}

func TestBasicAuthDisabledWithoutCredentials(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	handler := BasicAuth(next, "", "")

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 when auth is not configured", recorder.Code)
	}
}

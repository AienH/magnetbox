package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"magnetbox/internal/apperr"
	"magnetbox/internal/logging"
)

type ctxKey int

const (
	ctxKeyRequestID ctxKey = iota
	ctxKeyUsername
)

// cookieName holds the opaque session token; it is httpOnly and never exposed to scripts.
const cookieName = "mb_session"

// requestID assigns or propagates an X-Request-Id and puts it into the context and log.
func (s *Server) requestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimSpace(r.Header.Get("X-Request-Id"))
		if id == "" || len(id) > 64 || !isTokenLike(id) {
			id = newRequestID()
		}
		w.Header().Set("X-Request-Id", id)
		ctx := logging.WithRequestID(r.Context(), id)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// accessLog records one line per request with the request ID, status and duration.
func (s *Server) accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)
		path := r.URL.Path
		level := slog.LevelInfo
		if strings.HasPrefix(path, "/api/health") || strings.HasPrefix(path, "/api/ready") ||
			(!strings.HasPrefix(path, "/api/") && !strings.HasPrefix(path, "/internal/")) {
			level = slog.LevelDebug
		}
		s.log.Log(r.Context(), level, "http request",
			"requestId", logging.RequestID(r.Context()), "method", r.Method, "path", path,
			"status", sw.status, "bytes", sw.bytes, "remote", remoteIP(r), "durationMs", time.Since(start).Milliseconds())
	})
}

// recoverer converts panics into opaque 500 responses and logs the stack.
func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				if rec == http.ErrAbortHandler {
					panic(rec)
				}
				s.log.Error("panic recovered", "requestId", logging.RequestID(r.Context()), "method", r.Method,
					"path", r.URL.Path, "panic", rec, "stack", string(debug.Stack()))
				if sw, ok := w.(*statusWriter); ok && sw.status != 0 {
					return // headers already sent: nothing more we can do for this response
				}
				s.respondError(w, r, apperr.Internal("panic", "服务内部错误"))
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// securityHeaders sets conservative browser headers for every response.
func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; "+
			"img-src 'self' data: blob:; media-src 'self' blob:; connect-src 'self' ws: wss:; "+
			"font-src 'self' data:; worker-src 'self' blob:; frame-ancestors 'none'; base-uri 'self'; form-action 'self'")
		next.ServeHTTP(w, r)
	})
}

// cors handles explicit cross-origin deployments; when no origins are configured
// the frontend is same-origin and no CORS headers are emitted.
func (s *Server) cors(next http.Handler) http.Handler {
	allowed := map[string]bool{}
	for _, o := range s.cfg.CorsOrigins {
		allowed[strings.TrimRight(o, "/")] = true
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := strings.TrimRight(r.Header.Get("Origin"), "/")
		if origin != "" && allowed[origin] {
			h := w.Header()
			h.Set("Access-Control-Allow-Origin", origin)
			h.Set("Access-Control-Allow-Credentials", "true")
			h.Set("Vary", "Origin")
			if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
				h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
				h.Set("Access-Control-Allow-Headers", "Content-Type, X-Requested-With, X-Request-Id, Range")
				h.Set("Access-Control-Max-Age", "600")
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// requireAuth rejects unauthenticated API calls. With AllowNoAuth every request is accepted.
func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.AllowNoAuth {
			username, _ := s.settings.Credentials()
			next.ServeHTTP(w, r.WithContext(contextWithUsername(r.Context(), username)))
			return
		}
		cookie, err := r.Cookie(cookieName)
		if err != nil || cookie.Value == "" {
			s.respondError(w, r, apperr.Unauthorized("unauthenticated", "请先登录"))
			return
		}
		sess, err := s.st.GetSession(r.Context(), hashToken(cookie.Value))
		if err != nil {
			clearSessionCookie(w, r)
			s.respondError(w, r, apperr.Unauthorized("session_expired", "登录已过期，请重新登录"))
			return
		}
		// Sliding expiry: refresh as long as the client keeps using the app.
		expires := time.Now().Add(s.cfg.SessionTTL)
		if sess.ExpiresAt.Sub(time.Now()) < s.cfg.SessionTTL/2 {
			if err := s.st.TouchSession(r.Context(), hashToken(cookie.Value), expires); err == nil {
				setSessionCookie(w, r, cookie.Value, expires)
			}
		}
		next.ServeHTTP(w, r.WithContext(contextWithUsername(r.Context(), sess.Username)))
	})
}

// requireLoopback only admits connections from the machine itself (ffmpeg/ffprobe fetch loop).
func (s *Server) requireLoopback(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := net.ParseIP(remoteIP(r))
		if ip == nil || !ip.IsLoopback() {
			s.respondError(w, r, apperr.Forbidden("loopback_only", "forbidden"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// sameOriginOnly is the WebSocket origin check: the Host header must match the Origin host,
// or the origin must be explicitly allowed through CORS configuration.
func (s *Server) sameOriginOnly(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	if strings.EqualFold(u.Host, r.Host) {
		return true
	}
	for _, o := range s.cfg.CorsOrigins {
		if strings.TrimRight(o, "/") == strings.TrimRight(origin, "/") {
			return true
		}
	}
	return false
}

func contextWithUsername(ctx context.Context, username string) context.Context {
	return context.WithValue(ctx, ctxKeyUsername, username)
}

func requestUsername(r *http.Request) string {
	v, _ := r.Context().Value(ctxKeyUsername).(string)
	return v
}

func remoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func newRequestID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func isTokenLike(s string) bool {
	for _, c := range s {
		if !(c == '-' || c == '_' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return false
		}
	}
	return true
}

func newSessionToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand unavailable: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// isSecureRequest honours TLS termination by a reverse proxy.
func isSecureRequest(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, value string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: value, Path: "/", Expires: expires, MaxAge: int(time.Until(expires).Seconds()),
		HttpOnly: true, Secure: isSecureRequest(r), SameSite: http.SameSiteStrictMode,
	})
}

func clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true,
		Secure: isSecureRequest(r), SameSite: http.SameSiteStrictMode,
	})
}

// loginLimiter is a per-IP token bucket protecting the password check.
type loginLimiter struct {
	mu      sync.Mutex
	entries map[string]*loginEntry
}

type loginEntry struct {
	limiter *rate.Limiter
	last    time.Time
}

func newLoginLimiter() *loginLimiter { return &loginLimiter{entries: make(map[string]*loginEntry)} }

// allow reports whether an attempt from ip is permitted; retryAfter is set when it is not.
func (l *loginLimiter) allow(ip string) (ok bool, retryAfter time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if len(l.entries) > 10000 {
		for k, e := range l.entries {
			if now.Sub(e.last) > 10*time.Minute {
				delete(l.entries, k)
			}
		}
	}
	e, ok2 := l.entries[ip]
	if !ok2 {
		e = &loginEntry{limiter: rate.NewLimiter(rate.Every(12*time.Second), 5)}
		l.entries[ip] = e
	}
	e.last = now
	if !e.limiter.Allow() {
		res := e.limiter.Reserve()
		return false, res.Delay()
	}
	return true, 0
}

func (s *Server) handleTooManyAttempts(w http.ResponseWriter, r *http.Request, retryAfter time.Duration) {
	secs := int(retryAfter.Seconds()) + 1
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	s.respondError(w, r, apperr.RateLimited("too_many_attempts", "尝试次数过多，请稍后再试"))
}

// verifyPassword compares the presented password in constant time.
func verifyPassword(expected, presented string) bool {
	a := sha256.Sum256([]byte(expected))
	b := sha256.Sum256([]byte(presented))
	return subtle.ConstantTimeCompare(a[:], b[:]) == 1
}

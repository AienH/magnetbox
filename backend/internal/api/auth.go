package api

import (
	"net/http"
	"time"

	"magnetbox/internal/apperr"
	"magnetbox/internal/logging"
)

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type loginResponse struct {
	Username  string `json:"username"`
	ExpiresIn int    `json:"expiresIn"`
}

type meResponse struct {
	Authenticated bool   `json:"authenticated"`
	Username      string `json:"username"`
	NoAuth        bool   `json:"noAuth"`
}

// handleLogin exchanges credentials for an httpOnly session cookie. Login attempts are
// rate limited per IP and failures are answered with a uniform message after a fixed delay.
func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	defer drainAndClose(r)
	if s.cfg.AllowNoAuth {
		s.respondError(w, r, apperr.BadRequest("auth_disabled", "当前配置未启用登录"))
		return
	}
	if ok, retry := s.limiter.allow(remoteIP(r)); !ok {
		s.handleTooManyAttempts(w, r, retry)
		return
	}
	var req loginRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.respondError(w, r, err)
		return
	}
	if req.Username == "" || req.Password == "" || len(req.Password) > 1024 {
		s.respondError(w, r, apperr.BadRequest("credentials_required", "请输入用户名和密码"))
		return
	}
	username, password := s.settings.Credentials()
	if req.Username != username || !verifyPassword(password, req.Password) {
		time.Sleep(300 * time.Millisecond)
		s.log.Warn("login failed", "requestId", logging.RequestID(r.Context()), "remote", remoteIP(r))
		s.respondError(w, r, apperr.Unauthorized("bad_credentials", "用户名或密码错误"))
		return
	}
	token := newSessionToken()
	expires := time.Now().Add(s.cfg.SessionTTL)
	if err := s.st.CreateSession(r.Context(), hashToken(token), username, expires); err != nil {
		s.respondError(w, r, apperr.Internal("session_store", "创建会话失败").WithCause(err))
		return
	}
	_, _ = s.st.DeleteExpiredSessions(r.Context())
	setSessionCookie(w, r, token, expires)
	s.log.Info("login", "requestId", logging.RequestID(r.Context()), "remote", remoteIP(r), "username", username)
	writeJSON(w, http.StatusOK, loginResponse{Username: username, ExpiresIn: int(s.cfg.SessionTTL.Seconds())})
}

// handleLogout revokes the server-side session and clears the cookie.
func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(cookieName); err == nil && cookie.Value != "" {
		_ = s.st.DeleteSession(r.Context(), hashToken(cookie.Value))
	}
	clearSessionCookie(w, r)
	w.WriteHeader(http.StatusNoContent)
}

// handleMe tells the frontend whether it is signed in and whether auth is disabled.
func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	username, _ := s.settings.Credentials()
	if s.cfg.AllowNoAuth {
		writeJSON(w, http.StatusOK, meResponse{Authenticated: true, Username: username, NoAuth: true})
		return
	}
	cookie, err := r.Cookie(cookieName)
	if err != nil || cookie.Value == "" {
		writeJSON(w, http.StatusOK, meResponse{Authenticated: false})
		return
	}
	if _, err := s.st.GetSession(r.Context(), hashToken(cookie.Value)); err != nil {
		writeJSON(w, http.StatusOK, meResponse{Authenticated: false})
		return
	}
	writeJSON(w, http.StatusOK, meResponse{Authenticated: true, Username: username})
}

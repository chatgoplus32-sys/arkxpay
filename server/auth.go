package server

import (
	"context"
	"net/http"
	"net/mail"
	"strings"
	"time"
)

type ctxKey string

const ctxUser ctxKey = "user"

func userFrom(r *http.Request) *User {
	u, _ := r.Context().Value(ctxUser).(*User)
	return u
}

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func validEmail(email string) bool {
	_, err := mail.ParseAddress(email)
	return err == nil && strings.Contains(email, "@")
}

type registerRequest struct {
	Name         string `json:"name"`
	BusinessName string `json:"business_name"`
	Email        string `json:"email"`
	Password     string `json:"password"`
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	var req registerRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	req.Email = normalizeEmail(req.Email)
	if !validEmail(req.Email) {
		writeErr(w, errJSON(422, "invalid_email", "email tidak valid"))
		return
	}
	if len(req.Password) < 8 {
		writeErr(w, errJSON(422, "weak_password", "password minimal 8 karakter"))
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		writeErr(w, errJSON(422, "invalid_name", "nama wajib diisi"))
		return
	}

	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	if s.store.db.userByEmail(req.Email) != nil {
		writeErr(w, errJSON(409, "email_taken", "email sudah terdaftar"))
		return
	}
	user := &User{
		ID: newID("usr_"), Name: strings.TrimSpace(req.Name),
		BusinessName: strings.TrimSpace(req.BusinessName),
		Email:        req.Email, PasswordHash: hashPassword(req.Password),
		CreatedAt: s.now(),
	}
	s.store.db.Users = append(s.store.db.Users, user)
	token, err := s.createSessionLocked(user.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	if err := s.store.saveLocked(); err != nil {
		writeErr(w, err)
		return
	}
	s.setSessionCookie(w, token)
	writeJSON(w, http.StatusCreated, map[string]any{"user": publicUser(user), "token": token})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	user := s.store.db.userByEmail(normalizeEmail(req.Email))
	// Pesan sama untuk email tak dikenal & password salah.
	if user == nil || !verifyPassword(req.Password, user.PasswordHash) {
		writeErr(w, errJSON(401, "invalid_credentials", "email atau password salah"))
		return
	}
	token, err := s.createSessionLocked(user.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	if err := s.store.saveLocked(); err != nil {
		writeErr(w, err)
		return
	}
	s.setSessionCookie(w, token)
	writeJSON(w, http.StatusOK, map[string]any{"user": publicUser(user), "token": token})
}

func (s *Server) createSessionLocked(userID string) (string, error) {
	token := "ark_sess_" + randomHex(32)
	s.store.db.Sessions = append(s.store.db.Sessions, &AuthSession{
		TokenHash: sha256Hex(token), UserID: userID,
		CreatedAt: s.now(), ExpiresAt: s.now().Add(s.cfg.SessionTTL),
	})
	return token, nil
}

func (s *Server) setSessionCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name: "arkxpay_session", Value: token, Path: "/",
		HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Expires: s.now().Add(s.cfg.SessionTTL),
	})
}

func (s *Server) sessionToken(r *http.Request) string {
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		return strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
	}
	if c, err := r.Cookie("arkxpay_session"); err == nil {
		return c.Value
	}
	return ""
}

// requireUser: autentikasi sesi dashboard (cookie HttpOnly atau Bearer).
func (s *Server) requireUser(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := s.sessionToken(r)
		if token == "" {
			writeErr(w, errJSON(401, "unauthorized", "silakan masuk terlebih dahulu"))
			return
		}
		s.store.mu.Lock()
		var user *User
		hash := sha256Hex(token)
		for _, sess := range s.store.db.Sessions {
			if sess.TokenHash == hash && s.now().Before(sess.ExpiresAt) {
				user = s.store.db.userByID(sess.UserID)
				break
			}
		}
		s.store.mu.Unlock()
		if user == nil {
			writeErr(w, errJSON(401, "unauthorized", "sesi tidak valid atau kedaluwarsa"))
			return
		}
		ctx := context.WithValue(r.Context(), ctxUser, user)
		next(w, r.WithContext(ctx))
	}
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	token := s.sessionToken(r)
	s.store.mu.Lock()
	hash := sha256Hex(token)
	kept := s.store.db.Sessions[:0]
	for _, sess := range s.store.db.Sessions {
		if sess.TokenHash != hash {
			kept = append(kept, sess)
		}
	}
	s.store.db.Sessions = kept
	_ = s.store.saveLocked()
	s.store.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: "arkxpay_session", Value: "", Path: "/", HttpOnly: true, MaxAge: -1})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func publicUser(u *User) map[string]any {
	return map[string]any{
		"id": u.ID, "name": u.Name, "business_name": u.BusinessName,
		"email": u.Email, "balance": u.Balance, "created_at": u.CreatedAt,
	}
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"user": publicUser(userFrom(r))})
}

func (s *Server) handleUpdateMe(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name         *string `json:"name"`
		BusinessName *string `json:"business_name"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	user := s.store.db.userByID(userFrom(r).ID)
	if req.Name != nil && strings.TrimSpace(*req.Name) != "" {
		user.Name = strings.TrimSpace(*req.Name)
	}
	if req.BusinessName != nil {
		user.BusinessName = strings.TrimSpace(*req.BusinessName)
	}
	if err := s.store.saveLocked(); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": publicUser(user)})
}

// requireAPIKey: autentikasi integrasi (header X-API-Key atau Bearer),
// dengan rate limit per kunci.
func (s *Server) requireAPIKey(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("X-API-Key")
		if key == "" {
			if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
				key = strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
			}
		}
		if key == "" {
			writeErr(w, errJSON(401, "unauthorized", "API key wajib disertakan (X-API-Key)"))
			return
		}
		s.store.mu.Lock()
		var found *APIKey
		hash := sha256Hex(key)
		for _, k := range s.store.db.APIKeys {
			if k.KeyHash == hash && k.RevokedAt == nil {
				found = k
				break
			}
		}
		var user *User
		if found != nil {
			now := s.now()
			found.LastUsedAt = &now
			user = s.store.db.userByID(found.UserID)
			_ = s.store.saveLocked()
		}
		s.store.mu.Unlock()
		if found == nil || user == nil {
			writeErr(w, errJSON(401, "unauthorized", "API key tidak valid"))
			return
		}
		if !s.allowRate(found.ID) {
			writeErr(w, errJSON(429, "rate_limited", "terlalu banyak request; coba lagi sebentar"))
			return
		}
		ctx := context.WithValue(r.Context(), ctxUser, user)
		next(w, r.WithContext(ctx))
	}
}

func (s *Server) allowRate(keyID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	cutoff := now.Add(-time.Minute)
	hits := s.rateHits[keyID][:0]
	for _, t := range s.rateHits[keyID] {
		if t.After(cutoff) {
			hits = append(hits, t)
		}
	}
	if len(hits) >= s.cfg.RateLimitPerMinute {
		s.rateHits[keyID] = hits
		return false
	}
	s.rateHits[keyID] = append(hits, now)
	return true
}

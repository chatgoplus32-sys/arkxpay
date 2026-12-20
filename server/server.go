package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type Server struct {
	cfg   Config
	store *store
	key   []byte // kunci enkripsi sesi detektor
	mux   *http.ServeMux

	mu            sync.Mutex
	pending       map[string]*pendingLink // userID|provider -> tantangan OTP
	rateHits      map[string][]time.Time  // apiKeyID -> waktu request
	webhookClient *http.Client

	stopOnce sync.Once
	stopCh   chan struct{}
	wg       sync.WaitGroup
}

func New(cfg Config) (*Server, error) {
	cfg.applyDefaults()
	st, err := openStore(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	key, err := loadEncryptionKey(cfg)
	if err != nil {
		return nil, err
	}
	s := &Server{
		cfg: cfg, store: st, key: key,
		pending:       make(map[string]*pendingLink),
		rateHits:      make(map[string][]time.Time),
		stopCh:        make(chan struct{}),
		webhookClient: &http.Client{Timeout: cfg.WebhookTimeout},
	}
	s.routes()
	return s, nil
}

func loadEncryptionKey(cfg Config) ([]byte, error) {
	if cfg.EncryptionKey != "" {
		return deriveKey(cfg.EncryptionKey), nil
	}
	path := filepath.Join(cfg.DataDir, "encryption.key")
	if data, err := os.ReadFile(path); err == nil && len(strings.TrimSpace(string(data))) > 0 {
		return deriveKey(strings.TrimSpace(string(data))), nil
	}
	material := randomHex(32)
	if err := os.WriteFile(path, []byte(material), 0o600); err != nil {
		return nil, fmt.Errorf("simpan kunci enkripsi: %w", err)
	}
	return deriveKey(material), nil
}

func (s *Server) Handler() http.Handler { return s.cors(s.mux) }

// Start menjalankan sweeper kedaluwarsa + polling detektor di background.
func (s *Server) Start() {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		t := time.NewTicker(20 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-s.stopCh:
				return
			case <-t.C:
				s.expireDue()
			}
		}
	}()
	if s.cfg.DetectorPollInterval > 0 {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			t := time.NewTicker(s.cfg.DetectorPollInterval)
			defer t.Stop()
			for {
				select {
				case <-s.stopCh:
					return
				case <-t.C:
					s.pollAllDetectors(context.Background())
				}
			}
		}()
	}
}

func (s *Server) Close() {
	s.stopOnce.Do(func() { close(s.stopCh) })
	s.wg.Wait()
}

func (s *Server) ListenAndServe() error {
	s.Start()
	defer s.Close()
	srv := &http.Server{
		Addr:              s.cfg.Addr,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Printf("ARKXPAY backend mendengarkan di %s (data: %s, dev: %v)", s.cfg.Addr, s.cfg.DataDir, s.cfg.DevMode)
	return srv.ListenAndServe()
}

func (s *Server) routes() {
	m := http.NewServeMux()
	s.mux = m

	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "service": "arkxpay"})
	})
	m.HandleFunc("GET /pay/{id}", s.handleCheckout)
	m.HandleFunc("GET /pay/{id}/qr.png", s.handleCheckoutQR)

	// Auth merchant
	m.HandleFunc("POST /api/auth/register", s.handleRegister)
	m.HandleFunc("POST /api/auth/login", s.handleLogin)
	m.HandleFunc("POST /api/auth/logout", s.requireUser(s.handleLogout))
	m.HandleFunc("GET /api/auth/me", s.requireUser(s.handleMe))
	m.HandleFunc("PATCH /api/auth/me", s.requireUser(s.handleUpdateMe))

	// Dashboard
	m.HandleFunc("GET /api/dashboard/summary", s.requireUser(s.handleSummary))

	// QRIS Saya
	m.HandleFunc("GET /api/qris", s.requireUser(s.handleListQRIS))
	m.HandleFunc("POST /api/qris", s.requireUser(s.handleCreateQRIS))
	m.HandleFunc("GET /api/qris/{id}", s.requireUser(s.handleGetQRIS))
	m.HandleFunc("PATCH /api/qris/{id}", s.requireUser(s.handleUpdateQRIS))
	m.HandleFunc("DELETE /api/qris/{id}", s.requireUser(s.handleDeleteQRIS))

	// Transaksi (dashboard: sesi; integrasi: API key — lihat /api/v1)
	m.HandleFunc("GET /api/transactions", s.requireUser(s.handleListTransactions))
	m.HandleFunc("POST /api/transactions", s.requireUser(s.handleCreateTransactionDashboard))
	m.HandleFunc("GET /api/transactions/export.csv", s.requireUser(s.handleExportCSV))
	m.HandleFunc("GET /api/transactions/{id}", s.requireUser(s.handleGetTransaction))
	m.HandleFunc("POST /api/transactions/{id}/cancel", s.requireUser(s.handleCancelTransaction))
	m.HandleFunc("POST /api/transactions/{id}/resend-webhook", s.requireUser(s.handleResendWebhook))
	m.HandleFunc("GET /api/mutations", s.requireUser(s.handleListMutations))

	// API key & webhook
	m.HandleFunc("GET /api/api-keys", s.requireUser(s.handleListAPIKeys))
	m.HandleFunc("POST /api/api-keys", s.requireUser(s.handleCreateAPIKey))
	m.HandleFunc("DELETE /api/api-keys/{id}", s.requireUser(s.handleRevokeAPIKey))
	m.HandleFunc("GET /api/webhook", s.requireUser(s.handleGetWebhook))
	m.HandleFunc("PUT /api/webhook", s.requireUser(s.handlePutWebhook))
	m.HandleFunc("POST /api/webhook/test", s.requireUser(s.handleTestWebhook))
	m.HandleFunc("POST /api/webhook/rotate-secret", s.requireUser(s.handleRotateWebhookSecret))
	m.HandleFunc("POST /api/webhook/reveal-secret", s.requireUser(s.handleRevealWebhookSecret))
	m.HandleFunc("GET /api/webhook/logs", s.requireUser(s.handleWebhookLogs))

	// Saldo & langganan
	m.HandleFunc("GET /api/balance", s.requireUser(s.handleBalance))
	m.HandleFunc("POST /api/balance/topup", s.requireUser(s.handleTopup))
	m.HandleFunc("GET /api/subscription", s.requireUser(s.handleGetSubscription))
	m.HandleFunc("POST /api/subscription", s.requireUser(s.handleBuySubscription))

	// Listener
	m.HandleFunc("GET /api/listener/token", s.requireUser(s.handleListenerToken))
	m.HandleFunc("POST /api/listener/token/rotate", s.requireUser(s.handleRotateListenerToken))

	// Detektor Go Merchant / Shopee
	m.HandleFunc("GET /api/detectors", s.requireUser(s.handleListDetectors))
	m.HandleFunc("POST /api/detectors/{provider}/otp", s.requireUser(s.handleDetectorOTP))
	m.HandleFunc("POST /api/detectors/{provider}/verify", s.requireUser(s.handleDetectorVerify))
	m.HandleFunc("POST /api/detectors/{provider}/sync", s.requireUser(s.handleDetectorSync))
	m.HandleFunc("DELETE /api/detectors/{provider}", s.requireUser(s.handleDetectorUnlink))

	// API integrasi (API key)
	m.HandleFunc("POST /api/v1/transactions", s.requireAPIKey(s.handleCreateTransactionAPI))
	m.HandleFunc("GET /api/v1/transactions", s.requireAPIKey(s.handleListTransactionsAPI))
	m.HandleFunc("GET /api/v1/transactions/by-order/{order_id}", s.requireAPIKey(s.handleGetTransactionByOrder))
	m.HandleFunc("GET /api/v1/transactions/{id}", s.requireAPIKey(s.handleGetTransactionAPI))

	// Mutasi masuk dari aplikasi listener (token perangkat)
	m.HandleFunc("POST /api/v1/mutations", s.handleIngestMutation)
}

// --- helper HTTP ---

type apiError struct {
	Status  int
	Code    string
	Message string
}

func (e *apiError) Error() string { return e.Message }

func errJSON(status int, code, msg string) *apiError {
	return &apiError{Status: status, Code: code, Message: msg}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, err error) {
	if ae, ok := err.(*apiError); ok {
		writeJSON(w, ae.Status, map[string]any{"error": map[string]any{"code": ae.Code, "message": ae.Message}})
		return
	}
	log.Printf("error internal: %v", err)
	writeJSON(w, http.StatusInternalServerError, map[string]any{"error": map[string]any{"code": "internal", "message": "terjadi kesalahan internal"}})
}

func decodeJSON(r *http.Request, v any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	if err := dec.Decode(v); err != nil {
		return errJSON(http.StatusBadRequest, "invalid_json", "body JSON tidak valid")
	}
	return nil
}

func (s *Server) cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" && s.originAllowed(origin) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-API-Key, X-Device-Token, X-Admin-Token")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) originAllowed(origin string) bool {
	if len(s.cfg.CORSOrigins) == 0 {
		return true // dev: pantulkan semua; set ARKXPAY_CORS_ORIGINS di produksi
	}
	for _, o := range s.cfg.CORSOrigins {
		if o == origin || o == "*" {
			return true
		}
	}
	return false
}

func (s *Server) baseURL(r *http.Request) string {
	if s.cfg.BaseURL != "" {
		return s.cfg.BaseURL
	}
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

func (s *Server) now() time.Time { return s.cfg.Now() }

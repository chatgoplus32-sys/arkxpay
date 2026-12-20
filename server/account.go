package server

import (
	"crypto/subtle"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
)

// --- API key ---

func publicAPIKey(k *APIKey) map[string]any {
	return map[string]any{
		"id": k.ID, "name": k.Name, "prefix": k.Prefix,
		"created_at": k.CreatedAt, "last_used_at": k.LastUsedAt,
		"revoked": k.RevokedAt != nil,
	}
}

func (s *Server) handleListAPIKeys(w http.ResponseWriter, r *http.Request) {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	out := []map[string]any{}
	for _, k := range s.store.db.APIKeys {
		if k.UserID == userFrom(r).ID {
			out = append(out, publicAPIKey(k))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"api_keys": out})
}

func (s *Server) handleCreateAPIKey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	_ = decodeJSON(r, &req)
	plain := "ark_live_" + randomHex(24)
	key := &APIKey{
		ID: newID("key_"), UserID: userFrom(r).ID,
		Name: strings.TrimSpace(req.Name), Prefix: plain[:16] + "…",
		KeyHash: sha256Hex(plain), CreatedAt: s.now(),
	}
	if key.Name == "" {
		key.Name = "API Key"
	}
	s.store.mu.Lock()
	s.store.db.APIKeys = append(s.store.db.APIKeys, key)
	err := s.store.saveLocked()
	s.store.mu.Unlock()
	if err != nil {
		writeErr(w, err)
		return
	}
	// Kunci asli hanya ditampilkan sekali ini; server menyimpan hash-nya.
	writeJSON(w, http.StatusCreated, map[string]any{
		"api_key": publicAPIKey(key), "key": plain,
		"warning": "simpan kunci ini sekarang; tidak akan ditampilkan lagi",
	})
}

func (s *Server) handleRevokeAPIKey(w http.ResponseWriter, r *http.Request) {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	for _, k := range s.store.db.APIKeys {
		if k.ID == r.PathValue("id") && k.UserID == userFrom(r).ID {
			now := s.now()
			k.RevokedAt = &now
			if err := s.store.saveLocked(); err != nil {
				writeErr(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true})
			return
		}
	}
	writeErr(w, errJSON(404, "not_found", "API key tidak ditemukan"))
}

// --- saldo kredit ---

func (s *Server) handleBalance(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r)
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	u := s.store.db.userByID(user.ID)
	entries := []*BalanceEntry{}
	for _, e := range s.store.db.BalanceEntries {
		if e.UserID == u.ID {
			entries = append(entries, e)
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].CreatedAt.After(entries[j].CreatedAt) })
	out := []map[string]any{}
	for _, e := range entries {
		out = append(out, map[string]any{
			"id": e.ID, "kind": e.Kind, "amount": e.Amount,
			"balance_after": e.BalanceAfter, "transaction_id": e.TransactionID,
			"note": e.Note, "created_at": e.CreatedAt,
		})
	}
	sub := s.store.db.activeSubscription(u.ID, s.now())
	writeJSON(w, http.StatusOK, map[string]any{
		"balance": u.Balance, "fee_per_transaction": s.cfg.Fee,
		"subscription_active": sub != nil, "entries": out,
	})
}

// handleTopup: top up MANUAL (admin). Belum ada pembayaran top up otomatis;
// operator mengkreditkan saldo setelah pembayaran diterima di luar sistem.
// Butuh header X-Admin-Token yang cocok dengan ARKXPAY_ADMIN_TOKEN, kecuali
// DevMode (untuk pengembangan lokal).
func (s *Server) handleTopup(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.DevMode {
		given := r.Header.Get("X-Admin-Token")
		if s.cfg.AdminToken == "" || subtle.ConstantTimeCompare([]byte(given), []byte(s.cfg.AdminToken)) != 1 {
			writeErr(w, errJSON(403, "forbidden", "top up manual butuh X-Admin-Token yang valid"))
			return
		}
	}
	var req struct {
		Amount int64  `json:"amount"`
		Note   string `json:"note"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if req.Amount < 5000 {
		writeErr(w, errJSON(422, "invalid_amount", "top up minimal Rp5.000"))
		return
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	u := s.store.db.userByID(userFrom(r).ID)
	u.Balance += req.Amount
	s.store.db.BalanceEntries = append(s.store.db.BalanceEntries, &BalanceEntry{
		ID: newID("bal_"), UserID: u.ID, Kind: "topup", Amount: req.Amount,
		BalanceAfter: u.Balance, Note: strings.TrimSpace(req.Note), CreatedAt: s.now(),
	})
	if err := s.store.saveLocked(); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"balance": u.Balance})
}

// --- langganan ---

func (s *Server) handleGetSubscription(w http.ResponseWriter, r *http.Request) {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	sub := s.store.db.activeSubscription(userFrom(r).ID, s.now())
	plans := []map[string]any{}
	for months, price := range SubscriptionPlans {
		plans = append(plans, map[string]any{"months": months, "price": price})
	}
	sort.Slice(plans, func(i, j int) bool { return plans[i]["months"].(int) < plans[j]["months"].(int) })
	resp := map[string]any{"active": sub != nil, "plans": plans}
	if sub != nil {
		resp["subscription"] = map[string]any{
			"months": sub.Months, "price": sub.Price,
			"starts_at": sub.StartsAt, "expires_at": sub.ExpiresAt,
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleBuySubscription memotong saldo kredit untuk membeli/memperpanjang
// langganan (tanpa perpanjangan otomatis). Selama aktif biaya transaksi 0.
func (s *Server) handleBuySubscription(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Months int `json:"months"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	price, ok := SubscriptionPlans[req.Months]
	if !ok {
		writeErr(w, errJSON(422, "invalid_plan", "paket langganan tidak dikenal"))
		return
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	u := s.store.db.userByID(userFrom(r).ID)
	if u.Balance < price {
		writeErr(w, errJSON(402, "insufficient_balance", "saldo kredit tidak cukup; top up dulu"))
		return
	}
	start := s.now()
	if current := s.store.db.activeSubscription(u.ID, s.now()); current != nil {
		start = current.ExpiresAt // perpanjang dari akhir masa aktif
	}
	u.Balance -= price
	sub := &Subscription{
		UserID: u.ID, Months: req.Months, Price: price,
		StartsAt: s.now(), ExpiresAt: start.AddDate(0, req.Months, 0),
	}
	s.store.db.Subscriptions = append(s.store.db.Subscriptions, sub)
	s.store.db.BalanceEntries = append(s.store.db.BalanceEntries, &BalanceEntry{
		ID: newID("bal_"), UserID: u.ID, Kind: "subscription", Amount: -price,
		BalanceAfter: u.Balance,
		Note:         fmt.Sprintf("langganan %d bulan", req.Months), CreatedAt: s.now(),
	})
	if err := s.store.saveLocked(); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"balance": u.Balance,
		"subscription": map[string]any{
			"months": sub.Months, "price": sub.Price, "expires_at": sub.ExpiresAt,
		},
	})
}

// --- token listener ---

func (s *Server) handleListenerToken(w http.ResponseWriter, r *http.Request) {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	for _, lt := range s.store.db.ListenerTokens {
		if lt.UserID == userFrom(r).ID {
			writeJSON(w, http.StatusOK, map[string]any{
				"exists": true, "prefix": lt.Prefix,
				"created_at": lt.CreatedAt, "last_seen_at": lt.LastSeenAt,
			})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"exists": false})
}

func (s *Server) handleRotateListenerToken(w http.ResponseWriter, r *http.Request) {
	plain := "ark_dev_" + randomHex(24)
	s.store.mu.Lock()
	kept := s.store.db.ListenerTokens[:0]
	for _, lt := range s.store.db.ListenerTokens {
		if lt.UserID != userFrom(r).ID {
			kept = append(kept, lt)
		}
	}
	s.store.db.ListenerTokens = append(kept, &ListenerToken{
		UserID: userFrom(r).ID, Prefix: plain[:16] + "…",
		TokenHash: sha256Hex(plain), CreatedAt: s.now(),
	})
	err := s.store.saveLocked()
	s.store.mu.Unlock()
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"token": plain, "prefix": plain[:16] + "…",
		"warning": "simpan token ini sekarang; token lama tidak berlaku lagi",
	})
}

var _ = time.Now

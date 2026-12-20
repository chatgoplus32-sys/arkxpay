package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/chatgoplus32-sys/arkxpay/core"
	"github.com/chatgoplus32-sys/arkxpay/gopay"
	"github.com/chatgoplus32-sys/arkxpay/shopee"
	"github.com/chatgoplus32-sys/arkxpay/utils"
)

// pendingLink: tantangan OTP yang sedang berjalan (hanya di memori server,
// kedaluwarsa 10 menit). OTP dan password tidak pernah disimpan/dilog.
type pendingLink struct {
	provider  string
	phone     string
	expiresAt time.Time

	gopayProvider *gopay.Provider
	gopayOTPToken string

	shopeeProvider  *shopee.Provider
	shopeeChallenge *shopee.OtpChallenge
}

func publicDetector(d *Detector) map[string]any {
	return map[string]any{
		"provider": d.Provider, "status": d.Status, "phone": d.Phone,
		"merchant_id": d.MerchantID, "merchant_name": d.MerchantName,
		"store_id": d.StoreID, "has_static_qris": d.StaticQRIS != "",
		"last_error": d.LastError, "last_sync_at": d.LastSyncAt,
		"linked_at": d.LinkedAt,
		// Kejujuran status provider:
		"provider_note": map[string]string{
			"gopay":  "provider GoPay belum teruji ke API live GoBiz",
			"shopee": "provider Shopee memakai API tidak resmi",
		}[d.Provider],
	}
}

func (s *Server) handleListDetectors(w http.ResponseWriter, r *http.Request) {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	out := []map[string]any{}
	seen := map[string]bool{}
	for _, d := range s.store.db.Detectors {
		if d.UserID == userFrom(r).ID {
			out = append(out, publicDetector(d))
			seen[d.Provider] = true
		}
	}
	for _, p := range []string{"gopay", "shopee"} {
		if !seen[p] {
			out = append(out, map[string]any{"provider": p, "status": "disconnected"})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"detectors": out})
}

func validProvider(p string) bool { return p == "gopay" || p == "shopee" }

// POST /api/detectors/{provider}/otp {phone, password?}
// password hanya untuk akun Shopee yang dilindungi password; diteruskan ke
// provider, tidak disimpan.
func (s *Server) handleDetectorOTP(w http.ResponseWriter, r *http.Request) {
	provider := r.PathValue("provider")
	if !validProvider(provider) {
		writeErr(w, errJSON(404, "unknown_provider", "provider detektor tidak dikenal"))
		return
	}
	var req struct {
		Phone    string `json:"phone"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	req.Phone = strings.TrimSpace(req.Phone)
	if req.Phone == "" {
		writeErr(w, errJSON(422, "invalid_phone", "nomor HP merchant wajib diisi"))
		return
	}
	user := userFrom(r)
	link := &pendingLink{provider: provider, phone: req.Phone, expiresAt: s.now().Add(10 * time.Minute)}

	switch provider {
	case "gopay":
		p := gopay.NewProvider(gopay.ProviderConfig{Logger: utils.NoopLogger})
		res, err := p.RequestOTP(r.Context(), req.Phone, "62")
		if err != nil {
			// Error provider diteruskan apa adanya — jangan pura-pura berhasil.
			writeErr(w, errJSON(502, "provider_error", "GoPay menolak permintaan OTP: "+err.Error()))
			return
		}
		link.gopayProvider = p
		link.gopayOTPToken = res.OTPToken
	case "shopee":
		p := shopee.NewProvider(shopee.ProviderConfig{DeviceReport: shopee.DeviceRiskBlob})
		challenge, err := p.RequestOtp(r.Context(), req.Phone, shopee.OtpRequestOptions{Password: req.Password})
		if err != nil {
			writeErr(w, errJSON(502, "provider_error", "Shopee menolak permintaan OTP: "+err.Error()))
			return
		}
		link.shopeeProvider = p
		link.shopeeChallenge = challenge
	}

	s.mu.Lock()
	s.pending[user.ID+"|"+provider] = link
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "provider": provider,
		"message": "OTP terkirim ke nomor merchant; verifikasi dalam 10 menit",
	})
}

// POST /api/detectors/{provider}/verify {otp, merchant_id?, store_id?}
func (s *Server) handleDetectorVerify(w http.ResponseWriter, r *http.Request) {
	provider := r.PathValue("provider")
	if !validProvider(provider) {
		writeErr(w, errJSON(404, "unknown_provider", "provider detektor tidak dikenal"))
		return
	}
	var req struct {
		OTP        string `json:"otp"`
		MerchantID string `json:"merchant_id"`
		StoreID    string `json:"store_id"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if strings.TrimSpace(req.OTP) == "" {
		writeErr(w, errJSON(422, "invalid_otp", "OTP wajib diisi"))
		return
	}
	user := userFrom(r)
	s.mu.Lock()
	link := s.pending[user.ID+"|"+provider]
	s.mu.Unlock()
	if link == nil || s.now().After(link.expiresAt) {
		writeErr(w, errJSON(410, "otp_expired", "tantangan OTP tidak ada/kedaluwarsa; minta OTP lagi"))
		return
	}

	var det *Detector
	var err error
	switch provider {
	case "gopay":
		det, err = s.finishGoPayLink(r.Context(), user.ID, link, strings.TrimSpace(req.OTP))
	case "shopee":
		det, err = s.finishShopeeLink(r.Context(), user.ID, link, strings.TrimSpace(req.OTP), req.MerchantID, req.StoreID)
	}
	if err != nil {
		if ae, ok := err.(*apiError); ok {
			writeErr(w, ae)
		} else {
			writeErr(w, errJSON(502, "provider_error", err.Error()))
		}
		return
	}
	s.mu.Lock()
	delete(s.pending, user.ID+"|"+provider)
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"detector": publicDetector(det)})
}

func (s *Server) saveDetector(det *Detector) error {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	for i, d := range s.store.db.Detectors {
		if d.UserID == det.UserID && d.Provider == det.Provider {
			s.store.db.Detectors[i] = det
			return s.store.saveLocked()
		}
	}
	s.store.db.Detectors = append(s.store.db.Detectors, det)
	return s.store.saveLocked()
}

func (s *Server) finishGoPayLink(ctx context.Context, userID string, link *pendingLink, otp string) (*Detector, error) {
	p := link.gopayProvider
	if _, err := p.VerifyOTP(ctx, otp, link.gopayOTPToken); err != nil {
		return nil, fmt.Errorf("verifikasi OTP GoPay gagal: %w", err)
	}
	profile, err := p.GetMerchantProfile(ctx)
	if err != nil {
		return nil, fmt.Errorf("OTP terverifikasi tetapi profil merchant GoBiz gagal diambil: %w", err)
	}
	sessionJSON, err := json.Marshal(p.ExportSession())
	if err != nil {
		return nil, err
	}
	enc, err := encryptBlob(s.key, sessionJSON)
	if err != nil {
		return nil, err
	}
	det := &Detector{
		UserID: userID, Provider: "gopay", Phone: link.phone,
		MerchantID: profile.ID, MerchantName: profile.MerchantName,
		StaticQRIS: p.StaticQRIS(), Status: "connected",
		SessionEnc: enc, LinkedAt: s.now(), UpdatedAt: s.now(),
	}
	if err := s.saveDetector(det); err != nil {
		return nil, err
	}
	s.bindDetectorQRIS(userID, "Go Merchant", det.StaticQRIS)
	return det, nil
}

func (s *Server) finishShopeeLink(ctx context.Context, userID string, link *pendingLink, otp, merchantID, storeID string) (*Detector, error) {
	outcome, err := link.shopeeProvider.LoginWithOtp(ctx, shopee.LoginWithOtpInput{
		Challenge: *link.shopeeChallenge, OTP: otp,
		MerchantID: merchantID, StoreID: storeID,
	})
	if err != nil {
		return nil, fmt.Errorf("login OTP Shopee gagal: %w", err)
	}
	if outcome.Status != shopee.LoginComplete || outcome.Session == nil {
		merchants := []map[string]any{}
		for _, m := range outcome.Merchants {
			merchants = append(merchants, map[string]any{"id": m.ID, "name": m.Name})
		}
		// Tantangan OTP sudah terpakai; pengguna harus minta OTP baru lalu
		// verifikasi dengan merchant_id pilihan.
		return nil, &apiError{Status: 409, Code: "merchant_selection_required",
			Message: fmt.Sprintf("pilih merchant dulu lalu minta OTP baru; merchant tersedia: %v", merchants)}
	}
	sessionJSON, err := json.Marshal(outcome.Session)
	if err != nil {
		return nil, err
	}
	enc, err := encryptBlob(s.key, sessionJSON)
	if err != nil {
		return nil, err
	}
	det := &Detector{
		UserID: userID, Provider: "shopee", Phone: link.phone,
		MerchantID:   outcome.Session.Merchant.ID,
		MerchantName: outcome.Session.Merchant.Name,
		StoreID:      outcome.Session.StoreID, Status: "connected",
		SessionEnc: enc, LinkedAt: s.now(), UpdatedAt: s.now(),
	}
	if err := s.saveDetector(det); err != nil {
		return nil, err
	}
	return det, nil
}

// bindDetectorQRIS mendaftarkan QRIS statis outlet sebagai QRIS Saya bila
// merchant belum punya QRIS sama sekali.
func (s *Server) bindDetectorQRIS(userID, name, payload string) {
	if payload == "" || validateQRISPayload(payload) != nil {
		return
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	if s.store.db.defaultQRIS(userID) != nil {
		return
	}
	s.store.db.QRIS = append(s.store.db.QRIS, &QRISRecord{
		ID: newID("qris_"), UserID: userID, Name: name, Payload: payload,
		MerchantName: merchantNameFromPayload(payload), Mode: ModeDynamic,
		IsDefault: true, CreatedAt: s.now(), UpdatedAt: s.now(),
	})
	_ = s.store.saveLocked()
}

func (s *Server) handleDetectorUnlink(w http.ResponseWriter, r *http.Request) {
	provider := r.PathValue("provider")
	s.store.mu.Lock()
	kept := s.store.db.Detectors[:0]
	for _, d := range s.store.db.Detectors {
		if !(d.UserID == userFrom(r).ID && d.Provider == provider) {
			kept = append(kept, d)
		}
	}
	s.store.db.Detectors = kept
	err := s.store.saveLocked()
	s.store.mu.Unlock()
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleDetectorSync(w http.ResponseWriter, r *http.Request) {
	provider := r.PathValue("provider")
	s.store.mu.Lock()
	det := s.store.db.detectorFor(userFrom(r).ID, provider)
	s.store.mu.Unlock()
	if det == nil {
		writeErr(w, errJSON(404, "not_linked", "detektor belum ditautkan"))
		return
	}
	matched, err := s.syncDetector(r.Context(), det)
	if err != nil {
		writeErr(w, errJSON(502, "provider_error", "sinkronisasi feed gagal: "+err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "matched": matched, "detector": publicDetector(det)})
}

func (s *Server) pollAllDetectors(ctx context.Context) {
	s.store.mu.Lock()
	dets := append([]*Detector(nil), s.store.db.Detectors...)
	s.store.mu.Unlock()
	for _, det := range dets {
		if det.Status == "connected" {
			_, _ = s.syncDetector(ctx, det)
		}
	}
}

// syncDetector membaca feed transaksi provider dan mencocokkannya ke
// transaksi PENDING lewat jalur mutasi yang sama dengan listener.
func (s *Server) syncDetector(ctx context.Context, det *Detector) (int, error) {
	feed, scope, err := s.detectorFeed(det)
	if err != nil {
		s.markDetectorError(det, err)
		return 0, err
	}
	now := s.now()
	result, err := feed.ListRecent(ctx, core.TransactionFeedQuery{
		Scope: scope, StartTime: now.Add(-24 * time.Hour), EndTime: now.Add(time.Hour),
		PageSize: 100, MaxPages: 5,
	})
	if err != nil {
		s.markDetectorError(det, err)
		return 0, err
	}
	matched := 0
	for _, tx := range result.Transactions {
		if tx.Amount <= 0 {
			continue
		}
		extID := tx.ID
		if extID == "" {
			extID = tx.OrderID
		}
		_, m, err := s.ingestMutation(det.UserID, mutationRequest{
			Amount: tx.Amount, Source: det.Provider, ExternalID: extID,
			ReceivedAt: tx.Time.Format(time.RFC3339),
		})
		if err == nil && m != nil {
			matched++
		}
	}
	s.store.mu.Lock()
	if d := s.store.db.detectorFor(det.UserID, det.Provider); d != nil {
		d.Status = "connected"
		d.LastError = ""
		t := s.now()
		d.LastSyncAt = &t
		d.UpdatedAt = t
		*det = *d
		_ = s.store.saveLocked()
	}
	s.store.mu.Unlock()
	return matched, nil
}

func (s *Server) markDetectorError(det *Detector, err error) {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	if d := s.store.db.detectorFor(det.UserID, det.Provider); d != nil {
		d.Status = "error"
		d.LastError = err.Error()
		d.UpdatedAt = s.now()
		*det = *d
		_ = s.store.saveLocked()
	}
}

func (s *Server) detectorFeed(det *Detector) (core.TransactionFeed, core.PaymentScope, error) {
	raw, err := decryptBlob(s.key, det.SessionEnc)
	if err != nil {
		return nil, core.PaymentScope{}, fmt.Errorf("sesi detektor tidak dapat dibuka (kunci enkripsi berubah?): %w", err)
	}
	switch det.Provider {
	case "gopay":
		var session gopay.SessionState
		if err := json.Unmarshal(raw, &session); err != nil {
			return nil, core.PaymentScope{}, err
		}
		httpClient := gopay.NewHTTPClient(core.GojekAPIBaseURL, utils.NoopLogger)
		if session.DeviceID != "" {
			httpClient.SetDefaultHeader("x-uniqueid", session.DeviceID)
		}
		auth := gopay.NewAuthClient(httpClient, "")
		tm := gopay.NewTokenManager(auth, session.Tokens, gopay.TokenManagerConfig{
			OnTokenRefreshed: func(tokens gopay.TokenSet) error {
				updated := gopay.SessionState{Tokens: tokens, DeviceID: session.DeviceID}
				data, err := json.Marshal(updated)
				if err != nil {
					return err
				}
				enc, err := encryptBlob(s.key, data)
				if err != nil {
					return err
				}
				s.store.mu.Lock()
				defer s.store.mu.Unlock()
				if d := s.store.db.detectorFor(det.UserID, det.Provider); d != nil {
					d.SessionEnc = enc
					d.UpdatedAt = s.now()
				}
				return s.store.saveLocked()
			},
		})
		httpClient.SetTokenManager(tm)
		return gopay.NewTransactionFeed(httpClient),
			core.PaymentScope{Provider: "gopay", AccountID: det.MerchantID, MerchantID: det.MerchantID}, nil
	case "shopee":
		var session shopee.Session
		if err := json.Unmarshal(raw, &session); err != nil {
			return nil, core.PaymentScope{}, err
		}
		httpClient := shopee.NewHTTPClient(utils.NoopLogger)
		httpClient.Jar().Restore(session.Cookies)
		cred, err := shopee.ReadMerchantCredential(httpClient.Jar())
		if err != nil {
			return nil, core.PaymentScope{}, fmt.Errorf("sesi Shopee kedaluwarsa, tautkan ulang: %w", err)
		}
		feed := shopee.NewTransactionFeed(httpClient, cred.Token, session.Merchant.ID, session.StoreID, shopee.APILocale{}, utils.NoopLogger)
		return feed, core.PaymentScope{
			Provider: "shopee", AccountID: session.Merchant.ID, MerchantID: session.StoreID,
		}, nil
	}
	return nil, core.PaymentScope{}, fmt.Errorf("provider %q tidak dikenal", det.Provider)
}

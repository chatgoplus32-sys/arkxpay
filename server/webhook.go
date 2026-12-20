package server

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// validateWebhookURL menolak skema selain http/https dan (kecuali mode dev)
// host yang menunjuk IP privat/loopback/link-local — proteksi SSRF dasar.
// Catatan: resolusi DNS bisa berubah antara validasi dan pengiriman
// (rebinding); untuk produksi tambahkan egress proxy/allowlist.
func (s *Server) validateWebhookURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return errJSON(422, "invalid_webhook_url", "URL webhook harus http/https yang valid")
	}
	if s.cfg.AllowPrivateWebhook {
		return nil
	}
	host := u.Hostname()
	if ip := net.ParseIP(host); ip != nil {
		if isPrivateIP(ip) {
			return errJSON(422, "invalid_webhook_url", "URL webhook tidak boleh menunjuk IP privat/loopback")
		}
		return nil
	}
	if strings.EqualFold(host, "localhost") {
		return errJSON(422, "invalid_webhook_url", "URL webhook tidak boleh menunjuk localhost")
	}
	ips, err := net.DefaultResolver.LookupIP(context.Background(), "ip", host)
	if err != nil {
		return errJSON(422, "invalid_webhook_url", "host webhook tidak dapat di-resolve")
	}
	for _, ip := range ips {
		if isPrivateIP(ip) {
			return errJSON(422, "invalid_webhook_url", "URL webhook menunjuk IP privat/loopback")
		}
	}
	return nil
}

func isPrivateIP(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsUnspecified()
}

func (s *Server) ensureWebhookLocked(userID string) *WebhookConfig {
	if w := s.store.db.webhookFor(userID); w != nil {
		return w
	}
	w := &WebhookConfig{UserID: userID, Secret: "whsec_" + randomHex(24), UpdatedAt: s.now()}
	s.store.db.Webhooks = append(s.store.db.Webhooks, w)
	return w
}

func (s *Server) handleGetWebhook(w http.ResponseWriter, r *http.Request) {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	cfg := s.ensureWebhookLocked(userFrom(r).ID)
	_ = s.store.saveLocked()
	writeJSON(w, http.StatusOK, map[string]any{"webhook": map[string]any{
		"url": cfg.URL, "secret_masked": maskSecret(cfg.Secret), "updated_at": cfg.UpdatedAt,
	}})
}

func (s *Server) handlePutWebhook(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URL string `json:"url"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	if req.URL != "" {
		if err := s.validateWebhookURL(req.URL); err != nil {
			writeErr(w, err)
			return
		}
	}
	s.store.mu.Lock()
	cfg := s.ensureWebhookLocked(userFrom(r).ID)
	cfg.URL = req.URL
	cfg.UpdatedAt = s.now()
	err := s.store.saveLocked()
	s.store.mu.Unlock()
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"webhook": map[string]any{
		"url": cfg.URL, "secret_masked": maskSecret(cfg.Secret),
	}})
}

func (s *Server) handleRotateWebhookSecret(w http.ResponseWriter, r *http.Request) {
	s.store.mu.Lock()
	cfg := s.ensureWebhookLocked(userFrom(r).ID)
	cfg.Secret = "whsec_" + randomHex(24)
	cfg.UpdatedAt = s.now()
	secret := cfg.Secret
	err := s.store.saveLocked()
	s.store.mu.Unlock()
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"secret": secret, "secret_masked": maskSecret(secret)})
}

func (s *Server) handleRevealWebhookSecret(w http.ResponseWriter, r *http.Request) {
	s.store.mu.Lock()
	cfg := s.ensureWebhookLocked(userFrom(r).ID)
	_ = s.store.saveLocked()
	secret := cfg.Secret
	s.store.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"secret": secret})
}

func (s *Server) handleTestWebhook(w http.ResponseWriter, r *http.Request) {
	s.store.mu.Lock()
	cfg := s.ensureWebhookLocked(userFrom(r).ID)
	url, secret := cfg.URL, cfg.Secret
	s.store.mu.Unlock()
	if url == "" {
		writeErr(w, errJSON(422, "webhook_not_configured", "atur URL webhook dulu"))
		return
	}
	payload := map[string]any{
		"event": "webhook.test", "sent_at": s.now().Format(time.RFC3339),
		"message": "tes ping dari ARKXPAY",
	}
	logEntry := s.deliverWebhook(userFrom(r).ID, "", "webhook.test", url, secret, payload)
	writeJSON(w, http.StatusOK, map[string]any{"log": publicWebhookLog(logEntry)})
}

func (s *Server) handleResendWebhook(w http.ResponseWriter, r *http.Request) {
	tx := s.findTx(userFrom(r).ID, r.PathValue("id"))
	if tx == nil {
		writeErr(w, errJSON(404, "not_found", "transaksi tidak ditemukan"))
		return
	}
	event := "transaction." + strings.ToLower(tx.Status)
	s.dispatchWebhook(tx, event)
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "event": event})
}

func publicWebhookLog(l *WebhookLog) map[string]any {
	return map[string]any{
		"id": l.ID, "transaction_id": l.TransactionID, "event": l.Event,
		"url": l.URL, "status_code": l.StatusCode, "attempts": l.Attempts,
		"success": l.Success, "error": l.Error,
		"created_at": l.CreatedAt, "finished_at": l.FinishedAt,
	}
}

func (s *Server) handleWebhookLogs(w http.ResponseWriter, r *http.Request) {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	logs := []*WebhookLog{}
	for _, l := range s.store.db.WebhookLogs {
		if l.UserID == userFrom(r).ID {
			logs = append(logs, l)
		}
	}
	sort.Slice(logs, func(i, j int) bool { return logs[i].CreatedAt.After(logs[j].CreatedAt) })
	out := []map[string]any{}
	for _, l := range logs {
		out = append(out, publicWebhookLog(l))
	}
	writeJSON(w, http.StatusOK, map[string]any{"logs": out})
}

// dispatchWebhook mengirim webhook transaksi secara async (retry backoff).
func (s *Server) dispatchWebhook(tx *Transaction, event string) {
	s.store.mu.Lock()
	cfg := s.ensureWebhookLocked(tx.UserID)
	target := tx.WebhookURL
	if target == "" {
		target = cfg.URL
	}
	secret := cfg.Secret
	snapshot := *tx
	s.store.mu.Unlock()
	if target == "" {
		return
	}
	payload := map[string]any{
		"event": event,
		"data": map[string]any{
			"id": snapshot.ID, "order_id": snapshot.OrderID,
			"amount": snapshot.Amount, "unique_code": snapshot.UniqueCode,
			"total_amount": snapshot.TotalAmount, "status": snapshot.Status,
			"customer_name": snapshot.CustomerName, "description": snapshot.Description,
			"created_at": snapshot.CreatedAt.Format(time.RFC3339),
			"expired_at": snapshot.ExpiresAt.Format(time.RFC3339),
		},
	}
	if snapshot.PaidAt != nil {
		payload["data"].(map[string]any)["paid_at"] = snapshot.PaidAt.Format(time.RFC3339)
	}
	go s.deliverWebhook(snapshot.UserID, snapshot.ID, event, target, secret, payload)
}

// deliverWebhook mengirim dengan tanda tangan HMAC-SHA256 atas
// "<timestamp>.<body>", retry dengan backoff eksponensial, dan mencatat log.
// Header: X-ARKXPAY-Signature: t=<unix>,v1=<hex hmac>; X-ARKXPAY-Event.
func (s *Server) deliverWebhook(userID, txID, event, target, secret string, payload map[string]any) *WebhookLog {
	body, _ := json.Marshal(payload)
	entry := &WebhookLog{
		ID: newID("whl_"), UserID: userID, TransactionID: txID,
		Event: event, URL: target, CreatedAt: s.now(),
	}
	if err := s.validateWebhookURL(target); err != nil {
		entry.Error = err.Error()
		entry.FinishedAt = s.now()
		s.appendWebhookLog(entry)
		return entry
	}
	backoff := s.cfg.WebhookBackoff
	for attempt := 1; attempt <= s.cfg.WebhookAttempts; attempt++ {
		entry.Attempts = attempt
		ts := strconv.FormatInt(s.now().Unix(), 10)
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(ts + "." + string(body)))
		sig := hex.EncodeToString(mac.Sum(nil))

		req, err := http.NewRequest(http.MethodPost, target, bytes.NewReader(body))
		if err != nil {
			entry.Error = err.Error()
			break
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-ARKXPAY-Event", event)
		req.Header.Set("X-ARKXPAY-Timestamp", ts)
		req.Header.Set("X-ARKXPAY-Signature", fmt.Sprintf("t=%s,v1=%s", ts, sig))

		resp, err := s.webhookClient.Do(req)
		if err != nil {
			entry.Error = err.Error()
		} else {
			entry.StatusCode = resp.StatusCode
			resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				entry.Success = true
				entry.Error = ""
				break
			}
			entry.Error = fmt.Sprintf("webhook membalas HTTP %d", resp.StatusCode)
		}
		if attempt < s.cfg.WebhookAttempts {
			time.Sleep(backoff)
			backoff *= 2
		}
	}
	entry.FinishedAt = s.now()
	s.appendWebhookLog(entry)
	return entry
}

func (s *Server) appendWebhookLog(entry *WebhookLog) {
	s.store.mu.Lock()
	s.store.db.WebhookLogs = append(s.store.db.WebhookLogs, entry)
	_ = s.store.saveLocked()
	s.store.mu.Unlock()
}

// VerifyWebhookSignature membantu penerima webhook memverifikasi tanda
// tangan ARKXPAY (toleransi timestamp 5 menit).
func VerifyWebhookSignature(secret, header string, body []byte, now time.Time) bool {
	var ts, sig string
	for _, part := range strings.Split(header, ",") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		switch kv[0] {
		case "t":
			ts = kv[1]
		case "v1":
			sig = kv[1]
		}
	}
	if ts == "" || sig == "" {
		return false
	}
	unix, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || now.Sub(time.Unix(unix, 0)) > 5*time.Minute || time.Unix(unix, 0).Sub(now) > 5*time.Minute {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "." + string(body)))
	expected := hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(expected), []byte(sig))
}

package server

import (
	"encoding/csv"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/chatgoplus32-sys/arkxpay/qris"
)

const (
	minAmount = 1000
	maxAmount = 10000000
)

// merchantNameFromPayload mengambil nama merchant (tag 59) bila ada.
func merchantNameFromPayload(payload string) string {
	m, err := qris.ParseEmv(payload)
	if err != nil {
		return ""
	}
	return m["59"]
}

func validateQRISPayload(payload string) error {
	payload = strings.TrimSpace(payload)
	if payload == "" {
		return errJSON(422, "invalid_qris", "payload QRIS wajib diisi")
	}
	if !qris.IsValidQRISChecksum(payload) {
		return errJSON(422, "invalid_qris", "checksum (CRC) payload QRIS tidak valid")
	}
	m, err := qris.ParseEmv(payload)
	if err != nil {
		return errJSON(422, "invalid_qris", "payload QRIS tidak dapat dibaca: "+err.Error())
	}
	if _, ok := m[qris.TagPayloadFormat]; !ok {
		return errJSON(422, "invalid_qris", "payload tidak terlihat seperti QRIS (tag 00 tidak ada)")
	}
	return nil
}

func publicQRIS(q *QRISRecord) map[string]any {
	return map[string]any{
		"id": q.ID, "name": q.Name, "payload": q.Payload,
		"merchant_name": q.MerchantName, "mode": q.Mode,
		"is_default": q.IsDefault, "created_at": q.CreatedAt, "updated_at": q.UpdatedAt,
	}
}

func (s *Server) handleListQRIS(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r)
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	out := []map[string]any{}
	for _, q := range s.store.db.QRIS {
		if q.UserID == user.ID {
			out = append(out, publicQRIS(q))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"qris": out})
}

type qrisRequest struct {
	Name      string `json:"name"`
	Payload   string `json:"payload"`
	Mode      string `json:"mode"`
	IsDefault bool   `json:"is_default"`
}

func (s *Server) handleCreateQRIS(w http.ResponseWriter, r *http.Request) {
	var req qrisRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	req.Payload = strings.TrimSpace(req.Payload)
	if err := validateQRISPayload(req.Payload); err != nil {
		writeErr(w, err)
		return
	}
	if req.Mode == "" {
		req.Mode = ModeDynamic
	}
	if req.Mode != ModeDynamic && req.Mode != ModeStatic {
		writeErr(w, errJSON(422, "invalid_mode", "mode harus 'dynamic' atau 'static'"))
		return
	}
	user := userFrom(r)
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	first := s.store.db.defaultQRIS(user.ID) == nil
	rec := &QRISRecord{
		ID: newID("qris_"), UserID: user.ID,
		Name: strings.TrimSpace(req.Name), Payload: req.Payload,
		MerchantName: merchantNameFromPayload(req.Payload),
		Mode:         req.Mode, IsDefault: req.IsDefault || first,
		CreatedAt: s.now(), UpdatedAt: s.now(),
	}
	if rec.Name == "" {
		rec.Name = rec.MerchantName
	}
	if rec.IsDefault {
		for _, q := range s.store.db.QRIS {
			if q.UserID == user.ID {
				q.IsDefault = false
			}
		}
	}
	s.store.db.QRIS = append(s.store.db.QRIS, rec)
	if err := s.store.saveLocked(); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"qris": publicQRIS(rec)})
}

func (s *Server) findQRISLocked(userID, id string) *QRISRecord {
	for _, q := range s.store.db.QRIS {
		if q.ID == id && q.UserID == userID {
			return q
		}
	}
	return nil
}

func (s *Server) handleGetQRIS(w http.ResponseWriter, r *http.Request) {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	q := s.findQRISLocked(userFrom(r).ID, r.PathValue("id"))
	if q == nil {
		writeErr(w, errJSON(404, "not_found", "QRIS tidak ditemukan"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"qris": publicQRIS(q)})
}

func (s *Server) handleUpdateQRIS(w http.ResponseWriter, r *http.Request) {
	var req qrisRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	user := userFrom(r)
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	q := s.findQRISLocked(user.ID, r.PathValue("id"))
	if q == nil {
		writeErr(w, errJSON(404, "not_found", "QRIS tidak ditemukan"))
		return
	}
	if strings.TrimSpace(req.Name) != "" {
		q.Name = strings.TrimSpace(req.Name)
	}
	if strings.TrimSpace(req.Payload) != "" {
		payload := strings.TrimSpace(req.Payload)
		if err := validateQRISPayload(payload); err != nil {
			writeErr(w, err)
			return
		}
		q.Payload = payload
		q.MerchantName = merchantNameFromPayload(payload)
	}
	if req.Mode != "" {
		if req.Mode != ModeDynamic && req.Mode != ModeStatic {
			writeErr(w, errJSON(422, "invalid_mode", "mode harus 'dynamic' atau 'static'"))
			return
		}
		q.Mode = req.Mode
	}
	if req.IsDefault {
		for _, other := range s.store.db.QRIS {
			if other.UserID == user.ID {
				other.IsDefault = false
			}
		}
		q.IsDefault = true
	}
	q.UpdatedAt = s.now()
	if err := s.store.saveLocked(); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"qris": publicQRIS(q)})
}

func (s *Server) handleDeleteQRIS(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r)
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	kept := s.store.db.QRIS[:0]
	found := false
	for _, q := range s.store.db.QRIS {
		if q.ID == r.PathValue("id") && q.UserID == user.ID {
			found = true
			continue
		}
		kept = append(kept, q)
	}
	s.store.db.QRIS = kept
	if !found {
		writeErr(w, errJSON(404, "not_found", "QRIS tidak ditemukan"))
		return
	}
	if err := s.store.saveLocked(); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// --- transaksi ---

type createTxRequest struct {
	Amount         int64  `json:"amount"`
	OrderID        string `json:"order_id"`
	CustomerName   string `json:"customer_name"`
	Description    string `json:"description"`
	WebhookURL     string `json:"webhook_url"`
	ExpiredMinutes int    `json:"expired_minutes"`
	QRISID         string `json:"qris_id"`
}

func (s *Server) publicTx(r *http.Request, tx *Transaction) map[string]any {
	base := s.baseURL(r)
	return map[string]any{
		"id": tx.ID, "order_id": tx.OrderID, "amount": tx.Amount,
		"unique_code": tx.UniqueCode, "total_amount": tx.TotalAmount,
		"status": tx.Status, "mode": tx.Mode, "qr_string": tx.QRString,
		"qr_image_url":  base + "/pay/" + tx.ID + "/qr.png",
		"checkout_url":  base + "/pay/" + tx.ID,
		"customer_name": tx.CustomerName, "description": tx.Description,
		"fee_held": tx.FeeHeld, "mutation_id": tx.MutationID,
		"created_at": tx.CreatedAt, "expired_at": tx.ExpiresAt, "paid_at": tx.PaidAt,
	}
}

// createTransaction adalah inti pembuatan transaksi (dipakai dashboard & API).
func (s *Server) createTransaction(user *User, req createTxRequest) (*Transaction, error) {
	if req.Amount < minAmount || req.Amount > maxAmount {
		return nil, errJSON(422, "invalid_amount",
			fmt.Sprintf("amount harus antara Rp%d dan Rp%d", minAmount, maxAmount))
	}
	req.OrderID = strings.TrimSpace(req.OrderID)
	if req.OrderID == "" {
		req.OrderID = "order-" + randomHex(6)
	}
	if len(req.OrderID) > 64 {
		return nil, errJSON(422, "invalid_order_id", "order_id maksimal 64 karakter")
	}
	if req.ExpiredMinutes == 0 {
		req.ExpiredMinutes = 30
	}
	if req.ExpiredMinutes < 5 || req.ExpiredMinutes > 1440 {
		return nil, errJSON(422, "invalid_expiry", "expired_minutes harus 5–1440")
	}
	if req.WebhookURL != "" {
		if err := s.validateWebhookURL(req.WebhookURL); err != nil {
			return nil, err
		}
	}

	s.expireDue()

	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	db := s.store.db
	u := db.userByID(user.ID)

	for _, tx := range db.Transactions {
		if tx.UserID == u.ID && tx.OrderID == req.OrderID {
			return nil, errJSON(409, "duplicate_order_id", "order_id sudah dipakai")
		}
	}

	var q *QRISRecord
	if req.QRISID != "" {
		q = s.findQRISLocked(u.ID, req.QRISID)
		if q == nil {
			return nil, errJSON(404, "qris_not_found", "QRIS tidak ditemukan")
		}
	} else {
		q = db.defaultQRIS(u.ID)
	}
	if q == nil {
		return nil, errJSON(422, "qris_not_configured", "hubungkan QRIS statis dulu di menu QRIS Saya")
	}

	// Biaya: 0 selama langganan aktif; selain itu ditahan dari saldo kredit.
	fee := s.cfg.Fee
	if db.activeSubscription(u.ID, s.now()) != nil {
		fee = 0
	}
	if u.Balance < fee {
		return nil, errJSON(402, "insufficient_balance",
			"saldo kredit tidak cukup untuk biaya transaksi; top up dulu")
	}

	// Alokasi kode unik: total tidak boleh bertabrakan dengan PENDING lain.
	taken := map[int64]bool{}
	for _, tx := range db.Transactions {
		if tx.UserID == u.ID && tx.Status == StatusPending {
			taken[tx.TotalAmount] = true
		}
	}
	var code int64
	for c := int64(1); c <= s.cfg.MaxUniqueCode; c++ {
		if !taken[req.Amount+c] {
			code = c
			break
		}
	}
	if code == 0 {
		return nil, errJSON(409, "amount_pool_exhausted", "semua kode unik untuk nominal ini sedang dipakai")
	}
	total := req.Amount + code

	qrString := q.Payload
	if q.Mode == ModeDynamic {
		dyn, err := qris.StaticToDynamicQris(q.Payload, total)
		if err != nil {
			return nil, errJSON(422, "invalid_qris", "gagal membuat QRIS dinamis: "+err.Error())
		}
		qrString = dyn
	}

	tx := &Transaction{
		ID: newID("tx_"), UserID: u.ID, OrderID: req.OrderID, QRISID: q.ID,
		Mode: q.Mode, Amount: req.Amount, UniqueCode: code, TotalAmount: total,
		Status: StatusPending, QRString: qrString,
		CustomerName: strings.TrimSpace(req.CustomerName),
		Description:  strings.TrimSpace(req.Description),
		WebhookURL:   strings.TrimSpace(req.WebhookURL),
		FeeHeld:      fee,
		CreatedAt:    s.now(),
		ExpiresAt:    s.now().Add(time.Duration(req.ExpiredMinutes) * time.Minute),
	}
	if fee > 0 {
		u.Balance -= fee
		db.BalanceEntries = append(db.BalanceEntries, &BalanceEntry{
			ID: newID("bal_"), UserID: u.ID, Kind: "fee_hold", Amount: -fee,
			BalanceAfter: u.Balance, TransactionID: tx.ID,
			Note: "biaya ditahan saat order dibuat", CreatedAt: s.now(),
		})
	}
	db.Transactions = append(db.Transactions, tx)
	if err := s.store.saveLocked(); err != nil {
		return nil, err
	}
	return tx, nil
}

func (s *Server) handleCreateTransactionDashboard(w http.ResponseWriter, r *http.Request) {
	var req createTxRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	tx, err := s.createTransaction(userFrom(r), req)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"transaction": s.publicTx(r, tx)})
}

func (s *Server) handleCreateTransactionAPI(w http.ResponseWriter, r *http.Request) {
	s.handleCreateTransactionDashboard(w, r)
}

func (s *Server) userTransactions(userID, status, query string) []*Transaction {
	s.expireDue()
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	out := []*Transaction{}
	for _, tx := range s.store.db.Transactions {
		if tx.UserID != userID {
			continue
		}
		if status != "" && !strings.EqualFold(tx.Status, status) {
			continue
		}
		if query != "" && !strings.Contains(tx.ID, query) && !strings.Contains(tx.OrderID, query) {
			continue
		}
		out = append(out, tx)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

func (s *Server) handleListTransactions(w http.ResponseWriter, r *http.Request) {
	txs := s.userTransactions(userFrom(r).ID, r.URL.Query().Get("status"), r.URL.Query().Get("q"))
	out := []map[string]any{}
	for _, tx := range txs {
		out = append(out, s.publicTx(r, tx))
	}
	writeJSON(w, http.StatusOK, map[string]any{"transactions": out})
}

func (s *Server) handleListTransactionsAPI(w http.ResponseWriter, r *http.Request) {
	s.handleListTransactions(w, r)
}

func (s *Server) findTx(userID, id string) *Transaction {
	s.expireDue()
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	for _, tx := range s.store.db.Transactions {
		if tx.ID == id && tx.UserID == userID {
			return tx
		}
	}
	return nil
}

func (s *Server) handleGetTransaction(w http.ResponseWriter, r *http.Request) {
	tx := s.findTx(userFrom(r).ID, r.PathValue("id"))
	if tx == nil {
		writeErr(w, errJSON(404, "not_found", "transaksi tidak ditemukan"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"transaction": s.publicTx(r, tx)})
}

func (s *Server) handleGetTransactionAPI(w http.ResponseWriter, r *http.Request) {
	s.handleGetTransaction(w, r)
}

func (s *Server) handleGetTransactionByOrder(w http.ResponseWriter, r *http.Request) {
	s.expireDue()
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	for _, tx := range s.store.db.Transactions {
		if tx.UserID == userFrom(r).ID && tx.OrderID == r.PathValue("order_id") {
			writeJSON(w, http.StatusOK, map[string]any{"transaction": s.publicTx(r, tx)})
			return
		}
	}
	writeErr(w, errJSON(404, "not_found", "transaksi tidak ditemukan"))
}

func (s *Server) handleCancelTransaction(w http.ResponseWriter, r *http.Request) {
	s.expireDue()
	s.store.mu.Lock()
	var tx *Transaction
	for _, t := range s.store.db.Transactions {
		if t.ID == r.PathValue("id") && t.UserID == userFrom(r).ID {
			tx = t
			break
		}
	}
	if tx == nil {
		s.store.mu.Unlock()
		writeErr(w, errJSON(404, "not_found", "transaksi tidak ditemukan"))
		return
	}
	if tx.Status != StatusPending {
		s.store.mu.Unlock()
		writeErr(w, errJSON(409, "not_pending", "hanya transaksi PENDING yang bisa dibatalkan"))
		return
	}
	tx.Status = StatusFailed
	s.refundFeeLocked(tx, "biaya dikembalikan (transaksi dibatalkan)")
	_ = s.store.saveLocked()
	s.store.mu.Unlock()
	s.dispatchWebhook(tx, "transaction.failed")
	writeJSON(w, http.StatusOK, map[string]any{"transaction": s.publicTx(r, tx)})
}

func (s *Server) handleExportCSV(w http.ResponseWriter, r *http.Request) {
	txs := s.userTransactions(userFrom(r).ID, r.URL.Query().Get("status"), r.URL.Query().Get("q"))
	w.Header().Set("Content-Type", "text/csv")
	w.Header().Set("Content-Disposition", `attachment; filename="arkxpay-transactions.csv"`)
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"id", "order_id", "amount", "unique_code", "total_amount", "status", "created_at", "expired_at", "paid_at"})
	for _, tx := range txs {
		paid := ""
		if tx.PaidAt != nil {
			paid = tx.PaidAt.Format(time.RFC3339)
		}
		_ = cw.Write([]string{tx.ID, tx.OrderID,
			strconv.FormatInt(tx.Amount, 10), strconv.FormatInt(tx.UniqueCode, 10),
			strconv.FormatInt(tx.TotalAmount, 10), tx.Status,
			tx.CreatedAt.Format(time.RFC3339), tx.ExpiresAt.Format(time.RFC3339), paid})
	}
	cw.Flush()
}

// refundFeeLocked mengembalikan biaya yang ditahan (kedaluwarsa/batal).
// Panggil dengan store.mu terkunci.
func (s *Server) refundFeeLocked(tx *Transaction, note string) {
	if tx.FeeHeld <= 0 || tx.FeeSettled {
		return
	}
	tx.FeeSettled = true
	u := s.store.db.userByID(tx.UserID)
	if u == nil {
		return
	}
	u.Balance += tx.FeeHeld
	s.store.db.BalanceEntries = append(s.store.db.BalanceEntries, &BalanceEntry{
		ID: newID("bal_"), UserID: u.ID, Kind: "fee_refund", Amount: tx.FeeHeld,
		BalanceAfter: u.Balance, TransactionID: tx.ID, Note: note, CreatedAt: s.now(),
	})
}

// expireDue menandai PENDING yang lewat waktu jadi EXPIRED, mengembalikan
// biaya, dan mengirim webhook.
func (s *Server) expireDue() {
	now := s.now()
	var expired []*Transaction
	s.store.mu.Lock()
	for _, tx := range s.store.db.Transactions {
		if tx.Status == StatusPending && !now.Before(tx.ExpiresAt) {
			tx.Status = StatusExpired
			s.refundFeeLocked(tx, "biaya dikembalikan (transaksi kedaluwarsa)")
			expired = append(expired, tx)
		}
	}
	if len(expired) > 0 {
		_ = s.store.saveLocked()
	}
	s.store.mu.Unlock()
	for _, tx := range expired {
		s.dispatchWebhook(tx, "transaction.expired")
	}
}

// markPaidLocked menandai transaksi lunas. Panggil dengan store.mu terkunci.
func (s *Server) markPaidLocked(tx *Transaction, mutationID string) {
	now := s.now()
	tx.Status = StatusPaid
	tx.PaidAt = &now
	tx.MutationID = mutationID
	tx.FeeSettled = true // biaya yang ditahan menjadi biaya final
}

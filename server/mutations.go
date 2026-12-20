package server

import (
	"net/http"
	"sort"
	"strings"
	"time"
)

type mutationRequest struct {
	Amount     int64  `json:"amount"`
	Sender     string `json:"sender"`
	Source     string `json:"source"`
	ExternalID string `json:"external_id"`
	ReceivedAt string `json:"received_at"` // RFC3339, opsional
}

// ingestMutation menyimpan mutasi dan mencocokkannya ke transaksi PENDING
// bernominal sama persis (yang paling lama menunggu). Mengembalikan mutasi
// dan transaksi yang lunas (bila ada). Dedupe per external_id+source.
func (s *Server) ingestMutation(userID string, req mutationRequest) (*Mutation, *Transaction, error) {
	if req.Amount <= 0 {
		return nil, nil, errJSON(422, "invalid_amount", "amount mutasi harus positif")
	}
	if req.Source == "" {
		req.Source = "listener"
	}
	received := s.now()
	if req.ReceivedAt != "" {
		if t, err := time.Parse(time.RFC3339, req.ReceivedAt); err == nil {
			received = t
		}
	}
	s.expireDue()

	s.store.mu.Lock()
	db := s.store.db
	if req.ExternalID != "" {
		for _, m := range db.Mutations {
			if m.UserID == userID && m.Source == req.Source && m.ExternalID == req.ExternalID {
				s.store.mu.Unlock()
				return m, nil, nil // duplikat: abaikan diam-diam
			}
		}
	}
	mut := &Mutation{
		ID: newID("mut_"), UserID: userID, Amount: req.Amount,
		Sender: strings.TrimSpace(req.Sender), Source: req.Source,
		ExternalID: req.ExternalID, ReceivedAt: received,
	}
	var matched *Transaction
	for _, tx := range db.Transactions {
		if tx.UserID != userID || tx.Status != StatusPending || tx.TotalAmount != req.Amount {
			continue
		}
		if matched == nil || tx.CreatedAt.Before(matched.CreatedAt) {
			matched = tx
		}
	}
	if matched != nil {
		mut.TransactionID = matched.ID
		s.markPaidLocked(matched, mut.ID)
	}
	db.Mutations = append(db.Mutations, mut)
	err := s.store.saveLocked()
	s.store.mu.Unlock()
	if err != nil {
		return nil, nil, err
	}
	if matched != nil {
		s.dispatchWebhook(matched, "transaction.paid")
	}
	return mut, matched, nil
}

func publicMutation(m *Mutation) map[string]any {
	return map[string]any{
		"id": m.ID, "amount": m.Amount, "sender": m.Sender, "source": m.Source,
		"external_id": m.ExternalID, "transaction_id": m.TransactionID,
		"matched": m.TransactionID != "", "received_at": m.ReceivedAt,
	}
}

// POST /api/v1/mutations — dari aplikasi listener (token perangkat).
func (s *Server) handleIngestMutation(w http.ResponseWriter, r *http.Request) {
	token := r.Header.Get("X-Device-Token")
	if token == "" {
		if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
			token = strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
		}
	}
	if token == "" {
		writeErr(w, errJSON(401, "unauthorized", "token perangkat wajib disertakan (X-Device-Token)"))
		return
	}
	s.store.mu.Lock()
	var owner *ListenerToken
	hash := sha256Hex(token)
	for _, lt := range s.store.db.ListenerTokens {
		if lt.TokenHash == hash {
			owner = lt
			break
		}
	}
	if owner != nil {
		now := s.now()
		owner.LastSeenAt = &now
		_ = s.store.saveLocked()
	}
	s.store.mu.Unlock()
	if owner == nil {
		writeErr(w, errJSON(401, "unauthorized", "token perangkat tidak valid"))
		return
	}
	var req mutationRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	mut, matched, err := s.ingestMutation(owner.UserID, req)
	if err != nil {
		writeErr(w, err)
		return
	}
	resp := map[string]any{"mutation": publicMutation(mut), "matched": matched != nil}
	if matched != nil {
		resp["transaction_id"] = matched.ID
		resp["order_id"] = matched.OrderID
	}
	writeJSON(w, http.StatusCreated, resp)
}

func (s *Server) handleListMutations(w http.ResponseWriter, r *http.Request) {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	out := []map[string]any{}
	muts := []*Mutation{}
	for _, m := range s.store.db.Mutations {
		if m.UserID == userFrom(r).ID {
			muts = append(muts, m)
		}
	}
	sort.Slice(muts, func(i, j int) bool { return muts[i].ReceivedAt.After(muts[j].ReceivedAt) })
	for _, m := range muts {
		out = append(out, publicMutation(m))
	}
	writeJSON(w, http.StatusOK, map[string]any{"mutations": out})
}

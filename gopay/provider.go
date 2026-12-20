package gopay

import (
	"context"
	"sync"
	"time"

	"github.com/chatgoplus32-sys/arkxpay/core"
	"github.com/chatgoplus32-sys/arkxpay/payment"
	"github.com/chatgoplus32-sys/arkxpay/qris"
	"github.com/chatgoplus32-sys/arkxpay/utils"
)

// ProviderID is the canonical provider identifier.
const ProviderID = "gopay"

// Provider is the high-level GoPay/GoBiz merchant adapter. It owns GoID OTP
// auth, token refresh, merchant profile/QRIS resolution, and the payment
// service, mirroring the shape of shopee.Provider.
//
// 🚧 In development: the wiring follows the GoBiz dashboard flow but has not
// been tested against the live GoBiz API yet.
type Provider struct {
	config ProviderConfig
	logger utils.Logger

	gojekHTTP *HTTPClient // GoID login/token + transaction feed host
	gobizHTTP *HTTPClient // GoBiz merchant host
	auth      *AuthClient
	merchant  *MerchantClient

	mu         sync.Mutex
	tokens     TokenSet
	deviceID   string
	merchantID string
	profile    *MerchantProfile
	staticQRIS string
	service    *payment.Service
}

// NewProvider constructs a GoPay Provider. When config.Session carries
// tokens, the session is restored and token refresh is wired immediately, so
// no OTP login is needed.
func NewProvider(config ProviderConfig) *Provider {
	logger := config.Logger
	if logger == nil {
		logger = utils.NoopLogger
	}

	p := &Provider{
		config:     config,
		logger:     logger,
		gojekHTTP:  NewHTTPClient(GojekAPIBaseURL, logger),
		gobizHTTP:  NewHTTPClient(GoBizAPIBaseURL, logger),
		deviceID:   config.DeviceID,
		staticQRIS: config.StaticQRIS,
	}
	p.auth = NewAuthClient(p.gojekHTTP, config.ClientID)
	p.merchant = NewMerchantClient(p.gobizHTTP)

	if config.Session != nil {
		p.tokens = config.Session.Tokens
		if p.deviceID == "" {
			p.deviceID = config.Session.DeviceID
		}
	}
	if p.deviceID == "" {
		p.deviceID = utils.UUID()
	}
	for _, c := range []*HTTPClient{p.gojekHTTP, p.gobizHTTP} {
		c.SetDefaultHeader("x-uniqueid", p.deviceID)
		if config.AppVersion != "" {
			c.SetDefaultHeader("x-appversion", config.AppVersion)
		}
	}
	if p.tokens.AccessToken != "" {
		p.wireTokenManager(p.tokens)
	}
	return p
}

// --- Auth ---

// RequestOTP sends a GoID OTP for a phone number. countryCode is the dialing
// code without "+", e.g. "62".
func (p *Provider) RequestOTP(ctx context.Context, phone, countryCode string) (*LoginRequestResult, error) {
	return p.auth.RequestOTP(ctx, phone, countryCode)
}

// VerifyOTP verifies an OTP, adopts the returned tokens as the active
// session, and wires automatic token refresh.
func (p *Provider) VerifyOTP(ctx context.Context, otp, otpToken string) (*TokenSet, error) {
	tokens, err := p.auth.VerifyOTP(ctx, otp, otpToken)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	p.tokens = *tokens
	p.mu.Unlock()
	p.wireTokenManager(*tokens)
	return tokens, nil
}

// Authenticated reports whether the provider holds access tokens whose known
// expiry has not passed. A token without derivable expiry counts as
// authenticated until a call proves otherwise (refresh then re-login).
func (p *Provider) Authenticated() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.tokens.AccessToken == "" {
		return false
	}
	if p.tokens.ExpiresAt > 0 && time.Now().UnixMilli() >= p.tokens.ExpiresAt {
		return false
	}
	return true
}

// ExportSession returns the current session for persistence.
func (p *Provider) ExportSession() SessionState {
	p.mu.Lock()
	defer p.mu.Unlock()
	return SessionState{Tokens: p.tokens, DeviceID: p.deviceID}
}

// wireTokenManager attaches refresh handling to both API hosts. Refreshed
// tokens are adopted in memory and reported through OnTokenRefreshed so the
// caller can persist them; a persistence error aborts adoption (see
// TokenManager).
func (p *Provider) wireTokenManager(tokens TokenSet) {
	var buffer time.Duration
	if p.config.RefreshBeforeExpiryMs > 0 {
		buffer = time.Duration(p.config.RefreshBeforeExpiryMs) * time.Millisecond
	}
	tm := NewTokenManager(p.auth, tokens, TokenManagerConfig{
		Logger:              p.logger,
		RefreshBeforeExpiry: buffer,
		OnTokenRefreshed: func(t TokenSet) error {
			if p.config.OnTokenRefreshed != nil {
				if err := p.config.OnTokenRefreshed(SessionState{Tokens: t, DeviceID: p.deviceID}); err != nil {
					return err
				}
			}
			p.mu.Lock()
			p.tokens = t
			p.mu.Unlock()
			return nil
		},
	})
	p.gojekHTTP.SetTokenManager(tm)
	p.gobizHTTP.SetTokenManager(tm)
}

// --- Merchant / QRIS ---

// GetMerchantProfile resolves the authenticated merchant and its outlets, and
// binds the first outlet static QRIS found (unless one was configured or set
// explicitly). Call it once after login, before Payments.
func (p *Provider) GetMerchantProfile(ctx context.Context) (*MerchantProfile, error) {
	if !p.Authenticated() {
		return nil, core.NewAuthError(core.CodeAuthRequired,
			"login before resolving the merchant profile", nil)
	}
	me, err := p.merchant.GetCurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	profile, err := p.merchant.GetMerchant(ctx, me.MerchantID)
	if err != nil {
		return nil, err
	}

	p.mu.Lock()
	p.merchantID = me.MerchantID
	p.profile = profile
	if p.staticQRIS == "" {
		for _, outlet := range profile.Outlets {
			if outlet.QRString != "" {
				p.staticQRIS = outlet.QRString
				break
			}
		}
	}
	p.mu.Unlock()
	return profile, nil
}

// SetStaticQRIS binds a static QRIS payload explicitly, overriding the one
// resolved from the merchant profile.
func (p *Provider) SetStaticQRIS(payload string) error {
	if !qris.IsValidQRISChecksum(payload) {
		return core.NewBaseError(core.CodeQRISParseError, "QRIS checksum is invalid")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.staticQRIS = payload
	p.service = nil // rebuild with the new payload on next Payments call
	return nil
}

// StaticQRIS returns the bound static QRIS payload, if any.
func (p *Provider) StaticQRIS() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.staticQRIS
}

// MerchantID returns the resolved merchant ID, empty until
// GetMerchantProfile has run.
func (p *Provider) MerchantID() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.merchantID
}

// --- Payments ---

// Payments returns the merchant's payment service, building it on first use.
// GetMerchantProfile must have resolved the merchant (and a static QRIS)
// first.
func (p *Provider) Payments() (*payment.Service, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.service != nil {
		return p.service, nil
	}
	if p.merchantID == "" {
		return nil, core.NewAuthError(core.CodeAuthRequired,
			"login and resolve the merchant profile before using payments", nil)
	}
	if p.staticQRIS == "" {
		return nil, core.NewConfigError(
			"no static QRIS bound: resolve the merchant profile or call SetStaticQRIS", nil)
	}

	store := p.config.Store
	if store == nil {
		store = payment.NewInMemoryStore()
	}
	var allocator *payment.AmountAllocator
	if p.config.MaxUniqueOffset > 0 {
		a, err := payment.NewAmountAllocator(int64(p.config.MaxUniqueOffset))
		if err != nil {
			return nil, err
		}
		allocator = a
	}

	svc, err := payment.NewService(payment.Options{
		MerchantID: p.merchantID,
		Scope: &core.PaymentScope{
			Provider:   ProviderID,
			AccountID:  p.merchantID,
			MerchantID: p.merchantID,
		},
		Store:         store,
		Feed:          NewTransactionFeed(p.gojekHTTP),
		StaticQris:    p.staticQRIS,
		Allocator:     allocator,
		PollInterval:  durationMs(p.config.PollInterval),
		DefaultExpiry: durationMs(p.config.DefaultExpiry),
		ClockSkew:     durationMs(p.config.ClockSkew),
		Logger:        p.logger,
	})
	if err != nil {
		return nil, err
	}
	p.service = svc
	return svc, nil
}

// CreatePayment creates a payment on the resolved merchant.
func (p *Provider) CreatePayment(ctx context.Context, amount int64, reference string) (*core.Payment, error) {
	svc, err := p.Payments()
	if err != nil {
		return nil, err
	}
	created, err := svc.CreatePayment(ctx, payment.CreatePaymentInput{
		Amount:    amount,
		Reference: reference,
	})
	if err != nil {
		return nil, err
	}
	return &created, nil
}

// CancelPayment cancels a pending payment.
func (p *Provider) CancelPayment(ctx context.Context, id string) (*core.Payment, error) {
	svc, err := p.Payments()
	if err != nil {
		return nil, err
	}
	return svc.CancelPayment(ctx, id)
}

func durationMs(ms int64) time.Duration {
	if ms <= 0 {
		return 0
	}
	return time.Duration(ms) * time.Millisecond
}

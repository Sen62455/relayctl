package httpapi

import (
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Sen62455/relayctl/internal/application"
	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/Sen62455/relayctl/internal/identity"
	"github.com/Sen62455/relayctl/internal/store"
)

const (
	sessionCookieName                   = "relayctl_session"
	integrationRateLimit                = 60
	integrationRateWindow               = time.Minute
	loginFailureLimit                   = 10
	loginIPFailureLimit                 = 50
	loginFailureWindow                  = 5 * time.Minute
	loginLimiterMaxEntries              = 4096
	defaultLoginVerificationConcurrency = 4
	loginVerificationRetry              = time.Second
	principalUser                       = "user"
	principalAPIClient                  = "api_client"
	authRejectionMissing                = "missing_credentials"
	authRejectionInvalid                = "invalid_credentials"
	authRejectionPermission             = "insufficient_permissions"
	authRejectionOrigin                 = "origin_forbidden"
	authRejectionCSRF                   = "csrf_rejected"
	authRejectionRateLimited            = "rate_limited"
)

// ServerOptions configures authentication without changing the legacy
// NewHandler call shape. The command package can pass an observability callback
// without creating an httpapi dependency on the metrics package.
type ServerOptions struct {
	SessionSecure                bool
	AllowRemote                  bool
	TrustedProxyCIDRs            []netip.Prefix
	AuthRejectionRecorder        func(string)
	LoginVerificationConcurrency int
}

// ServerOptionsFromEnvironment preserves the existing constructor while the
// explicit options constructor remains available to production composition.
func ServerOptionsFromEnvironment() ServerOptions {
	trustedProxyCIDRs, _ := ParseTrustedProxyCIDRs(os.Getenv("APIM_TRUSTED_PROXY_CIDRS"))
	return ServerOptions{
		SessionSecure:     environmentBool("APIM_SESSION_SECURE", false, true),
		AllowRemote:       environmentBool("APIM_ALLOW_REMOTE", false, false),
		TrustedProxyCIDRs: trustedProxyCIDRs,
	}
}

// ParseTrustedProxyCIDRs parses the exact proxy networks permitted to assert
// client address headers. Invalid input fails closed and a universal range is
// rejected because it would make every direct peer trusted.
func ParseTrustedProxyCIDRs(raw string) ([]netip.Prefix, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	if len(parts) > 64 {
		return nil, errors.New("trusted proxy CIDR list exceeds 64 entries")
	}
	prefixes := make([]netip.Prefix, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, part := range parts {
		value := strings.TrimSpace(part)
		prefix, err := netip.ParsePrefix(value)
		if err != nil || !prefix.IsValid() || prefix.Addr().Is4In6() || prefix.Bits() == 0 {
			return nil, fmt.Errorf("invalid trusted proxy CIDR %q", value)
		}
		prefix = prefix.Masked()
		key := prefix.String()
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		prefixes = append(prefixes, prefix)
	}
	return prefixes, nil
}

type routePolicy struct {
	permission    string
	principalType string
	public        bool
}

type integrationLimitState struct {
	windowStart time.Time
	requests    int
}

type loginFailureState struct {
	windowStart time.Time
	lastFailure time.Time
	failures    int
	inFlight    int
	generation  uint64
}

type loginAttemptReservation struct {
	client     string
	generation uint64
}

type loginFailureLimiter struct {
	mu             sync.Mutex
	clients        map[string]loginFailureState
	maxEntries     int
	failureLimit   int
	nextGeneration uint64
}

func newLoginFailureLimiter(maxEntries int) *loginFailureLimiter {
	return newLoginFailureLimiterWithLimit(maxEntries, loginFailureLimit)
}

func newLoginFailureLimiterWithLimit(maxEntries, failureLimit int) *loginFailureLimiter {
	if maxEntries < 1 {
		maxEntries = 1
	}
	if failureLimit < 1 {
		failureLimit = 1
	}
	return &loginFailureLimiter{clients: make(map[string]loginFailureState), maxEntries: maxEntries, failureLimit: failureLimit}
}

func (limiter *loginFailureLimiter) Allow(client string, now time.Time) (bool, time.Duration) {
	limiter.mu.Lock()
	defer limiter.mu.Unlock()
	state, exists := limiter.clients[client]
	if !exists {
		return true, 0
	}
	if now.Before(state.windowStart) || now.Sub(state.windowStart) >= loginFailureWindow {
		delete(limiter.clients, client)
		return true, 0
	}
	if state.failures+state.inFlight < limiter.failureLimit {
		return true, 0
	}
	return false, loginFailureRetryAfter(state, now)
}

func (limiter *loginFailureLimiter) Reserve(client string, now time.Time) (loginAttemptReservation, bool, time.Duration) {
	limiter.mu.Lock()
	defer limiter.mu.Unlock()
	state, exists := limiter.clients[client]
	if !exists || now.Before(state.windowStart) || now.Sub(state.windowStart) >= loginFailureWindow {
		limiter.nextGeneration++
		state = loginFailureState{windowStart: now, generation: limiter.nextGeneration}
	}
	if state.failures+state.inFlight >= limiter.failureLimit {
		return loginAttemptReservation{}, false, loginFailureRetryAfter(state, now)
	}
	if !exists && !limiter.ensureCapacityLocked() {
		return loginAttemptReservation{}, false, loginVerificationRetry
	}
	state.inFlight++
	limiter.clients[client] = state
	return loginAttemptReservation{client: client, generation: state.generation}, true, 0
}

func (limiter *loginFailureLimiter) Fail(reservation loginAttemptReservation, now time.Time) {
	limiter.mu.Lock()
	defer limiter.mu.Unlock()
	state, exists := limiter.clients[reservation.client]
	if !exists || state.generation != reservation.generation {
		return
	}
	if state.inFlight > 0 {
		state.inFlight--
	}
	state.failures++
	state.lastFailure = now
	limiter.clients[reservation.client] = state
}

func (limiter *loginFailureLimiter) Release(reservation loginAttemptReservation) {
	limiter.mu.Lock()
	defer limiter.mu.Unlock()
	state, exists := limiter.clients[reservation.client]
	if !exists || state.generation != reservation.generation {
		return
	}
	if state.inFlight > 0 {
		state.inFlight--
	}
	if state.failures == 0 && state.inFlight == 0 {
		delete(limiter.clients, reservation.client)
		return
	}
	limiter.clients[reservation.client] = state
}

func (limiter *loginFailureLimiter) Failure(client string, now time.Time) {
	limiter.mu.Lock()
	defer limiter.mu.Unlock()
	state, exists := limiter.clients[client]
	if state.windowStart.IsZero() || now.Before(state.windowStart) || now.Sub(state.windowStart) >= loginFailureWindow {
		limiter.nextGeneration++
		state = loginFailureState{windowStart: now, generation: limiter.nextGeneration}
	}
	state.failures++
	state.lastFailure = now
	if !exists && !limiter.ensureCapacityLocked() {
		return
	}
	limiter.clients[client] = state
}

func (limiter *loginFailureLimiter) Success(client string) {
	limiter.mu.Lock()
	delete(limiter.clients, client)
	limiter.mu.Unlock()
}

func (limiter *loginFailureLimiter) ensureCapacityLocked() bool {
	if len(limiter.clients) < limiter.maxEntries {
		return true
	}
	oldestClient := ""
	var oldest time.Time
	for candidate, state := range limiter.clients {
		if state.inFlight > 0 {
			continue
		}
		candidateTime := state.lastFailure
		if candidateTime.IsZero() {
			candidateTime = state.windowStart
		}
		if oldestClient == "" || candidateTime.Before(oldest) {
			oldestClient, oldest = candidate, candidateTime
		}
	}
	if oldestClient == "" {
		return false
	}
	delete(limiter.clients, oldestClient)
	return true
}

func loginFailureRetryAfter(state loginFailureState, now time.Time) time.Duration {
	retryAfter := loginFailureWindow - now.Sub(state.windowStart)
	if retryAfter < time.Second {
		return time.Second
	}
	return retryAfter
}

type integrationRequestLimiter struct {
	mu      sync.Mutex
	clients map[string]integrationLimitState
}

func newIntegrationRequestLimiter() *integrationRequestLimiter {
	return &integrationRequestLimiter{clients: make(map[string]integrationLimitState)}
}

func (limiter *integrationRequestLimiter) Allow(clientID string, now time.Time) (bool, time.Duration) {
	limiter.mu.Lock()
	defer limiter.mu.Unlock()
	state := limiter.clients[clientID]
	if state.windowStart.IsZero() || now.Sub(state.windowStart) >= integrationRateWindow || now.Before(state.windowStart) {
		state = integrationLimitState{windowStart: now}
	}
	if state.requests >= integrationRateLimit {
		retryAfter := integrationRateWindow - now.Sub(state.windowStart)
		if retryAfter < time.Second {
			retryAfter = time.Second
		}
		return false, retryAfter
	}
	state.requests++
	limiter.clients[clientID] = state
	if len(limiter.clients) > 1024 {
		for id, candidate := range limiter.clients {
			if now.Sub(candidate.windowStart) > 2*integrationRateWindow {
				delete(limiter.clients, id)
			}
		}
	}
	return true, 0
}

func (s *Server) registerSecurityRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/auth/status", s.authStatus)
	mux.HandleFunc("POST /api/v1/auth/setup", s.setupOwner)
	mux.HandleFunc("POST /api/v1/auth/login", s.login)
	mux.HandleFunc("POST /api/v1/auth/logout", s.logout)
	mux.HandleFunc("POST /api/v1/auth/change-password", s.changeOwnPassword)
	mux.HandleFunc("GET /api/v1/security/overview", s.securityOverview)
	mux.HandleFunc("GET /api/v1/security/roles", s.listSecurityRoles)
	mux.HandleFunc("GET /api/v1/security/users", s.listSecurityUsers)
	mux.HandleFunc("POST /api/v1/security/users", s.createSecurityUser)
	mux.HandleFunc("PATCH /api/v1/security/users/{id}", s.updateSecurityUser)
	mux.HandleFunc("POST /api/v1/security/users/{id}/reset-password", s.resetSecurityUserPassword)
	mux.HandleFunc("GET /api/v1/security/api-clients", s.listAPIClients)
	mux.HandleFunc("POST /api/v1/security/api-clients", s.createAPIClient)
	mux.HandleFunc("PATCH /api/v1/security/api-clients/{id}", s.updateAPIClient)
	mux.HandleFunc("POST /api/v1/security/api-clients/{id}/rotate", s.rotateAPIClient)
	mux.HandleFunc("GET /api/v1/security/audits", s.listSecurityAudits)
	mux.HandleFunc("GET /api/v1/operations/overview", s.operationsOverview)
	mux.HandleFunc("GET /api/v1/operations/retention", s.getRetentionPolicy)
	mux.HandleFunc("PUT /api/v1/operations/retention", s.updateRetentionPolicy)
	mux.HandleFunc("POST /api/v1/operations/retention/run", s.runRetention)
	mux.HandleFunc("GET /api/v1/operations/maintenance-runs", s.listMaintenanceRuns)
	mux.HandleFunc("GET /api/v1/system/upgrade", s.upgradeStatus)
	mux.HandleFunc("POST /api/v1/system/upgrade/check", s.checkUpgrade)
	mux.HandleFunc("POST /api/v1/integrations/events", s.publishIntegrationEvents)
}

func (s *Server) authStatus(w http.ResponseWriter, r *http.Request) {
	principal, ok := identity.PrincipalFromContext(r.Context())
	var value *domain.Principal
	if ok {
		value = &principal
	}
	status, err := s.service.AuthStatus(r.Context(), value)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": status})
}

func (s *Server) setupOwner(w http.ResponseWriter, r *http.Request) {
	var input application.SetupInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if _, err := s.service.SetupOwner(r.Context(), input); err != nil {
		s.writeError(w, err)
		return
	}
	result, err := s.service.Login(r.Context(), application.LoginInput{Username: input.Username, Password: input.Password})
	if err != nil {
		s.writeError(w, err)
		return
	}
	s.setSessionCookie(w, result.Token, result.ExpiresAt)
	writeJSON(w, http.StatusCreated, map[string]any{"data": result})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	clientIP := s.loginClientIP(r)
	ipReservation, allowed, retryAfter := s.loginIPLimiter.Reserve(clientIP, time.Now())
	if !allowed {
		s.rejectRateLimitedLogin(w, retryAfter)
		return
	}
	var input application.LoginInput
	if err := decodeJSON(w, r, &input); err != nil {
		s.loginIPLimiter.Release(ipReservation)
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "login request is invalid")
		return
	}
	clientKey := loginIdentityKey(clientIP, input.Username)
	clientReservation, allowed, retryAfter := s.loginLimiter.Reserve(clientKey, time.Now())
	if !allowed {
		s.loginIPLimiter.Release(ipReservation)
		s.rejectRateLimitedLogin(w, retryAfter)
		return
	}
	if !s.acquireLoginVerification() {
		s.loginLimiter.Release(clientReservation)
		s.loginIPLimiter.Release(ipReservation)
		s.rejectRateLimitedLogin(w, loginVerificationRetry)
		return
	}
	result, err := func() (application.LoginResult, error) {
		defer s.releaseLoginVerification()
		return s.service.Login(r.Context(), input)
	}()
	if err != nil {
		if errors.Is(err, store.ErrUnavailable) {
			s.loginLimiter.Release(clientReservation)
			s.loginIPLimiter.Release(ipReservation)
			s.writeError(w, err)
			return
		}
		now := time.Now()
		s.loginLimiter.Fail(clientReservation, now)
		s.loginIPLimiter.Fail(ipReservation, now)
		s.recordAuthRejection(authRejectionInvalid)
		writeAPIError(w, http.StatusUnauthorized, "invalid_credentials", "invalid username or password")
		return
	}
	s.loginLimiter.Success(clientKey)
	s.loginIPLimiter.Release(ipReservation)
	s.setSessionCookie(w, result.Token, result.ExpiresAt)
	writeJSON(w, http.StatusOK, map[string]any{"data": result})
}

func (s *Server) acquireLoginVerification() bool {
	if s.loginVerificationSlots == nil {
		return true
	}
	select {
	case s.loginVerificationSlots <- struct{}{}:
		return true
	default:
		return false
	}
}

func (s *Server) releaseLoginVerification() {
	if s.loginVerificationSlots != nil {
		<-s.loginVerificationSlots
	}
}

func (s *Server) rejectRateLimitedLogin(w http.ResponseWriter, retryAfter time.Duration) {
	s.recordAuthRejection(authRejectionRateLimited)
	seconds := int64((retryAfter + time.Second - 1) / time.Second)
	w.Header().Set("Retry-After", strconv.FormatInt(seconds, 10))
	writeAPIError(w, http.StatusTooManyRequests, "rate_limited", "too many failed login attempts")
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if !emptyRequestBody(w, r, "logout request body must be empty") {
		return
	}
	principal, _ := identity.PrincipalFromContext(r.Context())
	if err := s.service.Logout(r.Context(), principal.SessionID); err != nil {
		s.writeError(w, err)
		return
	}
	s.clearSessionCookie(w)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) changeOwnPassword(w http.ResponseWriter, r *http.Request) {
	var input application.ChangePasswordInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	user, rotated, err := s.service.ChangeOwnPassword(r.Context(), input)
	if err != nil {
		if user.ID != "" {
			s.clearSessionCookie(w)
		}
		s.writeError(w, err)
		return
	}
	s.setSessionCookie(w, rotated.Token, rotated.ExpiresAt)
	writeJSON(w, http.StatusOK, map[string]any{"data": user})
}

func (s *Server) securityOverview(w http.ResponseWriter, r *http.Request) {
	value, err := s.service.OperationsOverview(r.Context())
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": value})
}

func (s *Server) listSecurityRoles(w http.ResponseWriter, r *http.Request) {
	value, err := s.service.ListRoles(r.Context())
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": value})
}

func (s *Server) listSecurityUsers(w http.ResponseWriter, r *http.Request) {
	value, err := s.service.ListUsers(r.Context())
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": value})
}

func (s *Server) createSecurityUser(w http.ResponseWriter, r *http.Request) {
	var input application.CreateUserInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	value, err := s.service.CreateUser(r.Context(), input)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"data": value})
}

func (s *Server) updateSecurityUser(w http.ResponseWriter, r *http.Request) {
	var input application.UpdateUserInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	value, err := s.service.UpdateUser(r.Context(), r.PathValue("id"), input)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": value})
}

func (s *Server) resetSecurityUserPassword(w http.ResponseWriter, r *http.Request) {
	var input application.ResetPasswordInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	value, err := s.service.ResetUserPassword(r.Context(), r.PathValue("id"), input)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": value})
}

func (s *Server) listAPIClients(w http.ResponseWriter, r *http.Request) {
	value, err := s.service.ListAPIClients(r.Context())
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": value})
}

func (s *Server) createAPIClient(w http.ResponseWriter, r *http.Request) {
	var input application.APIClientInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	value, err := s.service.CreateAPIClient(r.Context(), input)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"data": value})
}

func (s *Server) updateAPIClient(w http.ResponseWriter, r *http.Request) {
	var input application.APIClientInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	value, err := s.service.UpdateAPIClient(r.Context(), r.PathValue("id"), input)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": value})
}

func (s *Server) rotateAPIClient(w http.ResponseWriter, r *http.Request) {
	var input application.RotateAPIClientInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	value, err := s.service.RotateAPIClient(r.Context(), r.PathValue("id"), input)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": value})
}

func (s *Server) listSecurityAudits(w http.ResponseWriter, r *http.Request) {
	limit := 100
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 500 {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "limit must be between 1 and 500")
			return
		}
		limit = parsed
	}
	value, err := s.service.ListSecurityAudits(r.Context(), limit)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": value})
}

func (s *Server) operationsOverview(w http.ResponseWriter, r *http.Request) {
	value, err := s.service.OperationsOverview(r.Context())
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": value})
}

func (s *Server) getRetentionPolicy(w http.ResponseWriter, r *http.Request) {
	overview, err := s.service.OperationsOverview(r.Context())
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": overview.RetentionPolicy})
}

type retentionPolicyInput struct {
	Enabled              bool  `json:"enabled"`
	RawRequestDays       int   `json:"rawRequestDays"`
	RollupDays           int   `json:"rollupDays"`
	CollectionRunDays    int   `json:"collectionRunDays"`
	ConfigSnapshotDays   int   `json:"configSnapshotDays"`
	SecurityAuditDays    int   `json:"securityAuditDays"`
	IntegrationEventDays int   `json:"integrationEventDays"`
	Revision             int64 `json:"revision"`
}

func (s *Server) updateRetentionPolicy(w http.ResponseWriter, r *http.Request) {
	var input retentionPolicyInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	value, err := s.service.UpdateRetentionPolicy(r.Context(), domain.DataRetentionPolicy{
		Enabled: input.Enabled, RawRequestDays: input.RawRequestDays, RollupDays: input.RollupDays,
		CollectionRunDays: input.CollectionRunDays, ConfigSnapshotDays: input.ConfigSnapshotDays,
		SecurityAuditDays: input.SecurityAuditDays, IntegrationEventDays: input.IntegrationEventDays,
		Revision: input.Revision,
	})
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": value})
}

func (s *Server) runRetention(w http.ResponseWriter, r *http.Request) {
	if !emptyRequestBody(w, r, "retention run request body must be empty") {
		return
	}
	value, err := s.service.RunRetention(r.Context())
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": value})
}

func (s *Server) listMaintenanceRuns(w http.ResponseWriter, r *http.Request) {
	limit := 100
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 500 {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "limit must be between 1 and 500")
			return
		}
		limit = parsed
	}
	value, err := s.service.ListMaintenanceRuns(r.Context(), limit)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": value})
}

func (s *Server) upgradeStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"data": s.service.UpgradeStatus()})
}

func (s *Server) checkUpgrade(w http.ResponseWriter, r *http.Request) {
	if !emptyRequestBody(w, r, "upgrade check request body must be empty") {
		return
	}
	value, err := s.service.CheckUpgrade(r.Context())
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": value})
}

type integrationEventsInput struct {
	Events []integrationEventInput `json:"events"`
}

type integrationEventInput struct {
	IdempotencyKey string          `json:"idempotencyKey"`
	Type           string          `json:"type"`
	OccurredAt     time.Time       `json:"occurredAt"`
	Severity       string          `json:"severity"`
	Title          string          `json:"title"`
	Summary        *string         `json:"summary"`
	Attributes     *map[string]any `json:"attributes"`
}

func (s *Server) publishIntegrationEvents(w http.ResponseWriter, r *http.Request) {
	var input integrationEventsInput
	if err := decodeJSON(w, r, &input); err != nil {
		var maxBytesError *http.MaxBytesError
		if errors.As(err, &maxBytesError) {
			writeAPIError(w, http.StatusRequestEntityTooLarge, "request_too_large", "integration event request body exceeds 1048576 bytes")
			return
		}
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	events := make([]domain.IntegrationEvent, len(input.Events))
	for index, item := range input.Events {
		if item.Summary == nil || item.Attributes == nil {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "every event requires summary and attributes")
			return
		}
		events[index] = domain.IntegrationEvent{
			IdempotencyKey: item.IdempotencyKey, Type: item.Type, OccurredAt: item.OccurredAt,
			Severity: item.Severity, Title: item.Title, Summary: *item.Summary, Attributes: *item.Attributes,
		}
	}
	value, err := s.service.PublishIntegrationEvents(r.Context(), events)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"data": value})
}

func (s *Server) setSessionCookie(w http.ResponseWriter, token string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookieName, Value: token, Path: "/", Expires: expires.UTC(),
		HttpOnly: true, Secure: s.sessionSecure, SameSite: http.SameSiteStrictMode,
	})
}

func (s *Server) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookieName, Value: "", Path: "/", Expires: time.Unix(1, 0).UTC(), MaxAge: -1,
		HttpOnly: true, Secure: s.sessionSecure, SameSite: http.SameSiteStrictMode,
	})
}

func (s *Server) recordAuthRejection(reason string) {
	if s.authRejectionRecorder != nil {
		s.authRejectionRecorder(reason)
	}
}

func environmentBool(name string, fallback, invalidFallback bool) bool {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		return invalidFallback
	}
	return value
}

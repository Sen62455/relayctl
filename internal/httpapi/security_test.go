package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/application"
	"github.com/Sen62455/relayctl/internal/connectors"
	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/Sen62455/relayctl/internal/identity"
	"github.com/Sen62455/relayctl/internal/secretbox"
	"github.com/Sen62455/relayctl/internal/store"
)

const securityTestPassword = "Security-test-password-42!"

type securityAuditFailureStore struct{ store.Store }

type blockingLoginStore struct {
	store.Store
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (securityAuditFailureStore) RecordSecurityAudit(context.Context, domain.SecurityAuditEvent) error {
	return store.ErrUnavailable
}

func (s *blockingLoginStore) GetUserByUsername(ctx context.Context, username string) (domain.User, error) {
	s.once.Do(func() { close(s.started) })
	select {
	case <-s.release:
	case <-ctx.Done():
		return domain.User{}, ctx.Err()
	}
	return s.Store.GetUserByUsername(ctx, username)
}

func TestServerOptionsFromEnvironmentFailsClosed(t *testing.T) {
	t.Setenv("APIM_SESSION_SECURE", "not-a-boolean")
	t.Setenv("APIM_ALLOW_REMOTE", "not-a-boolean")
	t.Setenv("APIM_TRUSTED_PROXY_CIDRS", "0.0.0.0/0")
	options := ServerOptionsFromEnvironment()
	if !options.SessionSecure || options.AllowRemote || len(options.TrustedProxyCIDRs) != 0 {
		t.Fatalf("invalid security environment did not fail closed: %+v", options)
	}
	t.Setenv("APIM_SESSION_SECURE", "false")
	t.Setenv("APIM_ALLOW_REMOTE", "true")
	t.Setenv("APIM_TRUSTED_PROXY_CIDRS", "127.0.0.1/32, 10.0.0.7/8")
	options = ServerOptionsFromEnvironment()
	if options.SessionSecure || !options.AllowRemote || len(options.TrustedProxyCIDRs) != 2 || options.TrustedProxyCIDRs[1].String() != "10.0.0.0/8" {
		t.Fatalf("valid security environment was not parsed: %+v", options)
	}
}

func TestParseTrustedProxyCIDRsRejectsUnsafeOrAmbiguousInput(t *testing.T) {
	for _, value := range []string{"0.0.0.0/0", "::/0", "198.51.100.4", "not-a-network", "::ffff:192.0.2.1/128", "10.0.0.1/32,"} {
		if prefixes, err := ParseTrustedProxyCIDRs(value); err == nil || len(prefixes) != 0 {
			t.Fatalf("unsafe trusted proxy value %q was accepted: %#v, %v", value, prefixes, err)
		}
	}
}

func TestLoginClientIPHonorsOnlyTrustedProxyChain(t *testing.T) {
	trusted, err := ParseTrustedProxyCIDRs("10.0.0.5/32,192.0.2.10/32")
	if err != nil {
		t.Fatal(err)
	}
	server := &Server{trustedProxyCIDRs: trusted}
	tests := []struct {
		name       string
		remoteAddr string
		forwarded  string
		realIP     string
		want       string
	}{
		{name: "untrusted peer cannot spoof", remoteAddr: "203.0.113.7:44321", forwarded: "198.51.100.8", realIP: "198.51.100.9", want: "203.0.113.7"},
		{name: "trusted direct proxy", remoteAddr: "10.0.0.5:44321", forwarded: "198.51.100.8", want: "198.51.100.8"},
		{name: "walks trusted hops from right", remoteAddr: "10.0.0.5:44321", forwarded: "203.0.113.99, 198.51.100.8, 192.0.2.10", want: "198.51.100.8"},
		{name: "trusted x real ip fallback", remoteAddr: "10.0.0.5:44321", realIP: "2001:db8::8", want: "2001:db8::8"},
		{name: "malformed forwarded chain fails closed", remoteAddr: "10.0.0.5:44321", forwarded: "198.51.100.8, invalid", realIP: "198.51.100.9", want: "10.0.0.5"},
		{name: "all trusted chain fails closed", remoteAddr: "10.0.0.5:44321", forwarded: "192.0.2.10", want: "10.0.0.5"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
			request.RemoteAddr = test.remoteAddr
			if test.forwarded != "" {
				request.Header.Set("X-Forwarded-For", test.forwarded)
			}
			if test.realIP != "" {
				request.Header.Set("X-Real-IP", test.realIP)
			}
			if got := server.loginClientIP(request); got != test.want {
				t.Fatalf("login client IP = %q, want %q", got, test.want)
			}
		})
	}
}

func TestLoginIdentityKeyNormalizesWithoutRetainingUsername(t *testing.T) {
	left := loginIdentityKey("198.51.100.8", " OWNER1 ")
	right := loginIdentityKey("198.51.100.8", "owner1")
	if left != right {
		t.Fatalf("normalized username keys differ: %q != %q", left, right)
	}
	if strings.Contains(strings.ToLower(left), "owner1") {
		t.Fatalf("login limiter key retained the username: %q", left)
	}
	if left == loginIdentityKey("203.0.113.8", "owner1") || left == loginIdentityKey("198.51.100.8", "owner2") {
		t.Fatal("login limiter key did not distinguish client IP and username")
	}
}

func TestAuthSetupLoginStatusAndCookieContract(t *testing.T) {
	service := newHTTPSecurityTestService(t)
	handler := NewHandlerWithOptions(service, []string{"https://relayctl.example.test"}, "second-factor-secret", discardLogger(), ServerOptions{SessionSecure: true, AllowRemote: true})

	statusResponse := serveSecurityRequest(handler, http.MethodGet, "/api/v1/auth/status", nil, nil)
	if statusResponse.Code != http.StatusOK || !strings.Contains(statusResponse.Body.String(), `"setupRequired":true`) {
		t.Fatalf("initial auth status = %d %s", statusResponse.Code, statusResponse.Body.String())
	}
	protectedResponse := serveSecurityRequest(handler, http.MethodGet, "/api/v1/dashboard/overview", nil, nil)
	if protectedResponse.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous dashboard status = %d", protectedResponse.Code)
	}

	setupBody := `{"username":"owner1","displayName":"Owner One","password":"` + securityTestPassword + `"}`
	remoteSetup := serveSecurityRequest(handler, http.MethodPost, "/api/v1/auth/setup", strings.NewReader(setupBody), func(request *http.Request) {
		request.Host = "relayctl.example.test"
		request.Header.Set("Origin", "https://relayctl.example.test")
	})
	if remoteSetup.Code != http.StatusForbidden || !strings.Contains(remoteSetup.Body.String(), `"code":"setup_loopback_required"`) {
		t.Fatalf("remote setup was not rejected: %d %s", remoteSetup.Code, remoteSetup.Body.String())
	}
	spoofedHostSetup := serveSecurityRequest(handler, http.MethodPost, "/api/v1/auth/setup", strings.NewReader(setupBody), func(request *http.Request) {
		request.RemoteAddr = "198.51.100.42:43123"
	})
	if spoofedHostSetup.Code != http.StatusForbidden || !strings.Contains(spoofedHostSetup.Body.String(), `"code":"setup_loopback_required"`) {
		t.Fatalf("remote setup with forged loopback Host was not rejected: %d %s", spoofedHostSetup.Code, spoofedHostSetup.Body.String())
	}
	setupResponse := serveSecurityRequest(handler, http.MethodPost, "/api/v1/auth/setup", strings.NewReader(setupBody), nil)
	if setupResponse.Code != http.StatusCreated {
		t.Fatalf("setup status = %d: %s", setupResponse.Code, setupResponse.Body.String())
	}
	cookies := setupResponse.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("setup cookies = %#v", cookies)
	}
	session := cookies[0]
	if session.Name != sessionCookieName || !session.HttpOnly || !session.Secure || session.SameSite != http.SameSiteStrictMode || session.Path != "/" || session.Value == "" {
		t.Fatalf("unsafe session cookie: %#v", session)
	}
	if strings.Contains(setupResponse.Body.String(), session.Value) || strings.Contains(setupResponse.Body.String(), securityTestPassword) {
		t.Fatalf("setup response leaked authentication material: %s", setupResponse.Body.String())
	}

	authenticatedStatus := serveSecurityRequest(handler, http.MethodGet, "/api/v1/auth/status", nil, func(request *http.Request) {
		request.AddCookie(session)
	})
	if authenticatedStatus.Code != http.StatusOK || !strings.Contains(authenticatedStatus.Body.String(), `"authenticated":true`) || !strings.Contains(authenticatedStatus.Body.String(), `"roleId":"owner"`) {
		t.Fatalf("authenticated status = %d %s", authenticatedStatus.Code, authenticatedStatus.Body.String())
	}

	logoutResponse := serveSecurityRequest(handler, http.MethodPost, "/api/v1/auth/logout", nil, func(request *http.Request) {
		request.Host = "relayctl.example.test"
		request.Header.Set("Origin", "https://relayctl.example.test")
		request.AddCookie(session)
	})
	if logoutResponse.Code != http.StatusNoContent {
		t.Fatalf("logout unexpectedly required operator token: %d %s", logoutResponse.Code, logoutResponse.Body.String())
	}
	cleared := logoutResponse.Result().Cookies()
	if len(cleared) != 1 || cleared[0].MaxAge != -1 {
		t.Fatalf("logout did not clear session cookie: %#v", cleared)
	}

	invalidLogin := serveSecurityRequest(handler, http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"username":"owner1","password":"wrong-password"}`), func(request *http.Request) {
		request.Host = "relayctl.example.test"
		request.Header.Set("Origin", "https://relayctl.example.test")
	})
	if invalidLogin.Code != http.StatusUnauthorized || !strings.Contains(invalidLogin.Body.String(), `"code":"invalid_credentials"`) || strings.Contains(invalidLogin.Body.String(), "wrong-password") {
		t.Fatalf("unsafe login failure = %d %s", invalidLogin.Code, invalidLogin.Body.String())
	}
}

func TestChangePasswordRotatesCurrentCookieAndRevokesEveryOldSession(t *testing.T) {
	service := newHTTPSecurityTestService(t)
	current := setupAndLoginSecurityOwner(t, service)
	other, err := service.Login(context.Background(), application.LoginInput{Username: "owner1", Password: securityTestPassword})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandlerWithOptions(service, nil, "", discardLogger(), ServerOptions{SessionSecure: true})
	changeBody := `{"currentPassword":"` + securityTestPassword + `","newPassword":"Changed-password-84!"}`
	changed := authenticatedSecurityRequest(handler, current.Token, http.MethodPost, "/api/v1/auth/change-password", strings.NewReader(changeBody), nil)
	if changed.Code != http.StatusOK {
		t.Fatalf("password change = %d %s", changed.Code, changed.Body.String())
	}
	cookies := changed.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != sessionCookieName || cookies[0].Value == "" || cookies[0].Value == current.Token || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatalf("password change did not issue a safe rotated cookie: %#v", cookies)
	}
	if strings.Contains(changed.Body.String(), cookies[0].Value) {
		t.Fatalf("password change response leaked rotated session token: %s", changed.Body.String())
	}
	oldCurrent := authenticatedSecurityRequest(handler, current.Token, http.MethodGet, "/api/v1/dashboard/overview", nil, nil)
	if oldCurrent.Code != http.StatusUnauthorized {
		t.Fatalf("pre-change current cookie remained valid: %d %s", oldCurrent.Code, oldCurrent.Body.String())
	}
	oldOther := authenticatedSecurityRequest(handler, other.Token, http.MethodGet, "/api/v1/dashboard/overview", nil, nil)
	if oldOther.Code != http.StatusUnauthorized {
		t.Fatalf("other pre-change cookie remained valid: %d %s", oldOther.Code, oldOther.Body.String())
	}
	rotated := authenticatedSecurityRequest(handler, cookies[0].Value, http.MethodGet, "/api/v1/dashboard/overview", nil, nil)
	if rotated.Code != http.StatusOK {
		t.Fatalf("rotated cookie is unusable: %d %s", rotated.Code, rotated.Body.String())
	}
}

func TestLoginFailureRateLimitIsPerRemoteIPAndDoesNotLeakCredentials(t *testing.T) {
	service := newHTTPSecurityTestService(t)
	setupAndLoginSecurityOwner(t, service)
	var logOutput bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logOutput, &slog.HandlerOptions{Level: slog.LevelDebug}))
	rejectionReasons := make([]string, 0, loginFailureLimit+1)
	handler := NewHandlerWithOptions(service, nil, "", logger, ServerOptions{
		AuthRejectionRecorder: func(reason string) {
			rejectionReasons = append(rejectionReasons, reason)
		},
	})

	const (
		username = "owner1"
		password = "rate-limit-secret-must-not-leak"
		remoteIP = "198.51.100.24:45231"
	)
	usernameVariants := []string{username, " OWNER1 ", "Owner1"}
	for attempt := 0; attempt < loginFailureLimit; attempt++ {
		loginBody := `{"username":"` + usernameVariants[attempt%len(usernameVariants)] + `","password":"` + password + `"}`
		response := serveSecurityRequest(handler, http.MethodPost, "/api/v1/auth/login", strings.NewReader(loginBody), func(request *http.Request) {
			request.RemoteAddr = remoteIP
			request.Header.Set("X-Forwarded-For", fmt.Sprintf("192.0.2.%d", attempt+1))
		})
		if response.Code != http.StatusUnauthorized {
			t.Fatalf("failed login %d status = %d: %s", attempt+1, response.Code, response.Body.String())
		}
	}

	loginBody := `{"username":"` + username + `","password":"` + password + `"}`
	rateLimited := serveSecurityRequest(handler, http.MethodPost, "/api/v1/auth/login", strings.NewReader(loginBody), func(request *http.Request) {
		request.RemoteAddr = remoteIP
		request.Header.Set("X-Forwarded-For", "192.0.2.200")
	})
	if rateLimited.Code != http.StatusTooManyRequests || !strings.Contains(rateLimited.Body.String(), `"code":"rate_limited"`) {
		t.Fatalf("rate-limited login = %d %s", rateLimited.Code, rateLimited.Body.String())
	}
	retryAfter, err := strconv.Atoi(rateLimited.Header().Get("Retry-After"))
	if err != nil || retryAfter < 1 || retryAfter > int(loginFailureWindow/time.Second) {
		t.Fatalf("Retry-After = %q, err=%v", rateLimited.Header().Get("Retry-After"), err)
	}

	otherIP := serveSecurityRequest(handler, http.MethodPost, "/api/v1/auth/login", strings.NewReader(loginBody), func(request *http.Request) {
		request.RemoteAddr = "203.0.113.8:45231"
	})
	if otherIP.Code != http.StatusUnauthorized {
		t.Fatalf("independent client was rate limited: %d %s", otherIP.Code, otherIP.Body.String())
	}

	if len(rejectionReasons) != loginFailureLimit+2 || rejectionReasons[loginFailureLimit] != authRejectionRateLimited {
		t.Fatalf("unexpected rejection reasons: %#v", rejectionReasons)
	}
	for _, output := range append([]string{logOutput.String()}, rejectionReasons...) {
		if strings.Contains(output, username) || strings.Contains(output, password) {
			t.Fatalf("authentication telemetry leaked credentials: %q", output)
		}
	}
}

func TestLoginFailureRateLimitSeparatesClientsBehindTrustedProxy(t *testing.T) {
	service := newHTTPSecurityTestService(t)
	setupAndLoginSecurityOwner(t, service)
	trusted, err := ParseTrustedProxyCIDRs("172.30.77.3/32,172.30.77.1/32")
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandlerWithOptions(service, nil, "", discardLogger(), ServerOptions{TrustedProxyCIDRs: trusted})
	loginBody := `{"username":"owner1","password":"wrong-password"}`
	requestFrom := func(clientIP string) *httptest.ResponseRecorder {
		return serveSecurityRequest(handler, http.MethodPost, "/api/v1/auth/login", strings.NewReader(loginBody), func(request *http.Request) {
			request.RemoteAddr = "172.30.77.3:43123"
			request.Header.Set("X-Forwarded-For", clientIP+", 172.30.77.1")
		})
	}
	for attempt := 0; attempt < loginFailureLimit; attempt++ {
		if response := requestFrom("198.51.100.24"); response.Code != http.StatusUnauthorized {
			t.Fatalf("forwarded failed login %d = %d %s", attempt+1, response.Code, response.Body.String())
		}
	}
	if response := requestFrom("198.51.100.24"); response.Code != http.StatusTooManyRequests {
		t.Fatalf("forwarded client was not rate limited: %d %s", response.Code, response.Body.String())
	}
	if response := requestFrom("203.0.113.8"); response.Code != http.StatusUnauthorized {
		t.Fatalf("independent forwarded client shared a limit: %d %s", response.Code, response.Body.String())
	}
}

func TestLoginIPLimitAggregatesCredentialStuffingAcrossUsernames(t *testing.T) {
	service := newHTTPSecurityTestService(t)
	server := &Server{
		service:        service,
		loginLimiter:   newLoginFailureLimiter(loginLimiterMaxEntries),
		loginIPLimiter: newLoginFailureLimiterWithLimit(loginLimiterMaxEntries, 3),
	}
	handler := http.HandlerFunc(server.login)
	for attempt := 0; attempt < 3; attempt++ {
		body := fmt.Sprintf(`{"username":"unknown-%d","password":"wrong-password"}`, attempt)
		response := serveSecurityRequest(handler, http.MethodPost, "/api/v1/auth/login", strings.NewReader(body), func(request *http.Request) {
			request.RemoteAddr = "198.51.100.44:43123"
		})
		if response.Code != http.StatusUnauthorized {
			t.Fatalf("credential stuffing attempt %d = %d %s", attempt+1, response.Code, response.Body.String())
		}
	}
	blocked := serveSecurityRequest(handler, http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"username":"another-user","password":"wrong-password"}`), func(request *http.Request) {
		request.RemoteAddr = "198.51.100.44:43123"
	})
	if blocked.Code != http.StatusTooManyRequests {
		t.Fatalf("IP-wide credential stuffing limit = %d %s", blocked.Code, blocked.Body.String())
	}
}

func TestLoginFailureLimiterSuccessClearsFailures(t *testing.T) {
	limiter := newLoginFailureLimiter(4)
	now := time.Date(2026, 7, 16, 12, 0, 0, 0, time.UTC)
	for attempt := 0; attempt < loginFailureLimit; attempt++ {
		limiter.Failure("198.51.100.10", now.Add(time.Duration(attempt)*time.Second))
	}
	if allowed, _ := limiter.Allow("198.51.100.10", now.Add(time.Minute)); allowed {
		t.Fatal("client should be rate limited before successful login")
	}
	limiter.Success("198.51.100.10")
	if allowed, retryAfter := limiter.Allow("198.51.100.10", now.Add(time.Minute)); !allowed || retryAfter != 0 {
		t.Fatalf("successful login did not clear failures: allowed=%v retryAfter=%s", allowed, retryAfter)
	}
}

func TestLoginFailureLimiterKeepsBoundedClientState(t *testing.T) {
	const maxEntries = 3
	limiter := newLoginFailureLimiter(maxEntries)
	now := time.Date(2026, 7, 16, 12, 0, 0, 0, time.UTC)
	for client := 0; client < 100; client++ {
		limiter.Failure(strconv.Itoa(client), now.Add(time.Duration(client)*time.Second))
		limiter.mu.Lock()
		entries := len(limiter.clients)
		limiter.mu.Unlock()
		if entries > maxEntries {
			t.Fatalf("limiter state grew beyond %d entries: %d", maxEntries, entries)
		}
	}
}

func TestLoginFailureLimiterReservesConcurrentAttempts(t *testing.T) {
	const limit = 3
	limiter := newLoginFailureLimiterWithLimit(64, limit)
	now := time.Date(2026, 7, 16, 12, 0, 0, 0, time.UTC)
	start := make(chan struct{})
	results := make(chan loginAttemptReservation, 24)
	var workers sync.WaitGroup
	for attempt := 0; attempt < cap(results); attempt++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-start
			reservation, allowed, _ := limiter.Reserve("same-client", now)
			if allowed {
				results <- reservation
			}
		}()
	}
	close(start)
	workers.Wait()
	close(results)
	reservations := make([]loginAttemptReservation, 0, limit)
	for reservation := range results {
		reservations = append(reservations, reservation)
	}
	if len(reservations) != limit {
		t.Fatalf("concurrent reservations = %d, want %d", len(reservations), limit)
	}
	if _, allowed, retryAfter := limiter.Reserve("same-client", now); allowed || retryAfter <= 0 {
		t.Fatalf("reservation limit was bypassed: allowed=%v retryAfter=%s", allowed, retryAfter)
	}
	for _, reservation := range reservations {
		limiter.Release(reservation)
	}
}

func TestLoginVerificationConcurrencyReturnsRateLimitBeforeExpensiveWork(t *testing.T) {
	memory := store.NewMemory()
	bootstrap := application.NewService(memory, nil, nil, false)
	if _, err := bootstrap.SetupOwner(context.Background(), application.SetupInput{Username: "owner1", DisplayName: "Owner", Password: securityTestPassword}); err != nil {
		t.Fatal(err)
	}
	blocking := &blockingLoginStore{Store: memory, started: make(chan struct{}), release: make(chan struct{})}
	service := application.NewService(blocking, nil, nil, false)
	var rejectionMu sync.Mutex
	rejections := map[string]int{}
	handler := NewHandlerWithOptions(service, nil, "", discardLogger(), ServerOptions{
		LoginVerificationConcurrency: 1,
		AuthRejectionRecorder: func(reason string) {
			rejectionMu.Lock()
			rejections[reason]++
			rejectionMu.Unlock()
		},
	})
	firstResult := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		firstResult <- serveSecurityRequest(handler, http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"username":"owner1","password":"wrong-password"}`), func(request *http.Request) {
			request.RemoteAddr = "198.51.100.10:43001"
		})
	}()
	select {
	case <-blocking.started:
	case <-time.After(5 * time.Second):
		t.Fatal("first login did not enter authentication work")
	}
	second := serveSecurityRequest(handler, http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"username":"owner1","password":"wrong-password"}`), func(request *http.Request) {
		request.RemoteAddr = "203.0.113.10:43002"
	})
	if second.Code != http.StatusTooManyRequests || second.Header().Get("Retry-After") != "1" {
		t.Fatalf("concurrent login = %d retry=%q body=%s", second.Code, second.Header().Get("Retry-After"), second.Body.String())
	}
	close(blocking.release)
	first := <-firstResult
	if first.Code != http.StatusUnauthorized {
		t.Fatalf("first login = %d %s", first.Code, first.Body.String())
	}
	rejectionMu.Lock()
	defer rejectionMu.Unlock()
	if rejections[authRejectionRateLimited] != 1 || rejections[authRejectionInvalid] != 1 {
		t.Fatalf("authentication rejection metrics = %#v", rejections)
	}
}

func TestRouteRBACAndOperatorSecondFactor(t *testing.T) {
	service := newHTTPSecurityTestService(t)
	owner := setupAndLoginSecurityOwner(t, service)
	ctx := identity.WithPrincipal(context.Background(), owner.Principal)
	_, err := service.CreateUser(ctx, application.CreateUserInput{
		Username: "viewer1", DisplayName: "Viewer One", Password: securityTestPassword, RoleID: domain.RoleViewer,
	})
	if err != nil {
		t.Fatal(err)
	}
	viewer, err := service.Login(context.Background(), application.LoginInput{Username: "viewer1", Password: securityTestPassword})
	if err != nil {
		t.Fatal(err)
	}
	automation, err := service.CreateAPIClient(ctx, application.APIClientInput{
		Name: "Read automation", Permissions: []string{domain.PermissionDashboardRead},
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandlerWithOptions(service, nil, "operator-second-factor", discardLogger(), ServerOptions{})

	viewerRead := authenticatedSecurityRequest(handler, viewer.Token, http.MethodGet, "/api/v1/dashboard/overview", nil, nil)
	if viewerRead.Code != http.StatusOK {
		t.Fatalf("viewer read status = %d %s", viewerRead.Code, viewerRead.Body.String())
	}
	viewerWrite := authenticatedSecurityRequest(handler, viewer.Token, http.MethodPost, "/api/v1/instances", strings.NewReader(`{}`), nil)
	if viewerWrite.Code != http.StatusForbidden || !strings.Contains(viewerWrite.Body.String(), `"code":"insufficient_permission"`) {
		t.Fatalf("viewer write status = %d %s", viewerWrite.Code, viewerWrite.Body.String())
	}
	automationRead := serveSecurityRequest(handler, http.MethodGet, "/api/v1/dashboard/overview", nil, func(request *http.Request) {
		request.Header.Set("Authorization", "Bearer "+automation.OneTimeSecret)
	})
	if automationRead.Code != http.StatusOK {
		t.Fatalf("API client permission read = %d %s", automationRead.Code, automationRead.Body.String())
	}
	automationSecurity := serveSecurityRequest(handler, http.MethodGet, "/api/v1/security/roles", nil, func(request *http.Request) {
		request.Header.Set("Authorization", "Bearer "+automation.OneTimeSecret)
	})
	if automationSecurity.Code != http.StatusForbidden || !strings.Contains(automationSecurity.Body.String(), `"code":"principal_type_forbidden"`) {
		t.Fatalf("API client security endpoint = %d %s", automationSecurity.Code, automationSecurity.Body.String())
	}
	audits, err := service.ListSecurityAudits(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	deniedActors := map[string]bool{viewer.Principal.ID: false, automation.Client.ID: false}
	for _, event := range audits {
		if event.Action == "auth.authorization_denied" && event.Outcome == "denied" && event.TargetType == "api_route" {
			if _, expected := deniedActors[event.ActorID]; expected {
				deniedActors[event.ActorID] = true
			}
		}
	}
	for actorID, found := range deniedActors {
		if !found {
			t.Fatalf("missing authorization denial audit for actor %s", actorID)
		}
	}
	sessionAsBearer := serveSecurityRequest(handler, http.MethodGet, "/api/v1/dashboard/overview", nil, func(request *http.Request) {
		request.Header.Set("Authorization", "Bearer "+owner.Token)
	})
	if sessionAsBearer.Code != http.StatusUnauthorized {
		t.Fatalf("session token was accepted as Bearer: %d %s", sessionAsBearer.Code, sessionAsBearer.Body.String())
	}

	missingSecondFactor := authenticatedSecurityRequest(handler, owner.Token, http.MethodPost, "/api/v1/alerts/evaluate", nil, nil)
	if missingSecondFactor.Code != http.StatusUnauthorized || !strings.Contains(missingSecondFactor.Body.String(), `"code":"operator_authentication_required"`) {
		t.Fatalf("missing second factor = %d %s", missingSecondFactor.Code, missingSecondFactor.Body.String())
	}
	withSecondFactor := authenticatedSecurityRequest(handler, owner.Token, http.MethodPost, "/api/v1/alerts/evaluate", nil, func(request *http.Request) {
		request.Header.Set(operatorTokenHeader, "operator-second-factor")
	})
	if withSecondFactor.Code != http.StatusOK {
		t.Fatalf("valid second factor = %d %s", withSecondFactor.Code, withSecondFactor.Body.String())
	}
}

func TestRoutePolicyInventoryIncludesAPIClientRotation(t *testing.T) {
	policies := defaultRoutePolicies()
	if len(policies) != 111 {
		t.Fatalf("route policy count=%d, want 111", len(policies))
	}
	policy, ok := policies["POST /api/v1/security/api-clients/{id}/rotate"]
	if !ok || policy.principalType != principalUser || policy.permission != domain.PermissionAPIClientsManage || policy.public {
		t.Fatalf("unsafe API client rotation policy: %+v found=%t", policy, ok)
	}
}

func TestAPIClientRotationEndpointSecurityAndOneTimeSecret(t *testing.T) {
	service := newHTTPSecurityTestService(t)
	owner := setupAndLoginSecurityOwner(t, service)
	ownerCtx := identity.WithPrincipal(context.Background(), owner.Principal)
	viewerUser, err := service.CreateUser(ownerCtx, application.CreateUserInput{
		Username: "viewer1", DisplayName: "Viewer One", Password: securityTestPassword, RoleID: domain.RoleViewer,
	})
	if err != nil {
		t.Fatal(err)
	}
	viewer, err := service.Login(context.Background(), application.LoginInput{Username: viewerUser.Username, Password: securityTestPassword})
	if err != nil {
		t.Fatal(err)
	}
	created, err := service.CreateAPIClient(ownerCtx, application.APIClientInput{
		Name: "Rotating connector", Permissions: []string{domain.PermissionIntegrationsPush},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Authenticate(context.Background(), created.OneTimeSecret); err != nil {
		t.Fatal(err)
	}
	handler := NewHandlerWithOptions(service, nil, "operator-second-factor", discardLogger(), ServerOptions{})
	path := "/api/v1/security/api-clients/" + created.Client.ID + "/rotate"
	body := fmt.Sprintf(`{"revision":%d}`, created.Client.Revision)

	missingOperator := authenticatedSecurityRequest(handler, owner.Token, http.MethodPost, path, strings.NewReader(body), nil)
	if missingOperator.Code != http.StatusUnauthorized || !strings.Contains(missingOperator.Body.String(), `"code":"operator_authentication_required"`) {
		t.Fatalf("rotation without operator token = %d %s", missingOperator.Code, missingOperator.Body.String())
	}
	viewerAttempt := authenticatedSecurityRequest(handler, viewer.Token, http.MethodPost, path, strings.NewReader(body), func(request *http.Request) {
		request.Header.Set(operatorTokenHeader, "operator-second-factor")
	})
	if viewerAttempt.Code != http.StatusForbidden || !strings.Contains(viewerAttempt.Body.String(), `"code":"insufficient_permission"`) {
		t.Fatalf("viewer rotation = %d %s", viewerAttempt.Code, viewerAttempt.Body.String())
	}
	clientAttempt := serveSecurityRequest(handler, http.MethodPost, path, strings.NewReader(body), func(request *http.Request) {
		request.Header.Set("Authorization", "Bearer "+created.OneTimeSecret)
		request.Header.Set(operatorTokenHeader, "operator-second-factor")
	})
	if clientAttempt.Code != http.StatusForbidden || !strings.Contains(clientAttempt.Body.String(), `"code":"principal_type_forbidden"`) {
		t.Fatalf("API client principal rotation = %d %s", clientAttempt.Code, clientAttempt.Body.String())
	}
	unknownField := authenticatedSecurityRequest(handler, owner.Token, http.MethodPost, path, strings.NewReader(fmt.Sprintf(`{"revision":%d,"name":"not-allowed"}`, created.Client.Revision)), func(request *http.Request) {
		request.Header.Set(operatorTokenHeader, "operator-second-factor")
	})
	if unknownField.Code != http.StatusBadRequest {
		t.Fatalf("rotation accepted unknown input = %d %s", unknownField.Code, unknownField.Body.String())
	}

	response := authenticatedSecurityRequest(handler, owner.Token, http.MethodPost, path, strings.NewReader(body), func(request *http.Request) {
		request.Header.Set(operatorTokenHeader, "operator-second-factor")
	})
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), "tokenHash") || strings.Contains(response.Body.String(), created.OneTimeSecret) {
		t.Fatalf("rotation response = %d %s", response.Code, response.Body.String())
	}
	rotated := decodeSecurityData[application.APIClientSecret](t, response)
	if rotated.OneTimeSecret == "" || rotated.Client.ID != created.Client.ID || rotated.Client.Revision != created.Client.Revision+1 || rotated.Client.LastUsedAt != nil {
		t.Fatalf("unexpected rotation response: %+v", rotated)
	}
	if _, err := service.Authenticate(context.Background(), created.OneTimeSecret); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("old endpoint token survived rotation: %v", err)
	}
	if principal, err := service.Authenticate(context.Background(), rotated.OneTimeSecret); err != nil || principal.ID != created.Client.ID {
		t.Fatalf("rotated endpoint token is unusable: principal=%+v err=%v", principal, err)
	}
	stale := authenticatedSecurityRequest(handler, owner.Token, http.MethodPost, path, strings.NewReader(body), func(request *http.Request) {
		request.Header.Set(operatorTokenHeader, "operator-second-factor")
	})
	if stale.Code != http.StatusConflict || strings.Contains(stale.Body.String(), rotated.OneTimeSecret) || strings.Contains(stale.Body.String(), "oneTimeSecret") {
		t.Fatalf("stale rotation = %d %s", stale.Code, stale.Body.String())
	}
	listed := authenticatedSecurityRequest(handler, owner.Token, http.MethodGet, "/api/v1/security/api-clients", nil, nil)
	if listed.Code != http.StatusOK || strings.Contains(listed.Body.String(), rotated.OneTimeSecret) || strings.Contains(listed.Body.String(), "tokenHash") {
		t.Fatalf("API client list leaked rotated token: %d %s", listed.Code, listed.Body.String())
	}
	audits, err := service.ListSecurityAudits(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	rotationAudits := 0
	for _, audit := range audits {
		if audit.Action == "api_clients.rotate" && audit.TargetID == created.Client.ID {
			rotationAudits++
		}
	}
	if rotationAudits != 1 {
		t.Fatalf("rotation audit count=%d, want 1", rotationAudits)
	}
}

func TestAuthorizationDenialFailsClosedWhenAuditStorageIsUnavailable(t *testing.T) {
	memory := store.NewMemory()
	service := application.NewService(memory, nil, nil, false)
	owner, err := service.SetupOwner(context.Background(), application.SetupInput{Username: "owner", DisplayName: "Owner", Password: securityTestPassword})
	if err != nil {
		t.Fatal(err)
	}
	ownerLogin, err := service.Login(context.Background(), application.LoginInput{Username: owner.Username, Password: securityTestPassword})
	if err != nil {
		t.Fatal(err)
	}
	ownerCtx := identity.WithPrincipal(context.Background(), ownerLogin.Principal)
	if _, err := service.CreateUser(ownerCtx, application.CreateUserInput{Username: "viewer1", DisplayName: "Viewer", Password: securityTestPassword, RoleID: domain.RoleViewer}); err != nil {
		t.Fatal(err)
	}
	viewer, err := service.Login(context.Background(), application.LoginInput{Username: "viewer1", Password: securityTestPassword})
	if err != nil {
		t.Fatal(err)
	}
	failingService := application.NewService(securityAuditFailureStore{Store: memory}, nil, nil, false)
	handler := NewHandlerWithOptions(failingService, nil, "", discardLogger(), ServerOptions{})
	response := authenticatedSecurityRequest(handler, viewer.Token, http.MethodPost, "/api/v1/instances", strings.NewReader(`{}`), nil)
	if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), `"code":"audit_unavailable"`) {
		t.Fatalf("authorization denial did not fail closed: %d %s", response.Code, response.Body.String())
	}
}

func TestIntegrationBearerContractIdempotencyAndRateLimit(t *testing.T) {
	service := newHTTPSecurityTestService(t)
	owner := setupAndLoginSecurityOwner(t, service)
	ctx := identity.WithPrincipal(context.Background(), owner.Principal)
	clientSecret, err := service.CreateAPIClient(ctx, application.APIClientInput{
		Name: "Webhook connector", Permissions: []string{domain.PermissionIntegrationsPush},
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandlerWithOptions(service, []string{"https://relayctl.example.test"}, "operator-second-factor", discardLogger(), ServerOptions{AllowRemote: true})
	eventBody := `{"events":[{"idempotencyKey":"vendor-42","type":"vendor.account.down","occurredAt":"2026-07-16T01:02:03Z","severity":"critical","title":"Account down","summary":"Scheduling stopped","attributes":{"accountId":"42"}}]}`

	publish := func() *httptest.ResponseRecorder {
		return serveSecurityRequest(handler, http.MethodPost, "/api/v1/integrations/events", strings.NewReader(eventBody), func(request *http.Request) {
			request.Host = "relayctl.example.test"
			request.RemoteAddr = "198.51.100.21:43123"
			request.Header.Set("Authorization", "Bearer "+clientSecret.OneTimeSecret)
		})
	}
	first := publish()
	if first.Code != http.StatusAccepted || !strings.Contains(first.Body.String(), `"accepted":1`) || !strings.Contains(first.Body.String(), `"status":"accepted"`) {
		t.Fatalf("first publish = %d %s", first.Code, first.Body.String())
	}
	second := publish()
	if second.Code != http.StatusAccepted || !strings.Contains(second.Body.String(), `"duplicates":1`) || !strings.Contains(second.Body.String(), `"status":"duplicate"`) {
		t.Fatalf("duplicate publish = %d %s", second.Code, second.Body.String())
	}

	sessionToIntegration := authenticatedSecurityRequest(handler, owner.Token, http.MethodPost, "/api/v1/integrations/events", strings.NewReader(eventBody), func(request *http.Request) {
		request.Host = "relayctl.example.test"
	})
	if sessionToIntegration.Code != http.StatusForbidden || !strings.Contains(sessionToIntegration.Body.String(), `"code":"principal_type_forbidden"`) {
		t.Fatalf("session integration status = %d %s", sessionToIntegration.Code, sessionToIntegration.Body.String())
	}
	bearerToDashboard := serveSecurityRequest(handler, http.MethodGet, "/api/v1/dashboard/overview", nil, func(request *http.Request) {
		request.Header.Set("Authorization", "Bearer "+clientSecret.OneTimeSecret)
	})
	if bearerToDashboard.Code != http.StatusForbidden || !strings.Contains(bearerToDashboard.Body.String(), `"code":"insufficient_permission"`) {
		t.Fatalf("connector dashboard status = %d %s", bearerToDashboard.Code, bearerToDashboard.Body.String())
	}
	invalidBearer := serveSecurityRequest(handler, http.MethodPost, "/api/v1/integrations/events", strings.NewReader(eventBody), func(request *http.Request) {
		request.Host = "relayctl.example.test"
		request.Header.Set("Authorization", "Bearer rctl_invalid-token-value-123456789")
	})
	if invalidBearer.Code != http.StatusUnauthorized || invalidBearer.Header().Get("WWW-Authenticate") == "" {
		t.Fatalf("invalid bearer response = %d %#v", invalidBearer.Code, invalidBearer.Header())
	}

	missingFields := serveSecurityRequest(handler, http.MethodPost, "/api/v1/integrations/events", strings.NewReader(`{"events":[{"idempotencyKey":"missing","type":"vendor.test","occurredAt":"2026-07-16T01:02:03Z","severity":"info","title":"Missing fields"}]}`), func(request *http.Request) {
		request.Host = "relayctl.example.test"
		request.Header.Set("Authorization", "Bearer "+clientSecret.OneTimeSecret)
	})
	if missingFields.Code != http.StatusBadRequest {
		t.Fatalf("missing integration fields = %d %s", missingFields.Code, missingFields.Body.String())
	}

	oversizedBody := `{"events":[],"padding":"` + strings.Repeat("x", 1<<20) + `"}`
	oversized := serveSecurityRequest(handler, http.MethodPost, "/api/v1/integrations/events", strings.NewReader(oversizedBody), func(request *http.Request) {
		request.Host = "relayctl.example.test"
		request.Header.Set("Authorization", "Bearer "+clientSecret.OneTimeSecret)
	})
	if oversized.Code != http.StatusRequestEntityTooLarge || !strings.Contains(oversized.Body.String(), `"code":"request_too_large"`) {
		t.Fatalf("oversized integration request = %d %s", oversized.Code, oversized.Body.String())
	}

	rateClient, err := service.CreateAPIClient(ctx, application.APIClientInput{Name: "Rate test", Permissions: []string{domain.PermissionIntegrationsPush}})
	if err != nil {
		t.Fatal(err)
	}
	for index := 0; index < integrationRateLimit; index++ {
		response := serveSecurityRequest(handler, http.MethodPost, "/api/v1/integrations/events", strings.NewReader(eventBody), func(request *http.Request) {
			request.Host = "relayctl.example.test"
			request.Header.Set("Authorization", "Bearer "+rateClient.OneTimeSecret)
		})
		if response.Code != http.StatusAccepted {
			t.Fatalf("rate request %d = %d %s", index, response.Code, response.Body.String())
		}
	}
	rateLimited := serveSecurityRequest(handler, http.MethodPost, "/api/v1/integrations/events", strings.NewReader(eventBody), func(request *http.Request) {
		request.Host = "relayctl.example.test"
		request.Header.Set("Authorization", "Bearer "+rateClient.OneTimeSecret)
	})
	if rateLimited.Code != http.StatusTooManyRequests || rateLimited.Header().Get("Retry-After") == "" {
		t.Fatalf("rate limit response = %d %#v %s", rateLimited.Code, rateLimited.Header(), rateLimited.Body.String())
	}
	if seconds, parseErr := strconv.Atoi(rateLimited.Header().Get("Retry-After")); parseErr != nil || seconds < 1 || seconds > 60 {
		t.Fatalf("invalid Retry-After = %q", rateLimited.Header().Get("Retry-After"))
	}
}

func TestRemoteSessionCSRFAndCORSBoundary(t *testing.T) {
	service := newHTTPSecurityTestService(t)
	owner := setupAndLoginSecurityOwner(t, service)
	rejections := make(map[string]int)
	handler := NewHandlerWithOptions(service, []string{"https://relayctl.example.test"}, "", discardLogger(), ServerOptions{
		AllowRemote: true,
		AuthRejectionRecorder: func(reason string) {
			rejections[reason]++
		},
	})

	withoutOrigin := authenticatedSecurityRequest(handler, owner.Token, http.MethodPost, "/api/v1/alerts/evaluate", nil, func(request *http.Request) {
		request.Host = "relayctl.example.test"
	})
	if withoutOrigin.Code != http.StatusForbidden || !strings.Contains(withoutOrigin.Body.String(), `"code":"csrf_rejected"`) {
		t.Fatalf("remote cookie write without origin = %d %s", withoutOrigin.Code, withoutOrigin.Body.String())
	}
	allowed := authenticatedSecurityRequest(handler, owner.Token, http.MethodPost, "/api/v1/alerts/evaluate", nil, func(request *http.Request) {
		request.Host = "relayctl.example.test"
		request.Header.Set("Origin", "https://relayctl.example.test")
	})
	if allowed.Code != http.StatusOK || allowed.Header().Get("Access-Control-Allow-Credentials") != "true" || allowed.Header().Get("Access-Control-Allow-Origin") != "https://relayctl.example.test" {
		t.Fatalf("allowed remote session write = %d %#v %s", allowed.Code, allowed.Header(), allowed.Body.String())
	}
	crossSite := authenticatedSecurityRequest(handler, owner.Token, http.MethodPost, "/api/v1/alerts/evaluate", nil, func(request *http.Request) {
		request.Host = "relayctl.example.test"
		request.Header.Set("Origin", "https://relayctl.example.test")
		request.Header.Set("Sec-Fetch-Site", "cross-site")
	})
	if crossSite.Code != http.StatusForbidden || rejections[authRejectionCSRF] < 2 {
		t.Fatalf("cross-site response = %d, rejections = %#v", crossSite.Code, rejections)
	}
	preflight := serveSecurityRequest(handler, http.MethodOptions, "/api/v1/alerts/evaluate", nil, func(request *http.Request) {
		request.Host = "relayctl.example.test"
		request.Header.Set("Origin", "https://relayctl.example.test")
	})
	if preflight.Code != http.StatusNoContent || !strings.Contains(preflight.Header().Get("Access-Control-Allow-Headers"), "Authorization") {
		t.Fatalf("preflight response = %d %#v", preflight.Code, preflight.Header())
	}
}

func TestPasswordChangeRequiredSessionIsRestricted(t *testing.T) {
	service := newHTTPSecurityTestService(t)
	owner := setupAndLoginSecurityOwner(t, service)
	ctx := identity.WithPrincipal(context.Background(), owner.Principal)
	_, err := service.CreateUser(ctx, application.CreateUserInput{
		Username: "rotate1", DisplayName: "Rotate Password", Password: securityTestPassword,
		RoleID: domain.RoleViewer, MustChangePassword: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	login, err := service.Login(context.Background(), application.LoginInput{Username: "rotate1", Password: securityTestPassword})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandlerWithOptions(service, nil, "", discardLogger(), ServerOptions{})
	blocked := authenticatedSecurityRequest(handler, login.Token, http.MethodGet, "/api/v1/dashboard/overview", nil, nil)
	if blocked.Code != http.StatusForbidden || !strings.Contains(blocked.Body.String(), `"code":"password_change_required"`) {
		t.Fatalf("password-change restriction = %d %s", blocked.Code, blocked.Body.String())
	}
	changeBody := `{"currentPassword":"` + securityTestPassword + `","newPassword":"Changed-password-84!"}`
	changed := authenticatedSecurityRequest(handler, login.Token, http.MethodPost, "/api/v1/auth/change-password", strings.NewReader(changeBody), nil)
	if changed.Code != http.StatusOK {
		t.Fatalf("password change = %d %s", changed.Code, changed.Body.String())
	}
	rotatedCookies := changed.Result().Cookies()
	if len(rotatedCookies) != 1 || rotatedCookies[0].Value == "" || rotatedCookies[0].Value == login.Token {
		t.Fatalf("password-change-required flow did not rotate its cookie: %#v", rotatedCookies)
	}
	if old := authenticatedSecurityRequest(handler, login.Token, http.MethodGet, "/api/v1/dashboard/overview", nil, nil); old.Code != http.StatusUnauthorized {
		t.Fatalf("old password-change-required cookie survived: %d %s", old.Code, old.Body.String())
	}
	after := authenticatedSecurityRequest(handler, rotatedCookies[0].Value, http.MethodGet, "/api/v1/dashboard/overview", nil, nil)
	if after.Code != http.StatusOK {
		t.Fatalf("post-change dashboard = %d %s", after.Code, after.Body.String())
	}
}

func TestSecurityAndOperationsEndpointContracts(t *testing.T) {
	service := newHTTPSecurityTestService(t)
	owner := setupAndLoginSecurityOwner(t, service)
	handler := NewHandlerWithOptions(service, nil, "", discardLogger(), ServerOptions{})

	roles := authenticatedSecurityRequest(handler, owner.Token, http.MethodGet, "/api/v1/security/roles", nil, nil)
	if roles.Code != http.StatusOK || !strings.Contains(roles.Body.String(), `"id":"owner"`) {
		t.Fatalf("roles response = %d %s", roles.Code, roles.Body.String())
	}
	createUserBody := `{"username":"operator1","displayName":"Operator One","password":"` + securityTestPassword + `","roleId":"operator","mustChangePassword":true}`
	createdUser := authenticatedSecurityRequest(handler, owner.Token, http.MethodPost, "/api/v1/security/users", strings.NewReader(createUserBody), nil)
	if createdUser.Code != http.StatusCreated || strings.Contains(createdUser.Body.String(), securityTestPassword) || strings.Contains(createdUser.Body.String(), "passwordHash") {
		t.Fatalf("create user response = %d %s", createdUser.Code, createdUser.Body.String())
	}

	clientBody := `{"name":"SDK client","permissions":["integrations.publish"]}`
	createdClient := authenticatedSecurityRequest(handler, owner.Token, http.MethodPost, "/api/v1/security/api-clients", strings.NewReader(clientBody), nil)
	if createdClient.Code != http.StatusCreated {
		t.Fatalf("create API client = %d %s", createdClient.Code, createdClient.Body.String())
	}
	var secretEnvelope struct {
		Data application.APIClientSecret `json:"data"`
	}
	if err := json.Unmarshal(createdClient.Body.Bytes(), &secretEnvelope); err != nil || secretEnvelope.Data.OneTimeSecret == "" {
		t.Fatalf("decode one-time API client token: %+v err=%v", secretEnvelope, err)
	}
	listedClients := authenticatedSecurityRequest(handler, owner.Token, http.MethodGet, "/api/v1/security/api-clients", nil, nil)
	if listedClients.Code != http.StatusOK || strings.Contains(listedClients.Body.String(), secretEnvelope.Data.OneTimeSecret) || strings.Contains(listedClients.Body.String(), "tokenHash") {
		t.Fatalf("API client list leaked token: %d %s", listedClients.Code, listedClients.Body.String())
	}

	retention := authenticatedSecurityRequest(handler, owner.Token, http.MethodGet, "/api/v1/operations/retention", nil, nil)
	if retention.Code != http.StatusOK {
		t.Fatalf("retention read = %d %s", retention.Code, retention.Body.String())
	}
	current := decodeSecurityData[domain.DataRetentionPolicy](t, retention)
	current.RawRequestDays = 45
	current.RollupDays = 400
	encodedPolicy, err := json.Marshal(retentionPolicyInput{
		Enabled: current.Enabled, RawRequestDays: current.RawRequestDays, RollupDays: current.RollupDays,
		CollectionRunDays: current.CollectionRunDays, ConfigSnapshotDays: current.ConfigSnapshotDays,
		SecurityAuditDays: current.SecurityAuditDays, IntegrationEventDays: current.IntegrationEventDays,
		Revision: current.Revision,
	})
	if err != nil {
		t.Fatal(err)
	}
	updatedRetention := authenticatedSecurityRequest(handler, owner.Token, http.MethodPut, "/api/v1/operations/retention", bytes.NewReader(encodedPolicy), nil)
	if updatedRetention.Code != http.StatusOK || !strings.Contains(updatedRetention.Body.String(), `"rawRequestDays":45`) {
		t.Fatalf("retention update = %d %s", updatedRetention.Code, updatedRetention.Body.String())
	}
	retentionRun := authenticatedSecurityRequest(handler, owner.Token, http.MethodPost, "/api/v1/operations/retention/run", nil, nil)
	if retentionRun.Code != http.StatusOK {
		t.Fatalf("retention run = %d %s", retentionRun.Code, retentionRun.Body.String())
	}

	upgrade := authenticatedSecurityRequest(handler, owner.Token, http.MethodGet, "/api/v1/system/upgrade", nil, nil)
	if upgrade.Code != http.StatusOK || !strings.Contains(upgrade.Body.String(), `"status":"disabled"`) {
		t.Fatalf("upgrade status = %d %s", upgrade.Code, upgrade.Body.String())
	}
	upgradeCheck := authenticatedSecurityRequest(handler, owner.Token, http.MethodPost, "/api/v1/system/upgrade/check", nil, nil)
	if upgradeCheck.Code != http.StatusOK || !strings.Contains(upgradeCheck.Body.String(), `"status":"disabled"`) {
		t.Fatalf("upgrade check = %d %s", upgradeCheck.Code, upgradeCheck.Body.String())
	}
	audits := authenticatedSecurityRequest(handler, owner.Token, http.MethodGet, "/api/v1/security/audits?limit=20", nil, nil)
	if audits.Code != http.StatusOK || !strings.Contains(audits.Body.String(), "api_clients.create") {
		t.Fatalf("audit response = %d %s", audits.Code, audits.Body.String())
	}
}

func newHTTPSecurityTestService(t *testing.T) *application.Service {
	t.Helper()
	box, err := secretbox.New(bytes.Repeat([]byte{0x7a}, secretbox.KeySize), 1)
	if err != nil {
		t.Fatal(err)
	}
	return application.NewService(store.NewMemory(), box, connectors.NewRegistry(), false)
}

func setupAndLoginSecurityOwner(t *testing.T, service *application.Service) application.LoginResult {
	t.Helper()
	_, err := service.SetupOwner(context.Background(), application.SetupInput{
		Username: "owner1", DisplayName: "Owner One", Password: securityTestPassword,
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.Login(context.Background(), application.LoginInput{Username: "owner1", Password: securityTestPassword})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func serveSecurityRequest(handler http.Handler, method, target string, body io.Reader, mutate func(*http.Request)) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, target, body)
	request.Host = "127.0.0.1:8080"
	request.RemoteAddr = "127.0.0.1:43123"
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if mutate != nil {
		mutate(request)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func authenticatedSecurityRequest(handler http.Handler, token, method, target string, body io.Reader, mutate func(*http.Request)) *httptest.ResponseRecorder {
	return serveSecurityRequest(handler, method, target, body, func(request *http.Request) {
		request.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
		if mutate != nil {
			mutate(request)
		}
	})
}

func decodeSecurityData[T any](t *testing.T, response *httptest.ResponseRecorder) T {
	t.Helper()
	var envelope struct {
		Data T `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	return envelope.Data
}

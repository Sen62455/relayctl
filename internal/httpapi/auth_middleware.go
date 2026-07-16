package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/Sen62455/relayctl/internal/identity"
	"github.com/Sen62455/relayctl/internal/store"
)

const (
	authSourceCookie = "cookie"
	authSourceBearer = "bearer"
)

type requestCredential struct {
	source string
	token  string
}

func defaultRoutePolicies() map[string]routePolicy {
	policies := make(map[string]routePolicy)
	grant := func(policy routePolicy, patterns ...string) {
		for _, pattern := range patterns {
			policies[pattern] = policy
		}
	}
	public := routePolicy{public: true}
	user := func(permission string) routePolicy {
		return routePolicy{permission: permission, principalType: principalUser}
	}
	any := func(permission string) routePolicy { return routePolicy{permission: permission} }

	grant(public,
		"GET /api/v1/system/healthz",
		"GET /api/v1/system/readyz",
		"GET /api/v1/auth/status",
		"POST /api/v1/auth/setup",
		"POST /api/v1/auth/login",
	)
	grant(user(""),
		"POST /api/v1/auth/logout",
		"POST /api/v1/auth/change-password",
	)
	grant(any(domain.PermissionInstancesRead),
		"GET /api/v1/providers",
		"GET /api/v1/instances",
		"GET /api/v1/instances/{id}",
		"GET /api/v1/instances/{id}/capabilities",
		"GET /api/v1/monitoring/streams",
	)
	grant(any(domain.PermissionInstancesManage),
		"POST /api/v1/instances",
		"PATCH /api/v1/instances/{id}",
		"DELETE /api/v1/instances/{id}",
		"PUT /api/v1/instances/{id}/credential",
		"POST /api/v1/instances/{id}/probe",
		"POST /api/v1/instances/{id}/sync",
		"POST /api/v1/resources/{id}/cpamp-link",
	)
	grant(any(domain.PermissionDashboardRead), "GET /api/v1/dashboard/overview")
	grant(any(domain.PermissionResourcesRead),
		"GET /api/v1/resources",
		"GET /api/v1/resources/{id}",
		"GET /api/v1/resources/{id}/forms/{form}",
		"GET /api/v1/management/approvals",
		"GET /api/v1/management/approvals/{id}",
		"GET /api/v1/management/tasks",
		"GET /api/v1/management/tasks/{id}",
	)
	grant(any(domain.PermissionResourcesManage),
		"POST /api/v1/resources/{id}/actions/{action}",
		"POST /api/v1/resources/{id}/forms/{form}/preview",
		"PATCH /api/v1/resources/{id}/forms/{form}",
		"POST /api/v1/management/approvals",
		"POST /api/v1/management/previews",
		"POST /api/v1/management/tasks",
		"POST /api/v1/management/tasks/{id}/retry",
		"POST /api/v1/management/tasks/{id}/cancel",
	)
	grant(any(domain.PermissionApprovalsApprove),
		"POST /api/v1/management/approvals/{id}/approve",
		"POST /api/v1/management/approvals/{id}/reject",
		"POST /api/v1/governance/changes/{id}/approve",
		"POST /api/v1/governance/changes/{id}/reject",
	)
	grant(any(domain.PermissionTopologyRead),
		"GET /api/v1/topology",
		"GET /api/v1/topology/relations",
	)
	grant(any(domain.PermissionTopologyManage),
		"POST /api/v1/topology/relations",
		"PATCH /api/v1/topology/relations/{id}",
		"DELETE /api/v1/topology/relations/{id}",
	)
	grant(any(domain.PermissionEventsRead),
		"GET /api/v1/alerts/rules",
		"GET /api/v1/alerts/incidents",
		"GET /api/v1/alerts/incidents/{id}",
		"GET /api/v1/alerts/incidents/{id}/timeline",
		"GET /api/v1/notifications/channels",
		"GET /api/v1/notifications/deliveries",
	)
	grant(any(domain.PermissionEventsManage),
		"POST /api/v1/alerts/rules",
		"PATCH /api/v1/alerts/rules/{id}",
		"DELETE /api/v1/alerts/rules/{id}",
		"POST /api/v1/alerts/evaluate",
		"POST /api/v1/alerts/incidents/{id}/acknowledge",
		"POST /api/v1/alerts/incidents/{id}/silence",
		"POST /api/v1/alerts/incidents/{id}/resolve",
		"POST /api/v1/notifications/channels",
		"PATCH /api/v1/notifications/channels/{id}",
		"DELETE /api/v1/notifications/channels/{id}",
		"POST /api/v1/notifications/channels/{id}/test",
	)
	grant(any(domain.PermissionUsageRead),
		"GET /api/v1/usage",
		"GET /api/v1/usage/breakdowns",
	)
	grant(any(domain.PermissionReliabilityRead),
		"GET /api/v1/reliability",
		"GET /api/v1/reliability/slo",
	)
	grant(any(domain.PermissionReliabilityManage), "PATCH /api/v1/reliability/slo")
	grant(any(domain.PermissionTenantsRead), "GET /api/v1/tenant-operations")
	grant(any(domain.PermissionTenantsManage), "PUT /api/v1/tenant-budgets/{resourceId}")
	grant(any(domain.PermissionDiagnosticsRead), "GET /api/v1/diagnostics")
	grant(any(domain.PermissionGovernanceRead),
		"GET /api/v1/governance/overview",
		"GET /api/v1/governance/snapshots",
		"GET /api/v1/governance/snapshots/{id}/diffs",
		"GET /api/v1/governance/drifts",
		"GET /api/v1/governance/templates",
		"GET /api/v1/governance/maintenance-windows",
		"GET /api/v1/governance/runbooks",
		"GET /api/v1/governance/suggestions",
		"GET /api/v1/governance/changes",
		"GET /api/v1/governance/changes/{id}",
	)
	grant(any(domain.PermissionGovernanceManage),
		"POST /api/v1/governance/snapshots/capture",
		"POST /api/v1/governance/templates",
		"PUT /api/v1/governance/templates/{id}",
		"DELETE /api/v1/governance/templates/{id}",
		"POST /api/v1/governance/templates/{id}/evaluate",
		"POST /api/v1/governance/maintenance-windows",
		"PUT /api/v1/governance/maintenance-windows/{id}",
		"DELETE /api/v1/governance/maintenance-windows/{id}",
		"POST /api/v1/governance/runbooks",
		"PUT /api/v1/governance/runbooks/{id}",
		"DELETE /api/v1/governance/runbooks/{id}",
		"POST /api/v1/governance/suggestions/{id}/submit",
		"POST /api/v1/governance/suggestions/{id}/dismiss",
	)
	grant(user(domain.PermissionUsersRead),
		"GET /api/v1/security/roles",
		"GET /api/v1/security/users",
	)
	grant(user(domain.PermissionUsersManage),
		"POST /api/v1/security/users",
		"PATCH /api/v1/security/users/{id}",
		"POST /api/v1/security/users/{id}/reset-password",
	)
	grant(user(domain.PermissionAPIClientsManage),
		"GET /api/v1/security/api-clients",
		"POST /api/v1/security/api-clients",
		"PATCH /api/v1/security/api-clients/{id}",
		"POST /api/v1/security/api-clients/{id}/rotate",
	)
	grant(user(domain.PermissionAuditsRead), "GET /api/v1/security/audits")
	grant(user(domain.PermissionSettingsManage),
		"GET /api/v1/security/overview",
		"GET /api/v1/operations/overview",
	)
	grant(user(domain.PermissionBackupsRead),
		"GET /api/v1/operations/retention",
		"GET /api/v1/operations/maintenance-runs",
	)
	grant(user(domain.PermissionBackupsManage),
		"PUT /api/v1/operations/retention",
		"POST /api/v1/operations/retention/run",
	)
	grant(user(domain.PermissionSystemUpgrade),
		"GET /api/v1/system/upgrade",
		"POST /api/v1/system/upgrade/check",
	)
	grant(routePolicy{permission: domain.PermissionIntegrationsPush, principalType: principalAPIClient},
		"POST /api/v1/integrations/events",
	)
	return policies
}

func (s *Server) securityMiddleware(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		defer func() {
			s.logger.Debug("http request", "method", r.Method, "path", r.URL.Path, "duration", time.Since(started))
		}()
		s.setSecurityHeaders(w)
		s.setCORSHeaders(w, r)
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		_, pattern := mux.Handler(r)
		policy, known := s.routePolicies[pattern]
		if !known {
			if pattern != "" {
				s.logger.Error("registered API route has no authorization policy", "pattern", pattern)
				writeAPIError(w, http.StatusInternalServerError, "route_policy_missing", "API route authorization policy is not configured")
				return
			}
			if isAPIWriteRequest(r) {
				if !s.validateWriteBoundary(w, r, "") {
					return
				}
				if s.operatorTokenRequired && !s.validOperatorToken(r) {
					s.recordAuthRejection(authRejectionInvalid)
					writeAPIError(w, http.StatusUnauthorized, "operator_authentication_required", "operator authentication failed")
					return
				}
			}
			mux.ServeHTTP(w, r)
			return
		}

		if policy.public {
			if pattern == "POST /api/v1/auth/setup" && (!isLoopbackHost(r.Host) || !isLoopbackRemoteAddress(r.RemoteAddr)) {
				s.recordAuthRejection(authRejectionOrigin)
				writeAPIError(w, http.StatusForbidden, "setup_loopback_required", "initial owner setup requires a loopback Host")
				return
			}
			if isAPIWriteRequest(r) && !s.validateWriteBoundary(w, r, "") {
				return
			}
			if pattern == "GET /api/v1/auth/status" {
				r = s.attachOptionalPrincipal(w, r)
			}
			mux.ServeHTTP(w, r)
			return
		}

		credential, err := requestAuthentication(r)
		if err != nil {
			s.recordAuthRejection(authRejectionInvalid)
			s.writeAuthenticationError(w, pattern, "authentication credentials are invalid")
			return
		}
		if credential.token == "" {
			s.recordAuthRejection(authRejectionMissing)
			s.writeAuthenticationError(w, pattern, "authentication is required")
			return
		}
		principal, err := s.service.Authenticate(r.Context(), credential.token)
		if err != nil {
			if credential.source == authSourceCookie {
				s.clearSessionCookie(w)
			}
			if errors.Is(err, store.ErrUnavailable) {
				s.writeError(w, err)
				return
			}
			s.recordAuthRejection(authRejectionInvalid)
			s.writeAuthenticationError(w, pattern, "authentication credentials are invalid or expired")
			return
		}
		if (credential.source == authSourceCookie && principal.Type != principalUser) ||
			(credential.source == authSourceBearer && principal.Type != principalAPIClient) {
			s.recordAuthRejection(authRejectionInvalid)
			s.writeAuthenticationError(w, pattern, "authentication credential type is invalid")
			return
		}
		if policy.principalType != "" && policy.principalType != principal.Type {
			s.rejectAuthorization(w, r, principal, pattern, "principal_type", policy.permission, "principal_type_forbidden", "this endpoint does not accept the authenticated principal type")
			return
		}
		if principal.MustChangePassword && pattern != "POST /api/v1/auth/change-password" && pattern != "POST /api/v1/auth/logout" {
			s.rejectAuthorization(w, r, principal, pattern, "password_change_required", policy.permission, "password_change_required", "password change is required before using this endpoint")
			return
		}
		if policy.permission != "" && !principal.HasPermission(policy.permission) {
			s.rejectAuthorization(w, r, principal, pattern, "insufficient_permission", policy.permission, "insufficient_permission", "the authenticated principal lacks the required permission")
			return
		}
		if isAPIWriteRequest(r) && !s.validateWriteBoundary(w, r, credential.source) {
			return
		}
		if pattern == "POST /api/v1/integrations/events" {
			allowed, retryAfter := s.integrationLimiter.Allow(principal.ID, time.Now())
			if !allowed {
				s.recordAuthRejection(authRejectionRateLimited)
				seconds := int64((retryAfter + time.Second - 1) / time.Second)
				w.Header().Set("Retry-After", strconv.FormatInt(seconds, 10))
				writeAPIError(w, http.StatusTooManyRequests, "rate_limited", "API client rate limit exceeded")
				return
			}
		}
		if isAPIWriteRequest(r) && s.operatorTokenRequired && requiresOperatorSecondFactor(pattern) && !s.validOperatorToken(r) {
			s.recordAuthRejection(authRejectionInvalid)
			writeAPIError(w, http.StatusUnauthorized, "operator_authentication_required", "operator authentication failed")
			return
		}
		r = r.WithContext(identity.WithPrincipal(r.Context(), principal))
		mux.ServeHTTP(w, r)
	})
}

func (s *Server) rejectAuthorization(w http.ResponseWriter, r *http.Request, principal domain.Principal, pattern, reason, requiredPermission, code, message string) {
	s.recordAuthRejection(authRejectionPermission)
	details := map[string]any{"method": r.Method, "reason": reason}
	if requiredPermission != "" {
		details["requiredPermission"] = requiredPermission
	}
	event := domain.SecurityAuditEvent{
		ActorType: principal.Type, ActorID: principal.ID, ActorName: principal.Name,
		Action: "auth.authorization_denied", TargetType: "api_route", TargetID: pattern,
		Outcome: "denied", Details: details,
	}
	if err := s.service.RecordSecurityAudit(r.Context(), event); err != nil {
		s.logger.Error("authorization denial audit failed", "route", pattern, "reason", reason, "error", err)
		writeAPIError(w, http.StatusServiceUnavailable, "audit_unavailable", "security audit storage is temporarily unavailable")
		return
	}
	writeAPIError(w, http.StatusForbidden, code, message)
}

func (s *Server) attachOptionalPrincipal(w http.ResponseWriter, r *http.Request) *http.Request {
	credential, err := requestAuthentication(r)
	if err != nil || credential.token == "" {
		if err != nil {
			s.recordAuthRejection(authRejectionInvalid)
		}
		return r
	}
	principal, err := s.service.Authenticate(r.Context(), credential.token)
	if err != nil {
		if credential.source == authSourceCookie {
			s.clearSessionCookie(w)
		}
		return r
	}
	if (credential.source == authSourceCookie && principal.Type != principalUser) ||
		(credential.source == authSourceBearer && principal.Type != principalAPIClient) {
		return r
	}
	return r.WithContext(identity.WithPrincipal(r.Context(), principal))
}

func requestAuthentication(r *http.Request) (requestCredential, error) {
	authorization := r.Header.Values("Authorization")
	var bearerToken string
	if len(authorization) > 1 {
		return requestCredential{}, errors.New("multiple authorization headers")
	}
	if len(authorization) == 1 {
		value := strings.TrimSpace(authorization[0])
		parts := strings.Split(value, " ")
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || strings.TrimSpace(parts[1]) == "" {
			return requestCredential{}, errors.New("invalid bearer authorization")
		}
		bearerToken = parts[1]
	}
	cookieToken := ""
	cookieCount := 0
	for _, cookie := range r.Cookies() {
		if cookie.Name == sessionCookieName {
			cookieCount++
			cookieToken = cookie.Value
		}
	}
	if cookieCount > 1 || (bearerToken != "" && cookieToken != "") {
		return requestCredential{}, errors.New("ambiguous authentication credentials")
	}
	if bearerToken != "" {
		return requestCredential{source: authSourceBearer, token: bearerToken}, nil
	}
	if cookieToken != "" {
		return requestCredential{source: authSourceCookie, token: cookieToken}, nil
	}
	return requestCredential{}, nil
}

func (s *Server) validateWriteBoundary(w http.ResponseWriter, r *http.Request, authSource string) bool {
	fetchSite := r.Header.Values("Sec-Fetch-Site")
	if len(fetchSite) > 1 || (len(fetchSite) == 1 && strings.EqualFold(strings.TrimSpace(fetchSite[0]), "cross-site")) {
		s.recordAuthRejection(authRejectionCSRF)
		writeAPIError(w, http.StatusForbidden, "csrf_rejected", "cross-site API writes are not allowed")
		return false
	}
	loopbackHost := isLoopbackHost(r.Host)
	if !loopbackHost && !s.allowRemote {
		s.recordAuthRejection(authRejectionOrigin)
		writeAPIError(w, http.StatusForbidden, "write_origin_forbidden", "API writes require a loopback Host unless remote access is explicitly enabled")
		return false
	}
	origins := r.Header.Values("Origin")
	if len(origins) > 1 {
		s.recordAuthRejection(authRejectionCSRF)
		writeAPIError(w, http.StatusForbidden, "csrf_rejected", "multiple Origin headers are not allowed")
		return false
	}
	if len(origins) == 1 {
		origin := strings.TrimSpace(origins[0])
		_, allowed := s.allowedOrigins[origin]
		if !allowed || !validWebOrigin(origin, s.allowRemote) {
			s.recordAuthRejection(authRejectionOrigin)
			writeAPIError(w, http.StatusForbidden, "write_origin_forbidden", "request Origin is not allowed")
			return false
		}
	} else if authSource == authSourceCookie && !loopbackHost {
		s.recordAuthRejection(authRejectionCSRF)
		writeAPIError(w, http.StatusForbidden, "csrf_rejected", "remote session writes require an allowed Origin")
		return false
	}
	return true
}

func validWebOrigin(origin string, allowRemote bool) bool {
	parsed, err := url.Parse(strings.TrimSpace(origin))
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.Opaque != "" || parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.Path != "" && parsed.Path != "/") {
		return false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return false
	}
	if isLoopbackHostname(parsed.Hostname()) {
		return true
	}
	return allowRemote && parsed.Scheme == "https"
}

func isLoopbackRemoteAddress(remoteAddress string) bool {
	remoteAddress = strings.TrimSpace(remoteAddress)
	if remoteAddress == "" {
		return false
	}
	host := remoteAddress
	if parsedHost, _, err := net.SplitHostPort(remoteAddress); err == nil {
		host = parsedHost
	}
	return isLoopbackHostname(strings.Trim(host, "[]"))
}

func remoteAddressIP(remoteAddress string) (netip.Addr, bool) {
	remoteAddress = strings.TrimSpace(remoteAddress)
	if remoteAddress == "" {
		return netip.Addr{}, false
	}
	host := remoteAddress
	if parsedHost, _, err := net.SplitHostPort(remoteAddress); err == nil {
		host = parsedHost
	}
	ip, err := netip.ParseAddr(strings.Trim(host, "[]"))
	if err != nil {
		return netip.Addr{}, false
	}
	if ip.Zone() != "" {
		ip = ip.WithZone("")
	}
	return ip.Unmap(), true
}

func (s *Server) loginClientIP(r *http.Request) string {
	peer, ok := remoteAddressIP(r.RemoteAddr)
	if !ok {
		return "unknown"
	}
	if !s.isTrustedProxy(peer) {
		return peer.String()
	}

	forwardedValues := r.Header.Values("X-Forwarded-For")
	if len(forwardedValues) > 0 {
		forwarded, valid := parseForwardedFor(forwardedValues)
		if !valid {
			return peer.String()
		}
		for index := len(forwarded) - 1; index >= 0; index-- {
			if !s.isTrustedProxy(forwarded[index]) {
				return forwarded[index].String()
			}
		}
		return peer.String()
	}

	realIPValues := r.Header.Values("X-Real-IP")
	if len(realIPValues) == 1 {
		if realIP, valid := forwardedHeaderIP(realIPValues[0]); valid {
			return realIP.String()
		}
	}
	return peer.String()
}

func (s *Server) isTrustedProxy(ip netip.Addr) bool {
	for _, prefix := range s.trustedProxyCIDRs {
		if prefix.IsValid() && prefix.Bits() > 0 && !prefix.Addr().Is4In6() && prefix.Contains(ip) {
			return true
		}
	}
	return false
}

func parseForwardedFor(values []string) ([]netip.Addr, bool) {
	addresses := make([]netip.Addr, 0, len(values))
	for _, value := range values {
		for _, part := range strings.Split(value, ",") {
			if len(addresses) >= 32 {
				return nil, false
			}
			address, valid := forwardedHeaderIP(part)
			if !valid {
				return nil, false
			}
			addresses = append(addresses, address)
		}
	}
	return addresses, len(addresses) > 0
}

func forwardedHeaderIP(value string) (netip.Addr, bool) {
	ip, err := netip.ParseAddr(strings.TrimSpace(value))
	if err != nil || ip.Zone() != "" {
		return netip.Addr{}, false
	}
	return ip.Unmap(), true
}

func loginIdentityKey(clientIP, username string) string {
	normalizedUsername := strings.ToLower(strings.TrimSpace(username))
	digest := sha256.Sum256([]byte(normalizedUsername))
	return clientIP + ":" + hex.EncodeToString(digest[:])
}

func requiresOperatorSecondFactor(pattern string) bool {
	return !strings.HasPrefix(pattern, "POST /api/v1/auth/") && pattern != "POST /api/v1/integrations/events"
}

func (s *Server) writeAuthenticationError(w http.ResponseWriter, pattern, message string) {
	if pattern == "POST /api/v1/integrations/events" {
		w.Header().Set("WWW-Authenticate", `Bearer realm="relayctl", error="invalid_token"`)
	}
	writeAPIError(w, http.StatusUnauthorized, "authentication_required", message)
}

func (s *Server) setSecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
}

func (s *Server) setCORSHeaders(w http.ResponseWriter, r *http.Request) {
	origins := r.Header.Values("Origin")
	if len(origins) != 1 {
		return
	}
	origin := strings.TrimSpace(origins[0])
	if _, allowed := s.allowedOrigins[origin]; !allowed || !validWebOrigin(origin, s.allowRemote) {
		return
	}
	w.Header().Set("Access-Control-Allow-Origin", origin)
	w.Header().Set("Access-Control-Allow-Credentials", "true")
	w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, "+operatorTokenHeader)
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
	w.Header().Add("Vary", "Origin")
}

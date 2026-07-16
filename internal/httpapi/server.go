package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Sen62455/relayctl/internal/application"
	"github.com/Sen62455/relayctl/internal/connectors"
	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/Sen62455/relayctl/internal/store"
)

const operatorTokenHeader = "X-RelayCtl-Operator-Token"

type Server struct {
	service                *application.Service
	allowedOrigins         map[string]struct{}
	operatorTokenHash      [sha256.Size]byte
	operatorTokenRequired  bool
	sessionSecure          bool
	allowRemote            bool
	trustedProxyCIDRs      []netip.Prefix
	authRejectionRecorder  func(string)
	routePolicies          map[string]routePolicy
	integrationLimiter     *integrationRequestLimiter
	loginLimiter           *loginFailureLimiter
	loginIPLimiter         *loginFailureLimiter
	loginVerificationSlots chan struct{}
	logger                 *slog.Logger
	readyCheck             func(context.Context) error
}

func NewHandler(service *application.Service, allowedOrigins []string, operatorToken string, logger *slog.Logger, readiness ...func(context.Context) error) http.Handler {
	return NewHandlerWithOptions(service, allowedOrigins, operatorToken, logger, ServerOptionsFromEnvironment(), readiness...)
}

// NewHandlerWithOptions builds the API handler with explicit authentication and
// remote-access settings while retaining the legacy NewHandler constructor.
func NewHandlerWithOptions(service *application.Service, allowedOrigins []string, operatorToken string, logger *slog.Logger, options ServerOptions, readiness ...func(context.Context) error) http.Handler {
	readyCheck := service.Ready
	if len(readiness) > 0 && readiness[0] != nil {
		readyCheck = readiness[0]
	}
	loginVerificationConcurrency := options.LoginVerificationConcurrency
	if loginVerificationConcurrency <= 0 {
		loginVerificationConcurrency = defaultLoginVerificationConcurrency
	}
	server := &Server{
		service:                service,
		allowedOrigins:         make(map[string]struct{}, len(allowedOrigins)),
		sessionSecure:          options.SessionSecure,
		allowRemote:            options.AllowRemote,
		trustedProxyCIDRs:      append([]netip.Prefix(nil), options.TrustedProxyCIDRs...),
		authRejectionRecorder:  options.AuthRejectionRecorder,
		routePolicies:          defaultRoutePolicies(),
		integrationLimiter:     newIntegrationRequestLimiter(),
		loginLimiter:           newLoginFailureLimiter(loginLimiterMaxEntries),
		loginIPLimiter:         newLoginFailureLimiterWithLimit(loginLimiterMaxEntries, loginIPFailureLimit),
		loginVerificationSlots: make(chan struct{}, loginVerificationConcurrency),
		logger:                 logger,
		readyCheck:             readyCheck,
	}
	if server.logger == nil {
		server.logger = slog.Default()
	}
	operatorToken = strings.TrimSpace(operatorToken)
	if operatorToken != "" {
		server.operatorTokenHash = sha256.Sum256([]byte(operatorToken))
		server.operatorTokenRequired = true
	}
	for _, origin := range allowedOrigins {
		origin = strings.TrimSpace(origin)
		if origin != "" {
			server.allowedOrigins[origin] = struct{}{}
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/system/healthz", server.health)
	mux.HandleFunc("GET /api/v1/system/readyz", server.ready)
	mux.HandleFunc("GET /api/v1/providers", server.providers)
	mux.HandleFunc("GET /api/v1/dashboard/overview", server.dashboardOverview)
	mux.HandleFunc("GET /api/v1/topology", server.topologyReport)
	mux.HandleFunc("GET /api/v1/topology/relations", server.listTopologyRelations)
	mux.HandleFunc("POST /api/v1/topology/relations", server.createTopologyRelation)
	mux.HandleFunc("PATCH /api/v1/topology/relations/{id}", server.updateTopologyRelation)
	mux.HandleFunc("DELETE /api/v1/topology/relations/{id}", server.deleteTopologyRelation)
	mux.HandleFunc("GET /api/v1/alerts/rules", server.listAlertRules)
	mux.HandleFunc("POST /api/v1/alerts/rules", server.createAlertRule)
	mux.HandleFunc("PATCH /api/v1/alerts/rules/{id}", server.updateAlertRule)
	mux.HandleFunc("DELETE /api/v1/alerts/rules/{id}", server.deleteAlertRule)
	mux.HandleFunc("POST /api/v1/alerts/evaluate", server.evaluateAlerts)
	mux.HandleFunc("GET /api/v1/alerts/incidents", server.listAlertIncidents)
	mux.HandleFunc("GET /api/v1/alerts/incidents/{id}", server.getAlertIncident)
	mux.HandleFunc("GET /api/v1/alerts/incidents/{id}/timeline", server.listAlertTimeline)
	mux.HandleFunc("POST /api/v1/alerts/incidents/{id}/acknowledge", server.acknowledgeAlertIncident)
	mux.HandleFunc("POST /api/v1/alerts/incidents/{id}/silence", server.silenceAlertIncident)
	mux.HandleFunc("POST /api/v1/alerts/incidents/{id}/resolve", server.resolveAlertIncident)
	mux.HandleFunc("GET /api/v1/notifications/channels", server.listNotificationChannels)
	mux.HandleFunc("POST /api/v1/notifications/channels", server.createNotificationChannel)
	mux.HandleFunc("PATCH /api/v1/notifications/channels/{id}", server.updateNotificationChannel)
	mux.HandleFunc("DELETE /api/v1/notifications/channels/{id}", server.deleteNotificationChannel)
	mux.HandleFunc("POST /api/v1/notifications/channels/{id}/test", server.testNotificationChannel)
	mux.HandleFunc("GET /api/v1/notifications/deliveries", server.listNotificationDeliveries)
	mux.HandleFunc("GET /api/v1/resources", server.listResources)
	mux.HandleFunc("GET /api/v1/resources/{id}", server.getResource)
	mux.HandleFunc("POST /api/v1/resources/{id}/actions/{action}", server.executeResourceAction)
	mux.HandleFunc("GET /api/v1/resources/{id}/forms/{form}", server.getResourceForm)
	mux.HandleFunc("POST /api/v1/resources/{id}/forms/{form}/preview", server.previewResourceMutation)
	mux.HandleFunc("PATCH /api/v1/resources/{id}/forms/{form}", server.executeResourceMutation)
	mux.HandleFunc("GET /api/v1/tenant-operations", server.tenantOperations)
	mux.HandleFunc("PUT /api/v1/tenant-budgets/{resourceId}", server.updateTenantBudget)
	mux.HandleFunc("GET /api/v1/management/approvals", server.listManagementApprovals)
	mux.HandleFunc("POST /api/v1/management/approvals", server.createManagementApproval)
	mux.HandleFunc("GET /api/v1/management/approvals/{id}", server.getManagementApproval)
	mux.HandleFunc("POST /api/v1/management/approvals/{id}/approve", server.approveManagementApproval)
	mux.HandleFunc("POST /api/v1/management/approvals/{id}/reject", server.rejectManagementApproval)
	mux.HandleFunc("POST /api/v1/management/previews", server.previewManagementTask)
	mux.HandleFunc("GET /api/v1/management/tasks", server.listManagementTasks)
	mux.HandleFunc("POST /api/v1/management/tasks", server.createManagementTask)
	mux.HandleFunc("GET /api/v1/management/tasks/{id}", server.getManagementTask)
	mux.HandleFunc("POST /api/v1/management/tasks/{id}/retry", server.retryManagementTask)
	mux.HandleFunc("POST /api/v1/management/tasks/{id}/cancel", server.cancelManagementTask)
	mux.HandleFunc("GET /api/v1/usage/breakdowns", server.usageBreakdowns)
	mux.HandleFunc("GET /api/v1/usage", server.usageReport)
	mux.HandleFunc("GET /api/v1/reliability", server.reliabilityReport)
	mux.HandleFunc("GET /api/v1/reliability/slo", server.getSLOPolicy)
	mux.HandleFunc("PATCH /api/v1/reliability/slo", server.updateSLOPolicy)
	mux.HandleFunc("GET /api/v1/monitoring/streams", server.collectionStreams)
	mux.HandleFunc("GET /api/v1/diagnostics", server.diagnostics)
	mux.HandleFunc("GET /api/v1/governance/overview", server.governanceOverview)
	mux.HandleFunc("POST /api/v1/governance/snapshots/capture", server.captureConfigSnapshots)
	mux.HandleFunc("GET /api/v1/governance/snapshots", server.listConfigSnapshots)
	mux.HandleFunc("GET /api/v1/governance/snapshots/{id}/diffs", server.listConfigSnapshotDiffs)
	mux.HandleFunc("GET /api/v1/governance/drifts", server.listConfigDrifts)
	mux.HandleFunc("GET /api/v1/governance/templates", server.listDesiredStateTemplates)
	mux.HandleFunc("POST /api/v1/governance/templates", server.createDesiredStateTemplate)
	mux.HandleFunc("PUT /api/v1/governance/templates/{id}", server.updateDesiredStateTemplate)
	mux.HandleFunc("DELETE /api/v1/governance/templates/{id}", server.deleteDesiredStateTemplate)
	mux.HandleFunc("POST /api/v1/governance/templates/{id}/evaluate", server.evaluateDesiredStateTemplate)
	mux.HandleFunc("GET /api/v1/governance/maintenance-windows", server.listMaintenanceWindows)
	mux.HandleFunc("POST /api/v1/governance/maintenance-windows", server.createMaintenanceWindow)
	mux.HandleFunc("PUT /api/v1/governance/maintenance-windows/{id}", server.updateMaintenanceWindow)
	mux.HandleFunc("DELETE /api/v1/governance/maintenance-windows/{id}", server.deleteMaintenanceWindow)
	mux.HandleFunc("GET /api/v1/governance/runbooks", server.listRunbookBindings)
	mux.HandleFunc("POST /api/v1/governance/runbooks", server.createRunbookBinding)
	mux.HandleFunc("PUT /api/v1/governance/runbooks/{id}", server.updateRunbookBinding)
	mux.HandleFunc("DELETE /api/v1/governance/runbooks/{id}", server.deleteRunbookBinding)
	mux.HandleFunc("GET /api/v1/governance/suggestions", server.listAutomationSuggestions)
	mux.HandleFunc("POST /api/v1/governance/suggestions/{id}/submit", server.submitAutomationSuggestion)
	mux.HandleFunc("POST /api/v1/governance/suggestions/{id}/dismiss", server.dismissAutomationSuggestion)
	mux.HandleFunc("GET /api/v1/governance/changes", server.listGovernanceChanges)
	mux.HandleFunc("GET /api/v1/governance/changes/{id}", server.getGovernanceChange)
	mux.HandleFunc("POST /api/v1/governance/changes/{id}/approve", server.approveGovernanceChange)
	mux.HandleFunc("POST /api/v1/governance/changes/{id}/reject", server.rejectGovernanceChange)
	mux.HandleFunc("GET /api/v1/instances/{id}/capabilities", server.instanceCapabilities)
	mux.HandleFunc("POST /api/v1/resources/{id}/cpamp-link", server.linkCPAMPPlugin)
	mux.HandleFunc("GET /api/v1/instances", server.listInstances)
	mux.HandleFunc("POST /api/v1/instances", server.createInstance)
	mux.HandleFunc("GET /api/v1/instances/{id}", server.getInstance)
	mux.HandleFunc("PATCH /api/v1/instances/{id}", server.updateInstance)
	mux.HandleFunc("DELETE /api/v1/instances/{id}", server.deleteInstance)
	mux.HandleFunc("PUT /api/v1/instances/{id}/credential", server.putCredential)
	mux.HandleFunc("POST /api/v1/instances/{id}/probe", server.probeInstance)
	mux.HandleFunc("POST /api/v1/instances/{id}/sync", server.syncInstance)
	server.registerSecurityRoutes(mux)

	return server.middleware(mux)
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":    "ok",
		"store":     s.service.StoreName(),
		"demoMode":  s.service.DemoMode(),
		"checkedAt": time.Now().UTC(),
	})
}

func (s *Server) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if err := s.readyCheck(ctx); err != nil {
		if errors.Is(err, context.Canceled) && errors.Is(r.Context().Err(), context.Canceled) {
			return
		}
		s.logger.Error("readiness check failed", "error", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"status":    "unavailable",
			"store":     s.service.StoreName(),
			"demoMode":  s.service.DemoMode(),
			"checkedAt": time.Now().UTC(),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":    "ok",
		"store":     s.service.StoreName(),
		"demoMode":  s.service.DemoMode(),
		"checkedAt": time.Now().UTC(),
	})
}

func (s *Server) providers(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"data": s.service.Providers()})
}

func (s *Server) dashboardOverview(w http.ResponseWriter, r *http.Request) {
	overview, err := s.service.DashboardOverview(r.Context())
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": overview})
}

func (s *Server) tenantOperations(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	defaultTo := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).Add(24 * time.Hour)
	defaultFrom := defaultTo.AddDate(0, 0, -30)
	from, err := parseReportTime(r.URL.Query().Get("from"), defaultFrom, false)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "from must be an RFC3339 timestamp or YYYY-MM-DD date")
		return
	}
	to, err := parseReportTime(r.URL.Query().Get("to"), defaultTo, true)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "to must be an RFC3339 timestamp or YYYY-MM-DD date")
		return
	}
	if !from.Before(to) || to.Sub(from) > 90*24*time.Hour {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "tenant operations range must be positive and no longer than 90 days")
		return
	}
	report, err := s.service.TenantOperations(r.Context(), domain.TenantOperationsFilter{
		InstanceID: strings.TrimSpace(r.URL.Query().Get("instanceId")),
		Query:      strings.TrimSpace(r.URL.Query().Get("query")),
		From:       from,
		To:         to,
	})
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": report})
}

func (s *Server) updateTenantBudget(w http.ResponseWriter, r *http.Request) {
	var input domain.TenantBudgetInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	budget, err := s.service.UpdateTenantBudget(r.Context(), r.PathValue("resourceId"), input)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": budget})
}

func (s *Server) listManagementApprovals(w http.ResponseWriter, r *http.Request) {
	limit, _, ok := parsePagination(w, r, 100, 500)
	if !ok {
		return
	}
	items, err := s.service.ListManagementApprovals(r.Context(), domain.ManagementApprovalFilter{
		Status:     strings.TrimSpace(r.URL.Query().Get("status")),
		InstanceID: strings.TrimSpace(r.URL.Query().Get("instanceId")),
		Limit:      limit,
	})
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": items})
}

func (s *Server) createManagementApproval(w http.ResponseWriter, r *http.Request) {
	var input application.CreateManagementApprovalInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	approval, err := s.service.CreateManagementApproval(r.Context(), input)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"data": approval})
}

func (s *Server) getManagementApproval(w http.ResponseWriter, r *http.Request) {
	approval, err := s.service.GetManagementApproval(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": approval})
}

func (s *Server) approveManagementApproval(w http.ResponseWriter, r *http.Request) {
	if !emptyRequestBody(w, r, "approve request body must be empty") {
		return
	}
	approval, err := s.service.ApproveManagementApproval(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": approval})
}

func (s *Server) rejectManagementApproval(w http.ResponseWriter, r *http.Request) {
	if !emptyRequestBody(w, r, "reject request body must be empty") {
		return
	}
	approval, err := s.service.RejectManagementApproval(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": approval})
}

func (s *Server) topologyReport(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	defaultTo := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).Add(24 * time.Hour)
	defaultFrom := defaultTo.AddDate(0, 0, -7)
	from, err := parseReportTime(r.URL.Query().Get("from"), defaultFrom, false)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "from must be an RFC3339 timestamp or YYYY-MM-DD date")
		return
	}
	to, err := parseReportTime(r.URL.Query().Get("to"), defaultTo, true)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "to must be an RFC3339 timestamp or YYYY-MM-DD date")
		return
	}
	if !from.Before(to) || to.Sub(from) > 366*24*time.Hour {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "topology range must be positive and no longer than 366 days")
		return
	}
	report, err := s.service.TopologyReport(r.Context(), domain.TopologyFilter{From: from, To: to})
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": report})
}

func (s *Server) listTopologyRelations(w http.ResponseWriter, r *http.Request) {
	relations, err := s.service.ListTopologyRelations(r.Context())
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": relations})
}

func (s *Server) createTopologyRelation(w http.ResponseWriter, r *http.Request) {
	var input application.CreateTopologyRelationInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	relation, err := s.service.CreateTopologyRelation(r.Context(), input)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"data": relation})
}

func (s *Server) updateTopologyRelation(w http.ResponseWriter, r *http.Request) {
	var input application.UpdateTopologyRelationInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	relation, err := s.service.UpdateTopologyRelation(r.Context(), r.PathValue("id"), input)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": relation})
}

func (s *Server) deleteTopologyRelation(w http.ResponseWriter, r *http.Request) {
	if err := s.service.DeleteTopologyRelation(r.Context(), r.PathValue("id")); err != nil {
		s.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listAlertRules(w http.ResponseWriter, r *http.Request) {
	rules, err := s.service.ListAlertRules(r.Context())
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": rules})
}

func (s *Server) createAlertRule(w http.ResponseWriter, r *http.Request) {
	var input application.CreateAlertRuleInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	rule, err := s.service.CreateAlertRule(r.Context(), input)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"data": rule})
}

func (s *Server) updateAlertRule(w http.ResponseWriter, r *http.Request) {
	var input application.UpdateAlertRuleInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	rule, err := s.service.UpdateAlertRule(r.Context(), r.PathValue("id"), input)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": rule})
}

func (s *Server) deleteAlertRule(w http.ResponseWriter, r *http.Request) {
	if err := s.service.ArchiveAlertRule(r.Context(), r.PathValue("id")); err != nil {
		s.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) evaluateAlerts(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	body, err := io.ReadAll(r.Body)
	if err != nil || len(bytes.TrimSpace(body)) != 0 {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "alert evaluation request body must be empty")
		return
	}
	changed, err := s.service.EvaluateAlerts(r.Context())
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{"changed": changed, "evaluatedAt": time.Now().UTC()}})
}

func (s *Server) listAlertIncidents(w http.ResponseWriter, r *http.Request) {
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	if !oneOf(status, "", "all", "active", domain.AlertIncidentOpen, domain.AlertIncidentAcknowledged, domain.AlertIncidentSilenced, domain.AlertIncidentResolved) {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "status must be active, open, acknowledged, silenced, or resolved")
		return
	}
	severity := strings.TrimSpace(r.URL.Query().Get("severity"))
	if !oneOf(severity, "", domain.AlertSeverityInfo, domain.AlertSeverityWarning, domain.AlertSeverityCritical) {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "severity must be info, warning, or critical")
		return
	}
	ruleType := strings.TrimSpace(r.URL.Query().Get("ruleType"))
	if !oneOf(ruleType, "", domain.AlertRuleInstanceDown, domain.AlertRuleCollectorStale, domain.AlertRuleResourceUnavailable, domain.AlertRuleCollectionFailures, domain.AlertRuleUsageThreshold, domain.AlertRuleCostBudget) {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "ruleType is invalid")
		return
	}
	limit, offset, ok := parsePagination(w, r, 50, 200)
	if !ok {
		return
	}
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(query) > 200 {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "q must be at most 200 characters")
		return
	}
	page, err := s.service.ListAlertIncidents(r.Context(), domain.AlertIncidentFilter{
		Status: status, Severity: severity, RuleType: ruleType,
		InstanceID: strings.TrimSpace(r.URL.Query().Get("instanceId")), Query: query,
		Limit: limit, Offset: offset,
	})
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": page})
}

func (s *Server) getAlertIncident(w http.ResponseWriter, r *http.Request) {
	incident, err := s.service.GetAlertIncident(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": incident})
}

func (s *Server) listAlertTimeline(w http.ResponseWriter, r *http.Request) {
	events, err := s.service.ListAlertTimeline(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": events})
}

func (s *Server) acknowledgeAlertIncident(w http.ResponseWriter, r *http.Request) {
	if !emptyRequestBody(w, r, "acknowledge request body must be empty") {
		return
	}
	incident, err := s.service.AcknowledgeAlertIncident(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": incident})
}

func (s *Server) silenceAlertIncident(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Until time.Time `json:"until"`
	}
	if err := decodeJSON(w, r, &input); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	incident, err := s.service.SilenceAlertIncident(r.Context(), r.PathValue("id"), input.Until)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": incident})
}

func (s *Server) resolveAlertIncident(w http.ResponseWriter, r *http.Request) {
	if !emptyRequestBody(w, r, "resolve request body must be empty") {
		return
	}
	incident, err := s.service.ResolveAlertIncident(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": incident})
}

func (s *Server) listNotificationChannels(w http.ResponseWriter, r *http.Request) {
	channels, err := s.service.ListNotificationChannels(r.Context())
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": channels})
}

func (s *Server) createNotificationChannel(w http.ResponseWriter, r *http.Request) {
	var input application.CreateNotificationChannelInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	channel, err := s.service.CreateNotificationChannel(r.Context(), input)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"data": channel})
}

func (s *Server) updateNotificationChannel(w http.ResponseWriter, r *http.Request) {
	var input application.UpdateNotificationChannelInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	channel, err := s.service.UpdateNotificationChannel(r.Context(), r.PathValue("id"), input)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": channel})
}

func (s *Server) deleteNotificationChannel(w http.ResponseWriter, r *http.Request) {
	if err := s.service.ArchiveNotificationChannel(r.Context(), r.PathValue("id")); err != nil {
		s.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) testNotificationChannel(w http.ResponseWriter, r *http.Request) {
	if !emptyRequestBody(w, r, "test notification request body must be empty") {
		return
	}
	delivery, err := s.service.QueueTestNotification(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"data": delivery})
}

func (s *Server) listNotificationDeliveries(w http.ResponseWriter, r *http.Request) {
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	if !oneOf(status, "", "pending", "sending", "delivered", "failed") {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "delivery status is invalid")
		return
	}
	limit := 50
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 200 {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "limit must be between 1 and 200")
			return
		}
		limit = parsed
	}
	deliveries, err := s.service.ListNotificationDeliveries(r.Context(), domain.NotificationDeliveryFilter{
		Status: status, ChannelID: strings.TrimSpace(r.URL.Query().Get("channelId")), Limit: limit,
	})
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": deliveries})
}

func (s *Server) listInstances(w http.ResponseWriter, r *http.Request) {
	instances, err := s.service.ListInstances(r.Context())
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": instances})
}

func (s *Server) listResources(w http.ResponseWriter, r *http.Request) {
	limit := 200
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 500 {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "limit must be between 1 and 500")
			return
		}
		limit = parsed
	}
	includeDeleted := false
	if raw := strings.TrimSpace(r.URL.Query().Get("includeDeleted")); raw != "" {
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "includeDeleted must be true or false")
			return
		}
		includeDeleted = parsed
	}
	offset := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("offset")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 || parsed > 1_000_000 {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "offset must be between 0 and 1000000")
			return
		}
		offset = parsed
	}
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(query) > 200 {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "q must be at most 200 characters")
		return
	}
	health := strings.TrimSpace(r.URL.Query().Get("health"))
	if !oneOf(health, "", "available", "unavailable", "unknown", "attention", "stale", "retired") {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "health must be available, unavailable, unknown, attention, stale, or retired")
		return
	}
	sortField := strings.TrimSpace(r.URL.Query().Get("sort"))
	if sortField == "" {
		sortField = "name"
	}
	if !oneOf(sortField, "name", "displayName", "status", "firstSeen", "firstSeenAt", "lastSeen", "lastSeenAt", "attention") {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "sort must be displayName, status, firstSeenAt, lastSeenAt, or attention")
		return
	}
	direction := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("direction")))
	if direction == "" {
		direction = "asc"
	}
	if !oneOf(direction, "asc", "desc") {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "direction must be asc or desc")
		return
	}
	page, err := s.service.ListResources(r.Context(), domain.ResourceFilter{
		InstanceID:     strings.TrimSpace(r.URL.Query().Get("instanceId")),
		Kind:           strings.TrimSpace(r.URL.Query().Get("kind")),
		Status:         strings.TrimSpace(r.URL.Query().Get("status")),
		Query:          query,
		Health:         health,
		Sort:           sortField,
		Direction:      direction,
		IncludeDeleted: includeDeleted,
		Offset:         offset,
		Limit:          limit,
	})
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": page})
}

func (s *Server) getResource(w http.ResponseWriter, r *http.Request) {
	detail, err := s.service.GetResourceDetail(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": detail})
}

func (s *Server) executeResourceAction(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	body, err := io.ReadAll(r.Body)
	if err != nil || len(bytes.TrimSpace(body)) != 0 {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "management action request body must be empty")
		return
	}
	execution, err := s.service.ExecuteResourceAction(r.Context(), r.PathValue("id"), r.PathValue("action"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": execution})
}

func (s *Server) getResourceForm(w http.ResponseWriter, r *http.Request) {
	form, err := s.service.GetResourceForm(r.Context(), r.PathValue("id"), r.PathValue("form"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": form})
}

func (s *Server) previewResourceMutation(w http.ResponseWriter, r *http.Request) {
	var request domain.ResourceMutationRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	preview, err := s.service.PreviewResourceMutation(
		r.Context(), r.PathValue("id"), r.PathValue("form"), request,
	)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": preview})
}

func (s *Server) executeResourceMutation(w http.ResponseWriter, r *http.Request) {
	var request domain.ResourceMutationRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	execution, err := s.service.ExecuteResourceMutation(
		r.Context(), r.PathValue("id"), r.PathValue("form"), request,
	)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": execution})
}

func (s *Server) previewManagementTask(w http.ResponseWriter, r *http.Request) {
	var input application.PreviewManagementInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	preview, err := s.service.PreviewManagementTask(r.Context(), input)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": preview})
}

func (s *Server) listManagementTasks(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 50 {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "limit must be between 1 and 50")
			return
		}
		limit = parsed
	}
	tasks, err := s.service.ListManagementTasks(r.Context(), limit)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": tasks})
}

func (s *Server) createManagementTask(w http.ResponseWriter, r *http.Request) {
	var input application.CreateManagementTaskInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	task, err := s.service.CreateManagementTask(r.Context(), input)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"data": task})
}

func (s *Server) getManagementTask(w http.ResponseWriter, r *http.Request) {
	task, err := s.service.GetManagementTask(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": task})
}

func (s *Server) retryManagementTask(w http.ResponseWriter, r *http.Request) {
	if !emptyRequestBody(w, r, "management task retry request body must be empty") {
		return
	}
	task, err := s.service.RetryManagementTask(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"data": task})
}

func (s *Server) cancelManagementTask(w http.ResponseWriter, r *http.Request) {
	if !emptyRequestBody(w, r, "management task cancel request body must be empty") {
		return
	}
	task, err := s.service.CancelManagementTask(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": task})
}

func (s *Server) collectionStreams(w http.ResponseWriter, r *http.Request) {
	stream := strings.TrimSpace(r.URL.Query().Get("stream"))
	if !oneOf(stream, "", domain.CollectionStreamHealth, domain.CollectionStreamResources, domain.CollectionStreamUsage, domain.CollectionStreamRequests) {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "stream must be health, resources, usage, or requests")
		return
	}
	items, err := s.service.ListCollectionStreams(r.Context(), domain.CollectionStreamFilter{
		InstanceID: strings.TrimSpace(r.URL.Query().Get("instanceId")),
		Stream:     stream,
	})
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"data": map[string]any{
			"generatedAt": time.Now().UTC(),
			"items":       items,
		},
	})
}

func (s *Server) diagnostics(w http.ResponseWriter, r *http.Request) {
	report, err := s.service.Diagnostics(r.Context(), strings.TrimSpace(r.URL.Query().Get("instanceId")))
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": report})
}

func (s *Server) instanceCapabilities(w http.ResponseWriter, r *http.Request) {
	items, err := s.service.ListInstanceCapabilities(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": items})
}

func (s *Server) linkCPAMPPlugin(w http.ResponseWriter, r *http.Request) {
	var request domain.CPAMPLinkRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	result, err := s.service.LinkCPAMPPlugin(r.Context(), r.PathValue("id"), request)
	request.AdminKey = ""
	if err != nil {
		s.writeError(w, err)
		return
	}
	status := http.StatusOK
	if result.Created {
		status = http.StatusCreated
	}
	writeJSON(w, status, map[string]any{"data": result})
}

func (s *Server) usageReport(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	defaultTo := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).Add(24 * time.Hour)
	defaultFrom := defaultTo.AddDate(0, 0, -30)
	from, err := parseReportTime(r.URL.Query().Get("from"), defaultFrom, false)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "from must be an RFC3339 timestamp or YYYY-MM-DD date")
		return
	}
	to, err := parseReportTime(r.URL.Query().Get("to"), defaultTo, true)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "to must be an RFC3339 timestamp or YYYY-MM-DD date")
		return
	}
	if !from.Before(to) || to.Sub(from) > 366*24*time.Hour {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "usage range must be positive and no longer than 366 days")
		return
	}
	layer := domain.MeasurementLayer(strings.TrimSpace(r.URL.Query().Get("layer")))
	if layer != "" && layer != domain.MeasurementEdge && layer != domain.MeasurementUpstream {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "layer must be edge or upstream")
		return
	}
	report, err := s.service.UsageReport(r.Context(), domain.UsageFilter{
		InstanceID: strings.TrimSpace(r.URL.Query().Get("instanceId")),
		Layer:      layer,
		From:       from,
		To:         to,
	})
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": report})
}

func (s *Server) reliabilityReport(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	from, err := parseReportTime(r.URL.Query().Get("from"), now.Add(-24*time.Hour), false)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "from must be an RFC3339 timestamp or YYYY-MM-DD date")
		return
	}
	to, err := parseReportTime(r.URL.Query().Get("to"), now, true)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "to must be an RFC3339 timestamp or YYYY-MM-DD date")
		return
	}
	if !from.Before(to) || to.Sub(from) > 30*24*time.Hour {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "reliability range must be positive and no longer than 30 days")
		return
	}
	report, err := s.service.ReliabilityReport(r.Context(), domain.ReliabilityFilter{
		InstanceID: strings.TrimSpace(r.URL.Query().Get("instanceId")), From: from, To: to,
	})
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": report})
}

func (s *Server) getSLOPolicy(w http.ResponseWriter, r *http.Request) {
	policy, err := s.service.GetSLOPolicy(r.Context())
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": policy})
}

func (s *Server) updateSLOPolicy(w http.ResponseWriter, r *http.Request) {
	var input application.UpdateSLOPolicyInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	policy, err := s.service.UpdateSLOPolicy(r.Context(), input)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": policy})
}

func (s *Server) usageBreakdowns(w http.ResponseWriter, r *http.Request) {
	dimension := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("dimension")))
	if !oneOf(dimension, "channel", "model", "group", "provider", "upstream_host", "api_key") {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "dimension must be channel, model, group, provider, upstream_host, or api_key")
		return
	}
	metric := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("metric")))
	if metric == "" {
		if oneOf(dimension, "provider", "upstream_host", "api_key") {
			metric = "attempts"
		} else {
			metric = "requests"
		}
	}
	validMetric := oneOf(metric, "requests", "total_tokens", "cost_microunits")
	if oneOf(dimension, "provider", "upstream_host", "api_key") {
		validMetric = oneOf(metric, "attempts", "successes", "errors")
	}
	if !validMetric {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "metric is not available for the selected dimension")
		return
	}
	limit := 10
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 50 {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "limit must be between 1 and 50")
			return
		}
		limit = parsed
	}
	now := time.Now().UTC()
	defaultTo := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).Add(24 * time.Hour)
	defaultFrom := defaultTo.AddDate(0, 0, -30)
	from, err := parseReportTime(r.URL.Query().Get("from"), defaultFrom, false)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "from must be an RFC3339 timestamp or YYYY-MM-DD date")
		return
	}
	to, err := parseReportTime(r.URL.Query().Get("to"), defaultTo, true)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "to must be an RFC3339 timestamp or YYYY-MM-DD date")
		return
	}
	if !from.Before(to) || to.Sub(from) > 366*24*time.Hour {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "usage breakdown range must be positive and no longer than 366 days")
		return
	}
	layer := domain.MeasurementLayer(strings.TrimSpace(r.URL.Query().Get("layer")))
	if layer != "" && layer != domain.MeasurementEdge && layer != domain.MeasurementUpstream {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "layer must be edge or upstream")
		return
	}
	report, err := s.service.UsageBreakdowns(r.Context(), domain.UsageBreakdownFilter{
		InstanceID: strings.TrimSpace(r.URL.Query().Get("instanceId")),
		Layer:      layer,
		Dimension:  dimension,
		Metric:     metric,
		From:       from,
		To:         to,
		Limit:      limit,
	})
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": report})
}

func (s *Server) createInstance(w http.ResponseWriter, r *http.Request) {
	var input application.CreateInstanceInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	instance, err := s.service.CreateInstance(r.Context(), input)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"data": instance})
}

func (s *Server) getInstance(w http.ResponseWriter, r *http.Request) {
	instance, err := s.service.GetInstance(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": instance})
}

func (s *Server) updateInstance(w http.ResponseWriter, r *http.Request) {
	var input application.UpdateInstanceInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	instance, err := s.service.UpdateInstance(r.Context(), r.PathValue("id"), input)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": instance})
}

func (s *Server) deleteInstance(w http.ResponseWriter, r *http.Request) {
	if err := s.service.DeleteInstance(r.Context(), r.PathValue("id")); err != nil {
		s.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) putCredential(w http.ResponseWriter, r *http.Request) {
	var input connectors.Credential
	if err := decodeJSON(w, r, &input); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if err := s.service.SetCredential(r.Context(), r.PathValue("id"), input); err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": map[string]bool{"credentialConfigured": true}})
}

func (s *Server) probeInstance(w http.ResponseWriter, r *http.Request) {
	probe, err := s.service.ProbeInstance(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": probe})
}

func (s *Server) syncInstance(w http.ResponseWriter, r *http.Request) {
	request, err := s.service.SyncInstance(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"data": request})
}

func (s *Server) writeError(w http.ResponseWriter, err error) {
	var actionErr *application.ManagementActionError
	if errors.As(err, &actionErr) {
		writeAPIError(w, actionErr.HTTPStatus, actionErr.Code, actionErr.Message)
		return
	}
	if errors.Is(err, store.ErrNotFound) {
		writeAPIError(w, http.StatusNotFound, "not_found", "resource not found")
		return
	}
	if errors.Is(err, connectors.ErrRevisionConflict) {
		writeAPIError(w, http.StatusConflict, "revision_conflict", "resource changed since preview; reload the form")
		return
	}
	if errors.Is(err, store.ErrOutcomeUnknown) {
		s.logger.Error("storage transaction outcome is unknown", "error", err)
		writeAPIError(w, http.StatusServiceUnavailable, "outcome_unknown", "the change may have been applied; inspect current state before retrying")
		return
	}
	if errors.Is(err, store.ErrConflict) || errors.Is(err, store.ErrLeaseLost) {
		writeAPIError(w, http.StatusConflict, "conflict", err.Error())
		return
	}
	if errors.Is(err, store.ErrUnavailable) {
		s.logger.Error("storage request failed", "error", err)
		writeAPIError(w, http.StatusServiceUnavailable, "unavailable", "storage temporarily unavailable")
		return
	}
	message := err.Error()
	status := http.StatusBadRequest
	code := "invalid_request"
	writeAPIError(w, status, code, message)
}

func (s *Server) middleware(next *http.ServeMux) http.Handler {
	return s.securityMiddleware(next)
}

func (s *Server) validOperatorToken(r *http.Request) bool {
	values := r.Header.Values(operatorTokenHeader)
	if len(values) != 1 {
		return false
	}
	providedHash := sha256.Sum256([]byte(values[0]))
	return subtle.ConstantTimeCompare(providedHash[:], s.operatorTokenHash[:]) == 1
}

func isAPIWriteRequest(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	}
	return r.URL.Path == "/api/v1" || strings.HasPrefix(r.URL.Path, "/api/v1/")
}

func isLoopbackHost(hostPort string) bool {
	hostPort = strings.TrimSpace(hostPort)
	if hostPort == "" {
		return false
	}
	host := hostPort
	if parsedHost, _, err := net.SplitHostPort(hostPort); err == nil {
		host = parsedHost
	} else if strings.HasPrefix(hostPort, "[") && strings.HasSuffix(hostPort, "]") {
		host = strings.TrimSuffix(strings.TrimPrefix(hostPort, "["), "]")
	}
	return isLoopbackHostname(host)
}

func isLoopbackOrigin(origin string) bool {
	parsed, err := url.Parse(strings.TrimSpace(origin))
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.Opaque != "" {
		return false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	if (parsed.Path != "" && parsed.Path != "/") || parsed.RawQuery != "" || parsed.Fragment != "" {
		return false
	}
	return isLoopbackHostname(parsed.Hostname())
}

func isLoopbackHostname(host string) bool {
	host = strings.TrimSpace(host)
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func decodeJSON(w http.ResponseWriter, r *http.Request, target any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("request body must contain one JSON value")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeAPIError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{
		"error": map[string]string{
			"code":    code,
			"message": message,
		},
	})
}

func parseReportTime(raw string, fallback time.Time, inclusiveDate bool) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fallback, nil
	}
	if value, err := time.Parse(time.RFC3339, raw); err == nil {
		return value.UTC(), nil
	}
	value, err := time.Parse("2006-01-02", raw)
	if err != nil {
		return time.Time{}, err
	}
	if inclusiveDate {
		value = value.Add(24 * time.Hour)
	}
	return value.UTC(), nil
}

func oneOf(value string, allowed ...string) bool {
	for _, candidate := range allowed {
		if value == candidate {
			return true
		}
	}
	return false
}

func emptyRequestBody(w http.ResponseWriter, r *http.Request, message string) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	body, err := io.ReadAll(r.Body)
	if err != nil || len(bytes.TrimSpace(body)) != 0 {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", message)
		return false
	}
	return true
}

func parsePagination(w http.ResponseWriter, r *http.Request, defaultLimit, maxLimit int) (int, int, bool) {
	limit := defaultLimit
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > maxLimit {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", fmt.Sprintf("limit must be between 1 and %d", maxLimit))
			return 0, 0, false
		}
		limit = parsed
	}
	offset := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("offset")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 || parsed > 1_000_000 {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "offset must be between 0 and 1000000")
			return 0, 0, false
		}
		offset = parsed
	}
	return limit, offset, true
}

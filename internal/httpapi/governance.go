package httpapi

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/Sen62455/relayctl/internal/application"
	"github.com/Sen62455/relayctl/internal/domain"
)

func (s *Server) governanceOverview(w http.ResponseWriter, r *http.Request) {
	value, err := s.service.GovernanceOverview(r.Context())
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": value})
}

func (s *Server) captureConfigSnapshots(w http.ResponseWriter, r *http.Request) {
	var input struct {
		InstanceID string `json:"instanceId,omitempty"`
	}
	if err := decodeJSON(w, r, &input); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	value, err := s.service.CaptureConfigSnapshots(r.Context(), input.InstanceID)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"data": value})
}

func (s *Server) listConfigSnapshots(w http.ResponseWriter, r *http.Request) {
	value, err := s.service.ListConfigSnapshots(r.Context(), domain.ConfigSnapshotFilter{
		InstanceID: r.URL.Query().Get("instanceId"), ResourceID: r.URL.Query().Get("resourceId"),
		FormID: r.URL.Query().Get("formId"), Limit: governanceLimit(r),
	})
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": value})
}

func (s *Server) listConfigSnapshotDiffs(w http.ResponseWriter, r *http.Request) {
	value, err := s.service.ListConfigSnapshotDiffs(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": value})
}

func (s *Server) listConfigDrifts(w http.ResponseWriter, r *http.Request) {
	value, err := s.service.ListConfigDrifts(r.Context(), domain.ConfigDriftFilter{
		Status: r.URL.Query().Get("status"), Severity: r.URL.Query().Get("severity"),
		InstanceID: r.URL.Query().Get("instanceId"), TemplateID: r.URL.Query().Get("templateId"),
		Limit: governanceLimit(r),
	})
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": value})
}

func (s *Server) listDesiredStateTemplates(w http.ResponseWriter, r *http.Request) {
	value, err := s.service.ListDesiredStateTemplates(r.Context())
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": value})
}

func (s *Server) createDesiredStateTemplate(w http.ResponseWriter, r *http.Request) {
	var input application.DesiredStateTemplateInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	value, err := s.service.CreateDesiredStateTemplate(r.Context(), input)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"data": value})
}

func (s *Server) updateDesiredStateTemplate(w http.ResponseWriter, r *http.Request) {
	var input application.DesiredStateTemplateInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	value, err := s.service.UpdateDesiredStateTemplate(r.Context(), r.PathValue("id"), input)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": value})
}

func (s *Server) deleteDesiredStateTemplate(w http.ResponseWriter, r *http.Request) {
	if err := s.service.DeleteDesiredStateTemplate(r.Context(), r.PathValue("id")); err != nil {
		s.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) evaluateDesiredStateTemplate(w http.ResponseWriter, r *http.Request) {
	if !emptyRequestBody(w, r, "template evaluation does not accept a request body") {
		return
	}
	value, err := s.service.ReconcileConfigDrifts(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": value})
}

func (s *Server) listMaintenanceWindows(w http.ResponseWriter, r *http.Request) {
	value, err := s.service.ListMaintenanceWindows(r.Context())
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": value})
}

func (s *Server) createMaintenanceWindow(w http.ResponseWriter, r *http.Request) {
	var input application.MaintenanceWindowInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	value, err := s.service.CreateMaintenanceWindow(r.Context(), input)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"data": value})
}

func (s *Server) updateMaintenanceWindow(w http.ResponseWriter, r *http.Request) {
	var input application.MaintenanceWindowInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	value, err := s.service.UpdateMaintenanceWindow(r.Context(), r.PathValue("id"), input)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": value})
}

func (s *Server) deleteMaintenanceWindow(w http.ResponseWriter, r *http.Request) {
	if err := s.service.DeleteMaintenanceWindow(r.Context(), r.PathValue("id")); err != nil {
		s.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listRunbookBindings(w http.ResponseWriter, r *http.Request) {
	value, err := s.service.ListRunbookBindings(r.Context())
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": value})
}

func (s *Server) createRunbookBinding(w http.ResponseWriter, r *http.Request) {
	var input application.RunbookBindingInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	value, err := s.service.CreateRunbookBinding(r.Context(), input)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"data": value})
}

func (s *Server) updateRunbookBinding(w http.ResponseWriter, r *http.Request) {
	var input application.RunbookBindingInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	value, err := s.service.UpdateRunbookBinding(r.Context(), r.PathValue("id"), input)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": value})
}

func (s *Server) deleteRunbookBinding(w http.ResponseWriter, r *http.Request) {
	if err := s.service.DeleteRunbookBinding(r.Context(), r.PathValue("id")); err != nil {
		s.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listAutomationSuggestions(w http.ResponseWriter, r *http.Request) {
	value, err := s.service.ListAutomationSuggestions(r.Context(), domain.AutomationSuggestionFilter{
		Status: r.URL.Query().Get("status"), SourceType: r.URL.Query().Get("sourceType"),
		InstanceID: r.URL.Query().Get("instanceId"), Limit: governanceLimit(r),
	})
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": value})
}

func (s *Server) submitAutomationSuggestion(w http.ResponseWriter, r *http.Request) {
	var input application.SubmitAutomationSuggestionInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	value, err := s.service.SubmitAutomationSuggestion(r.Context(), r.PathValue("id"), input)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"data": value})
}

func (s *Server) dismissAutomationSuggestion(w http.ResponseWriter, r *http.Request) {
	if !emptyRequestBody(w, r, "suggestion dismissal does not accept a request body") {
		return
	}
	value, err := s.service.DismissAutomationSuggestion(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": value})
}

func (s *Server) listGovernanceChanges(w http.ResponseWriter, r *http.Request) {
	value, err := s.service.ListGovernanceChanges(r.Context(), domain.GovernanceChangeFilter{
		Status: r.URL.Query().Get("status"), InstanceID: r.URL.Query().Get("instanceId"), Limit: governanceLimit(r),
	})
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": value})
}

func (s *Server) getGovernanceChange(w http.ResponseWriter, r *http.Request) {
	value, err := s.service.GetGovernanceChange(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": value})
}

func (s *Server) approveGovernanceChange(w http.ResponseWriter, r *http.Request) {
	if !emptyRequestBody(w, r, "governance approval does not accept a request body") {
		return
	}
	value, err := s.service.ApproveGovernanceChange(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": value})
}

func (s *Server) rejectGovernanceChange(w http.ResponseWriter, r *http.Request) {
	if !emptyRequestBody(w, r, "governance rejection does not accept a request body") {
		return
	}
	value, err := s.service.RejectGovernanceChange(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": value})
}

func governanceLimit(r *http.Request) int {
	value := strings.TrimSpace(r.URL.Query().Get("limit"))
	if value == "" {
		return 100
	}
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed < 1 {
		return 100
	}
	if parsed > 500 {
		return 500
	}
	return parsed
}

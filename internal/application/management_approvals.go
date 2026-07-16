package application

import (
	"context"
	"errors"
	"strings"

	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/Sen62455/relayctl/internal/identity"
)

type CreateManagementApprovalInput struct {
	ResourceID       string         `json:"resourceId"`
	FormID           string         `json:"formId"`
	ExpectedRevision string         `json:"expectedRevision"`
	Values           map[string]any `json:"values"`
}

func (s *Service) CreateManagementApproval(ctx context.Context, input CreateManagementApprovalInput) (domain.ManagementApproval, error) {
	request := domain.ResourceMutationRequest{
		ExpectedRevision: input.ExpectedRevision,
		Values:           input.Values,
	}
	if err := validateResourceMutationRequest(&request); err != nil {
		return domain.ManagementApproval{}, err
	}
	resolved, err := s.resolveResourceMutation(ctx, input.ResourceID, input.FormID)
	if err != nil {
		return domain.ManagementApproval{}, err
	}
	if !resolved.definition.RequiresApproval {
		return domain.ManagementApproval{}, errors.New("this resource form does not require approval")
	}
	if approvalValuesContainSecret(request.Values) {
		return domain.ManagementApproval{}, errors.New("approval values cannot contain raw secrets")
	}
	previewCtx, cancel := context.WithTimeout(ctx, manualActionTimeout)
	preview, err := resolved.manager.PreviewResourceMutation(
		previewCtx, resolved.target, resolved.credential, resolved.context,
		resolved.detail.Resource, resolved.definition.ID, request,
	)
	cancel()
	if err != nil {
		return domain.ManagementApproval{}, err
	}
	if !preview.Changed {
		return domain.ManagementApproval{}, errors.New("approval cannot be created for an unchanged form")
	}
	now := s.now()
	return s.store.CreateManagementApproval(ctx, domain.ManagementApproval{
		ID: newID(), InstanceID: resolved.detail.Instance.ID,
		ResourceID: resolved.detail.Resource.ID, ResourceName: resolved.detail.Resource.DisplayName,
		FormID: resolved.definition.ID, FormLabel: resolved.definition.Label,
		RequestedBy: identity.Actor(ctx), Status: domain.ManagementApprovalPending,
		ExpectedRevision: request.ExpectedRevision, Values: request.Values, Preview: preview,
		Result: map[string]any{}, Revision: 1, RequestedAt: now, Timeline: []domain.ManagementApprovalEvent{},
	})
}

func (s *Service) ListManagementApprovals(ctx context.Context, filter domain.ManagementApprovalFilter) ([]domain.ManagementApproval, error) {
	filter.Status = strings.TrimSpace(filter.Status)
	filter.InstanceID = strings.TrimSpace(filter.InstanceID)
	if filter.Status != "" && !validApprovalStatus(filter.Status) {
		return nil, errors.New("management approval status is invalid")
	}
	if filter.Limit <= 0 {
		filter.Limit = 100
	}
	if filter.Limit > 500 {
		filter.Limit = 500
	}
	return s.store.ListManagementApprovals(ctx, filter)
}

func (s *Service) GetManagementApproval(ctx context.Context, id string) (domain.ManagementApproval, error) {
	return s.store.GetManagementApproval(ctx, strings.TrimSpace(id))
}

func (s *Service) RejectManagementApproval(ctx context.Context, id string) (domain.ManagementApproval, error) {
	return s.store.DecideManagementApproval(ctx, strings.TrimSpace(id), domain.ManagementApprovalRejected, identity.Actor(ctx), s.now())
}

func (s *Service) ApproveManagementApproval(ctx context.Context, id string) (domain.ManagementApproval, error) {
	id = strings.TrimSpace(id)
	actor := identity.Actor(ctx)
	approved, err := s.store.DecideManagementApproval(ctx, id, domain.ManagementApprovalApproved, actor, s.now())
	if err != nil {
		return domain.ManagementApproval{}, err
	}
	executing, err := s.store.BeginManagementApprovalExecution(ctx, approved.ID, actor, s.now())
	if err != nil {
		return domain.ManagementApproval{}, err
	}
	completion := domain.ManagementApprovalCompletion{
		ID: executing.ID, Status: domain.ManagementApprovalSucceeded, Actor: actor,
		Result: map[string]any{}, FinishedAt: s.now(),
	}
	resolved, resolveErr := s.resolveResourceMutation(ctx, executing.ResourceID, executing.FormID)
	if resolveErr != nil {
		completion.Status = domain.ManagementApprovalFailed
		completion.ErrorCode = "resource_unavailable"
		completion.ErrorMessage = truncateApprovalError(resolveErr.Error())
		return s.store.CompleteManagementApproval(ctx, completion)
	}
	if !resolved.definition.RequiresApproval {
		completion.Status = domain.ManagementApprovalFailed
		completion.ErrorCode = "approval_contract_changed"
		completion.ErrorMessage = "审批表单的能力合同已变化"
		return s.store.CompleteManagementApproval(ctx, completion)
	}
	execution, executeErr := s.executeResolvedResourceMutation(ctx, resolved, domain.ResourceMutationRequest{
		ExpectedRevision: executing.ExpectedRevision,
		Values:           executing.Values,
	}, "approved:"+actor)
	completion.FinishedAt = s.now()
	if executeErr != nil {
		failure := classifyManagementActionError(executeErr)
		completion.Status = domain.ManagementApprovalFailed
		completion.ErrorCode = failure.Code
		completion.ErrorMessage = truncateApprovalError(failure.Message)
	} else {
		changed := false
		if execution.Operation.Result.Changed != nil {
			changed = *execution.Operation.Result.Changed
		}
		completion.Result = map[string]any{
			"changed": changed, "operationId": execution.Operation.ID,
			"refreshScheduled": execution.RefreshScheduled,
		}
		if execution.Operation.HTTPStatus != nil {
			completion.Result["httpStatus"] = *execution.Operation.HTTPStatus
		}
	}
	return s.store.CompleteManagementApproval(ctx, completion)
}

func validApprovalStatus(value string) bool {
	switch value {
	case domain.ManagementApprovalPending, domain.ManagementApprovalApproved,
		domain.ManagementApprovalRejected, domain.ManagementApprovalExecuting,
		domain.ManagementApprovalSucceeded, domain.ManagementApprovalFailed:
		return true
	default:
		return false
	}
}

func approvalValuesContainSecret(values map[string]any) bool {
	for key, value := range values {
		key = strings.ToLower(strings.TrimSpace(key))
		if strings.Contains(key, "secret") || key == "token" || key == "api_key" || key == "apikey" || key == "code" {
			return true
		}
		if nested, ok := value.(map[string]any); ok && approvalValuesContainSecret(nested) {
			return true
		}
	}
	return false
}

func truncateApprovalError(value string) string {
	value = strings.TrimSpace(value)
	if len(value) <= 500 {
		return value
	}
	return value[:500]
}

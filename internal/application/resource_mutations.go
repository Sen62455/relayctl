package application

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/Sen62455/relayctl/internal/connectors"
	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/Sen62455/relayctl/internal/identity"
)

type ResourceMutationExecution struct {
	Operation        domain.ManagementOperation `json:"operation"`
	RefreshScheduled bool                       `json:"refreshScheduled"`
	ScheduledAt      *time.Time                 `json:"scheduledAt,omitempty"`
	OneTimeSecret    string                     `json:"oneTimeSecret,omitempty"`
}

type resourceMutationTarget struct {
	detail     domain.ResourceDetail
	manager    connectors.ResourceMutationManager
	definition domain.ResourceFormDefinition
	credential connectors.Credential
	context    connectors.ResourceActionContext
	target     connectors.Target
}

func (s *Service) GetResourceForm(ctx context.Context, resourceID, formID string) (domain.ManagementForm, error) {
	resolved, err := s.resolveResourceMutation(ctx, resourceID, formID)
	if err != nil {
		return domain.ManagementForm{}, err
	}
	formCtx, cancel := context.WithTimeout(ctx, manualActionTimeout)
	defer cancel()
	form, err := resolved.manager.GetResourceForm(
		formCtx, resolved.target, resolved.credential, resolved.context,
		resolved.detail.Resource, resolved.definition.ID,
	)
	if err != nil {
		return domain.ManagementForm{}, err
	}
	form.RequiresApproval = resolved.definition.RequiresApproval
	return form, nil
}

func (s *Service) PreviewResourceMutation(
	ctx context.Context,
	resourceID, formID string,
	request domain.ResourceMutationRequest,
) (domain.ManagementMutationPreview, error) {
	if err := validateResourceMutationRequest(&request); err != nil {
		return domain.ManagementMutationPreview{}, err
	}
	resolved, err := s.resolveResourceMutation(ctx, resourceID, formID)
	if err != nil {
		return domain.ManagementMutationPreview{}, err
	}
	previewCtx, cancel := context.WithTimeout(ctx, manualActionTimeout)
	defer cancel()
	return resolved.manager.PreviewResourceMutation(
		previewCtx, resolved.target, resolved.credential, resolved.context,
		resolved.detail.Resource, resolved.definition.ID, request,
	)
}

func (s *Service) ExecuteResourceMutation(
	ctx context.Context,
	resourceID, formID string,
	request domain.ResourceMutationRequest,
) (ResourceMutationExecution, error) {
	if err := validateResourceMutationRequest(&request); err != nil {
		return ResourceMutationExecution{}, err
	}
	resolved, err := s.resolveResourceMutation(ctx, resourceID, formID)
	if err != nil {
		return ResourceMutationExecution{}, err
	}
	if resolved.definition.RequiresApproval {
		return ResourceMutationExecution{}, &ManagementActionError{
			Code: "approval_required", Message: "该固定表单必须先提交审批，不能直接执行",
			HTTPStatus: 409,
		}
	}
	return s.executeResolvedResourceMutation(ctx, resolved, request, identity.Actor(ctx))
}

func (s *Service) executeResolvedResourceMutation(
	ctx context.Context,
	resolved resourceMutationTarget,
	request domain.ResourceMutationRequest,
	actor string,
) (ResourceMutationExecution, error) {
	startedAt := s.now()
	operation := domain.ManagementOperation{
		ID:          newID(),
		InstanceID:  resolved.detail.Instance.ID,
		ResourceID:  resolved.detail.Resource.ID,
		Actor:       actor,
		Action:      "form:" + resolved.definition.ID,
		ActionLabel: resolved.definition.Label,
		Status:      domain.ManagementOperationRunning,
		StartedAt:   startedAt,
		Result:      domain.ManagementActionResult{},
	}
	if err := s.store.StartManagementOperation(ctx, operation); err != nil {
		return ResourceMutationExecution{}, err
	}

	mutationCtx, cancel := context.WithTimeout(ctx, manualActionTimeout)
	response, mutationErr := resolved.manager.ExecuteResourceMutation(
		mutationCtx, resolved.target, resolved.credential, resolved.context,
		resolved.detail.Resource, resolved.definition.ID, request,
	)
	cancel()
	finishedAt := s.now()
	changed := response.Changed
	result := domain.ManagementActionResult{Changed: &changed}
	operation.FinishedAt = &finishedAt
	durationMS := max(finishedAt.Sub(startedAt).Milliseconds(), 0)
	operation.DurationMS = &durationMS
	operation.Result = result
	completion := domain.ManagementOperationCompletion{
		OperationID: operation.ID,
		FinishedAt:  finishedAt,
		Result:      result,
	}
	if response.HTTPStatus > 0 {
		httpStatus := response.HTTPStatus
		operation.HTTPStatus = &httpStatus
		completion.HTTPStatus = &httpStatus
	}
	if mutationErr != nil {
		failure := classifyManagementActionError(mutationErr)
		operation.Status = domain.ManagementOperationFailed
		operation.ErrorCode = failure.Code
		completion.Status = domain.ManagementOperationFailed
		completion.ErrorCode = failure.Code
		if remoteStatus := managementRemoteStatus(mutationErr); remoteStatus > 0 {
			operation.HTTPStatus = &remoteStatus
			completion.HTTPStatus = &remoteStatus
		}
		if err := s.completeManagementOperation(completion); err != nil {
			return ResourceMutationExecution{}, err
		}
		return ResourceMutationExecution{Operation: operation}, failure
	}

	operation.Status = domain.ManagementOperationSucceeded
	completion.Status = domain.ManagementOperationSucceeded
	if err := s.completeManagementOperation(completion); err != nil {
		return ResourceMutationExecution{}, err
	}
	execution := ResourceMutationExecution{Operation: operation, OneTimeSecret: response.OneTimeSecret}
	scheduledAt := s.now()
	refreshCtx, cancelRefresh := context.WithTimeout(context.Background(), 3*time.Second)
	refreshErr := s.store.ScheduleCollections(refreshCtx, resolved.detail.Instance.ID, []string{domain.CollectionStreamResources}, scheduledAt)
	cancelRefresh()
	if refreshErr == nil {
		execution.RefreshScheduled = true
		execution.ScheduledAt = &scheduledAt
	}
	return execution, nil
}

func (s *Service) resolveResourceMutation(ctx context.Context, resourceID, formID string) (resourceMutationTarget, error) {
	resourceID = strings.TrimSpace(resourceID)
	formID = strings.TrimSpace(formID)
	if resourceID == "" || formID == "" || len(formID) > 64 {
		return resourceMutationTarget{}, errors.New("resource form is invalid")
	}
	detail, err := s.GetResourceDetail(ctx, resourceID)
	if err != nil {
		return resourceMutationTarget{}, err
	}
	if detail.Resource.DeletedAt != nil {
		return resourceMutationTarget{}, errors.New("retired resources cannot be managed")
	}
	if !detail.Instance.Enabled {
		return resourceMutationTarget{}, errors.New("instance must be enabled before managing resources")
	}
	if !detail.Instance.CredentialConfigured {
		return resourceMutationTarget{}, errors.New("instance management credential is not configured")
	}
	if s.connectors == nil {
		return resourceMutationTarget{}, errors.New("connector registry is not configured")
	}
	connector, exists := s.connectors.Get(detail.Instance.Kind)
	if !exists {
		return resourceMutationTarget{}, errors.New("connector is not registered")
	}
	manager, supported := connector.(connectors.ResourceMutationManager)
	if !supported {
		return resourceMutationTarget{}, errors.New("fixed form management is not supported for this platform")
	}
	var definition *domain.ResourceFormDefinition
	for index := range detail.Forms {
		if detail.Forms[index].ID == formID {
			value := detail.Forms[index]
			definition = &value
			break
		}
	}
	if definition == nil {
		return resourceMutationTarget{}, errors.New("resource form is not available")
	}
	credential, err := s.loadCredential(ctx, detail.Instance)
	if err != nil {
		return resourceMutationTarget{}, err
	}
	actionContext := connectors.ResourceActionContext{
		InstanceVersion: detail.Instance.Version,
		Capabilities:    append([]string(nil), detail.Instance.Capabilities...),
	}
	return resourceMutationTarget{
		detail:     detail,
		manager:    manager,
		definition: *definition,
		credential: credential,
		context:    actionContext,
		target: connectors.Target{
			BaseURL:   detail.Instance.BaseURL,
			VerifyTLS: detail.Instance.VerifyTLS,
			Timeout:   minDuration(time.Duration(detail.Instance.TimeoutMS)*time.Millisecond, manualActionTimeout),
		},
	}, nil
}

func validateResourceMutationRequest(request *domain.ResourceMutationRequest) error {
	request.ExpectedRevision = strings.TrimSpace(request.ExpectedRevision)
	if request.ExpectedRevision == "" || len(request.ExpectedRevision) > 128 {
		return errors.New("expectedRevision is required")
	}
	if request.Values == nil {
		return errors.New("values must be an object")
	}
	return nil
}

package application

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/Sen62455/relayctl/internal/identity"
)

const (
	defaultAlertEvaluationInterval  = 30 * time.Second
	defaultNotificationPollInterval = 2 * time.Second
	notificationLeaseDuration       = 30 * time.Second
	notificationRequestTimeout      = 10 * time.Second
	maxNotificationAttempts         = 3
)

type CreateAlertRuleInput struct {
	Name                string  `json:"name"`
	Type                string  `json:"type"`
	Severity            string  `json:"severity"`
	Enabled             *bool   `json:"enabled,omitempty"`
	InstanceID          string  `json:"instanceId,omitempty"`
	Stream              string  `json:"stream,omitempty"`
	ResourceKind        string  `json:"resourceKind,omitempty"`
	Metric              string  `json:"metric,omitempty"`
	Threshold           float64 `json:"threshold,omitempty"`
	WindowSeconds       int     `json:"windowSeconds,omitempty"`
	ConsecutiveFailures int     `json:"consecutiveFailures,omitempty"`
	StaleAfterSeconds   int     `json:"staleAfterSeconds,omitempty"`
}

type UpdateAlertRuleInput struct {
	Name                *string  `json:"name,omitempty"`
	Severity            *string  `json:"severity,omitempty"`
	Enabled             *bool    `json:"enabled,omitempty"`
	InstanceID          *string  `json:"instanceId,omitempty"`
	Stream              *string  `json:"stream,omitempty"`
	ResourceKind        *string  `json:"resourceKind,omitempty"`
	Metric              *string  `json:"metric,omitempty"`
	Threshold           *float64 `json:"threshold,omitempty"`
	WindowSeconds       *int     `json:"windowSeconds,omitempty"`
	ConsecutiveFailures *int     `json:"consecutiveFailures,omitempty"`
	StaleAfterSeconds   *int     `json:"staleAfterSeconds,omitempty"`
}

type CreateNotificationChannelInput struct {
	Name    string         `json:"name"`
	Type    string         `json:"type"`
	Enabled *bool          `json:"enabled,omitempty"`
	Config  map[string]any `json:"config"`
}

type UpdateNotificationChannelInput struct {
	Name    *string        `json:"name,omitempty"`
	Enabled *bool          `json:"enabled,omitempty"`
	Config  map[string]any `json:"config,omitempty"`
}

type webhookChannelConfig struct {
	URL    string `json:"url"`
	Secret string `json:"secret,omitempty"`
}

type telegramChannelConfig struct {
	BotToken string `json:"botToken"`
	ChatID   string `json:"chatId"`
}

type emailChannelConfig struct {
	SMTPHost   string   `json:"smtpHost"`
	SMTPPort   int      `json:"smtpPort"`
	Encryption string   `json:"encryption"`
	Username   string   `json:"username,omitempty"`
	Password   string   `json:"password,omitempty"`
	From       string   `json:"from"`
	To         []string `json:"to"`
}

type notificationPayload struct {
	SchemaVersion int                   `json:"schemaVersion"`
	EventType     string                `json:"eventType"`
	GeneratedAt   time.Time             `json:"generatedAt"`
	Incident      *domain.AlertIncident `json:"incident,omitempty"`
	Test          bool                  `json:"test,omitempty"`
}

type notificationSendResult struct {
	ResponseStatus int
	ErrorCode      string
	Retryable      bool
}

func (s *Service) ListAlertRules(ctx context.Context) ([]domain.AlertRule, error) {
	return s.store.ListAlertRules(ctx)
}

func (s *Service) CreateAlertRule(ctx context.Context, input CreateAlertRuleInput) (domain.AlertRule, error) {
	now := s.now()
	rule := domain.AlertRule{
		ID: newID(), Name: strings.TrimSpace(input.Name), Type: strings.TrimSpace(input.Type),
		Severity: strings.TrimSpace(input.Severity), Enabled: true,
		InstanceID: strings.TrimSpace(input.InstanceID), Stream: strings.TrimSpace(input.Stream),
		ResourceKind: strings.TrimSpace(input.ResourceKind), Metric: strings.TrimSpace(input.Metric),
		Threshold: input.Threshold, WindowSeconds: input.WindowSeconds,
		ConsecutiveFailures: input.ConsecutiveFailures, StaleAfterSeconds: input.StaleAfterSeconds,
		CreatedAt: now, UpdatedAt: now,
	}
	if input.Enabled != nil {
		rule.Enabled = *input.Enabled
	}
	applyAlertRuleDefaults(&rule)
	if err := s.validateAlertRule(ctx, rule); err != nil {
		return domain.AlertRule{}, err
	}
	return s.store.CreateAlertRule(ctx, rule)
}

func (s *Service) UpdateAlertRule(ctx context.Context, id string, input UpdateAlertRuleInput) (domain.AlertRule, error) {
	rule, err := s.store.GetAlertRule(ctx, id)
	if err != nil {
		return domain.AlertRule{}, err
	}
	if input.Name != nil {
		rule.Name = strings.TrimSpace(*input.Name)
	}
	if input.Severity != nil {
		rule.Severity = strings.TrimSpace(*input.Severity)
	}
	if input.Enabled != nil {
		rule.Enabled = *input.Enabled
	}
	if input.InstanceID != nil {
		rule.InstanceID = strings.TrimSpace(*input.InstanceID)
	}
	if input.Stream != nil {
		rule.Stream = strings.TrimSpace(*input.Stream)
	}
	if input.ResourceKind != nil {
		rule.ResourceKind = strings.TrimSpace(*input.ResourceKind)
	}
	if input.Metric != nil {
		rule.Metric = strings.TrimSpace(*input.Metric)
	}
	if input.Threshold != nil {
		rule.Threshold = *input.Threshold
	}
	if input.WindowSeconds != nil {
		rule.WindowSeconds = *input.WindowSeconds
	}
	if input.ConsecutiveFailures != nil {
		rule.ConsecutiveFailures = *input.ConsecutiveFailures
	}
	if input.StaleAfterSeconds != nil {
		rule.StaleAfterSeconds = *input.StaleAfterSeconds
	}
	rule.UpdatedAt = s.now()
	if err := s.validateAlertRule(ctx, rule); err != nil {
		return domain.AlertRule{}, err
	}
	return s.store.UpdateAlertRule(ctx, rule)
}

func (s *Service) ArchiveAlertRule(ctx context.Context, id string) error {
	rule, err := s.store.GetAlertRule(ctx, id)
	if err != nil {
		return err
	}
	if rule.Builtin {
		return errors.New("built-in alert rules can be disabled but not deleted")
	}
	return s.store.ArchiveAlertRule(ctx, id, s.now())
}

func (s *Service) ListAlertIncidents(ctx context.Context, filter domain.AlertIncidentFilter) (domain.AlertIncidentPage, error) {
	return s.store.ListAlertIncidents(ctx, filter)
}

func (s *Service) GetAlertIncident(ctx context.Context, id string) (domain.AlertIncident, error) {
	return s.store.GetAlertIncident(ctx, id)
}

func (s *Service) ListAlertTimeline(ctx context.Context, id string) ([]domain.AlertTimelineEvent, error) {
	return s.store.ListAlertTimeline(ctx, id)
}

func (s *Service) AcknowledgeAlertIncident(ctx context.Context, id string) (domain.AlertIncident, error) {
	return s.store.AcknowledgeAlertIncident(ctx, id, identity.Actor(ctx), s.now())
}

func (s *Service) SilenceAlertIncident(ctx context.Context, id string, until time.Time) (domain.AlertIncident, error) {
	now := s.now()
	until = until.UTC()
	if !until.After(now) || until.After(now.Add(365*24*time.Hour)) {
		return domain.AlertIncident{}, errors.New("silence end must be in the future and within one year")
	}
	return s.store.SilenceAlertIncident(ctx, id, identity.Actor(ctx), until, now)
}

func (s *Service) ResolveAlertIncident(ctx context.Context, id string) (domain.AlertIncident, error) {
	return s.store.ResolveAlertIncident(ctx, id, identity.Actor(ctx), s.now())
}

func (s *Service) EvaluateAlerts(ctx context.Context) ([]domain.AlertIncident, error) {
	rules, err := s.store.ListAlertRules(ctx)
	if err != nil {
		return nil, err
	}
	now := s.now()
	evaluated := make([]string, 0, len(rules))
	signals := make([]domain.AlertSignal, 0)
	for _, rule := range rules {
		if !rule.Enabled {
			continue
		}
		ruleSignals, err := s.evaluateAlertRule(ctx, rule, now)
		if err != nil {
			return nil, fmt.Errorf("evaluate alert rule %s: %w", rule.Name, err)
		}
		evaluated = append(evaluated, rule.ID)
		signals = append(signals, ruleSignals...)
	}
	incidents, err := s.store.ReconcileAlertSignals(ctx, evaluated, signals, now)
	if err != nil {
		return nil, err
	}
	active, activeErr := s.store.ListAlertIncidents(ctx, domain.AlertIncidentFilter{Status: "active", Limit: 500})
	if activeErr != nil {
		return nil, fmt.Errorf("list active alerts for runbooks: %w", activeErr)
	}
	runbookIncidents := append(append([]domain.AlertIncident(nil), incidents...), active.Items...)
	if err := s.GenerateRunbookSuggestions(ctx, runbookIncidents); err != nil {
		return nil, fmt.Errorf("generate alert runbook suggestions: %w", err)
	}
	return incidents, nil
}

func (s *Service) evaluateAlertRule(ctx context.Context, rule domain.AlertRule, now time.Time) ([]domain.AlertSignal, error) {
	switch rule.Type {
	case domain.AlertRuleInstanceDown:
		instances, err := s.store.ListInstances(ctx)
		if err != nil {
			return nil, err
		}
		result := make([]domain.AlertSignal, 0)
		for _, instance := range instances {
			if !instance.Enabled || rule.InstanceID != "" && rule.InstanceID != instance.ID || instance.Status != domain.HealthDown {
				continue
			}
			detail := "最近一次健康探测失败"
			if instance.LastError != "" {
				detail += "，错误已记录为安全摘要"
			}
			result = append(result, alertSignal(rule, []string{instance.ID}, instance.ID, "", "实例离线："+instance.Name, detail, 1, 1, map[string]any{"status": instance.Status}))
		}
		return result, nil

	case domain.AlertRuleCollectorStale:
		streams, err := s.store.ListCollectionStreams(ctx, domain.CollectionStreamFilter{InstanceID: rule.InstanceID, Stream: rule.Stream})
		if err != nil {
			return nil, err
		}
		result := make([]domain.AlertSignal, 0)
		for _, stream := range streams {
			if !stream.Enabled || !stream.InstanceEnabled || stream.State == "disabled" || stream.State == "running" {
				continue
			}
			stale := stream.State == "stale"
			if stream.LastSuccessAt == nil && stream.State == "never" {
				stale = now.After(stream.NextRunAt.Add(time.Duration(rule.StaleAfterSeconds) * time.Second))
			}
			if !stale {
				continue
			}
			ageSeconds := float64(rule.StaleAfterSeconds)
			if stream.LastSuccessAt != nil {
				ageSeconds = now.Sub(*stream.LastSuccessAt).Seconds()
			}
			detail := fmt.Sprintf("%s 采集流超过预期时间未成功更新", alertStreamLabel(stream.Stream))
			result = append(result, alertSignal(rule, []string{stream.InstanceID, stream.Stream}, stream.InstanceID, "", "采集陈旧："+stream.InstanceName, detail, ageSeconds, float64(rule.StaleAfterSeconds), map[string]any{"stream": stream.Stream, "state": stream.State, "lastSuccessAt": stream.LastSuccessAt}))
		}
		return result, nil

	case domain.AlertRuleResourceUnavailable:
		groups, err := s.store.ListResourceRiskGroups(ctx, rule.InstanceID, rule.ResourceKind, 3)
		if err != nil {
			return nil, err
		}
		result := make([]domain.AlertSignal, 0, len(groups))
		for _, group := range groups {
			if float64(group.Count) < rule.Threshold {
				continue
			}
			samples := make([]string, 0, len(group.Samples))
			for _, resource := range group.Samples {
				samples = append(samples, resource.DisplayName)
			}
			detail := fmt.Sprintf("%s 中有 %d 个%s不可用", group.InstanceName, group.Count, resourceKindLabel(group.Kind))
			if len(samples) > 0 {
				detail += "，样本：" + strings.Join(samples, "、")
			}
			result = append(result, alertSignal(rule, []string{group.InstanceID, group.Kind}, group.InstanceID, group.Kind, "资源不可用："+group.InstanceName, detail, float64(group.Count), rule.Threshold, map[string]any{"count": group.Count, "samples": samples}))
		}
		return result, nil

	case domain.AlertRuleCollectionFailures:
		streams, err := s.store.ListCollectionStreams(ctx, domain.CollectionStreamFilter{InstanceID: rule.InstanceID, Stream: rule.Stream})
		if err != nil {
			return nil, err
		}
		result := make([]domain.AlertSignal, 0)
		for _, stream := range streams {
			if !stream.Enabled || !stream.InstanceEnabled || stream.FailureCount < rule.ConsecutiveFailures {
				continue
			}
			detail := fmt.Sprintf("%s 采集流已连续失败 %d 次", alertStreamLabel(stream.Stream), stream.FailureCount)
			result = append(result, alertSignal(rule, []string{stream.InstanceID, stream.Stream}, stream.InstanceID, "", "连续采集失败："+stream.InstanceName, detail, float64(stream.FailureCount), float64(rule.ConsecutiveFailures), map[string]any{"stream": stream.Stream, "failureCount": stream.FailureCount, "errorCode": stream.LastErrorCode}))
		}
		return result, nil

	case domain.AlertRuleUsageThreshold, domain.AlertRuleCostBudget:
		window := time.Duration(rule.WindowSeconds) * time.Second
		report, err := s.UsageReport(ctx, domain.UsageFilter{InstanceID: rule.InstanceID, From: now.Add(-window), To: now})
		if err != nil {
			return nil, err
		}
		metric := rule.Metric
		if rule.Type == domain.AlertRuleCostBudget {
			metric = "cost_usd"
		}
		value := alertUsageValue(report.Summaries, metric)
		if value < rule.Threshold {
			return []domain.AlertSignal{}, nil
		}
		scope := "全部实例"
		parts := []string{"global"}
		if rule.InstanceID != "" {
			instance, lookupErr := s.store.GetInstance(ctx, rule.InstanceID)
			if lookupErr != nil {
				return nil, lookupErr
			}
			scope = instance.Name
			parts = []string{instance.ID}
		}
		title := "用量超过阈值：" + scope
		detail := fmt.Sprintf("最近 %s的%s为 %s，阈值为 %s", alertWindowLabel(rule.WindowSeconds), alertMetricLabel(metric), formatAlertValue(metric, value), formatAlertValue(metric, rule.Threshold))
		if rule.Type == domain.AlertRuleCostBudget {
			title = "成本预算超限：" + scope
		}
		return []domain.AlertSignal{alertSignal(rule, parts, rule.InstanceID, "", title, detail, value, rule.Threshold, map[string]any{"metric": metric, "windowSeconds": rule.WindowSeconds})}, nil
	}
	return nil, errors.New("unsupported alert rule type")
}

func (s *Service) validateAlertRule(ctx context.Context, rule domain.AlertRule) error {
	if len(rule.Name) < 1 || len(rule.Name) > 160 {
		return errors.New("alert rule name must be between 1 and 160 characters")
	}
	if !oneOfString(rule.Type, domain.AlertRuleInstanceDown, domain.AlertRuleCollectorStale, domain.AlertRuleResourceUnavailable, domain.AlertRuleCollectionFailures, domain.AlertRuleUsageThreshold, domain.AlertRuleCostBudget) {
		return errors.New("alert rule type is invalid")
	}
	if !oneOfString(rule.Severity, domain.AlertSeverityInfo, domain.AlertSeverityWarning, domain.AlertSeverityCritical) {
		return errors.New("alert severity is invalid")
	}
	if rule.InstanceID != "" {
		if _, err := s.store.GetInstance(ctx, rule.InstanceID); err != nil {
			return err
		}
	}
	if rule.Stream != "" && !oneOfString(rule.Stream, domain.CollectionStreamHealth, domain.CollectionStreamResources, domain.CollectionStreamUsage, domain.CollectionStreamRequests) {
		return errors.New("alert stream is invalid")
	}
	if len(rule.ResourceKind) > 80 || len(rule.Metric) > 80 {
		return errors.New("alert rule scope is too long")
	}
	switch rule.Type {
	case domain.AlertRuleCollectorStale:
		if rule.StaleAfterSeconds < 60 || rule.StaleAfterSeconds > 2_592_000 {
			return errors.New("stale threshold must be between 60 seconds and 30 days")
		}
	case domain.AlertRuleResourceUnavailable:
		if rule.Threshold < 1 || rule.Threshold > 1_000_000 {
			return errors.New("resource threshold must be between 1 and 1000000")
		}
	case domain.AlertRuleCollectionFailures:
		if rule.ConsecutiveFailures < 1 || rule.ConsecutiveFailures > 100 {
			return errors.New("consecutive failure threshold must be between 1 and 100")
		}
	case domain.AlertRuleUsageThreshold:
		if !oneOfString(rule.Metric, "requests", "attempts", "errors", "total_tokens") {
			return errors.New("usage metric is invalid")
		}
		if rule.Threshold <= 0 || rule.WindowSeconds < 300 || rule.WindowSeconds > 31_536_000 {
			return errors.New("usage threshold and window are invalid")
		}
	case domain.AlertRuleCostBudget:
		if rule.Threshold <= 0 || rule.WindowSeconds < 3600 || rule.WindowSeconds > 31_536_000 {
			return errors.New("cost budget and window are invalid")
		}
	}
	return nil
}

func applyAlertRuleDefaults(rule *domain.AlertRule) {
	if rule.Severity == "" {
		rule.Severity = domain.AlertSeverityWarning
	}
	switch rule.Type {
	case domain.AlertRuleCollectorStale:
		if rule.StaleAfterSeconds == 0 {
			rule.StaleAfterSeconds = 900
		}
	case domain.AlertRuleResourceUnavailable:
		if rule.Threshold == 0 {
			rule.Threshold = 1
		}
	case domain.AlertRuleCollectionFailures:
		if rule.ConsecutiveFailures == 0 {
			rule.ConsecutiveFailures = 3
		}
	case domain.AlertRuleUsageThreshold:
		if rule.Metric == "" {
			rule.Metric = "requests"
		}
		if rule.Threshold == 0 {
			rule.Threshold = 1_000_000
		}
		if rule.WindowSeconds == 0 {
			rule.WindowSeconds = 86_400
		}
	case domain.AlertRuleCostBudget:
		if rule.Threshold == 0 {
			rule.Threshold = 100
		}
		if rule.WindowSeconds == 0 {
			rule.WindowSeconds = 2_592_000
		}
	}
}

func alertSignal(rule domain.AlertRule, scope []string, instanceID, resourceKind, title, detail string, value, threshold float64, context map[string]any) domain.AlertSignal {
	parts := append([]string{rule.ID}, scope...)
	return domain.AlertSignal{
		Fingerprint: alertFingerprint(parts...), RuleID: rule.ID, Severity: rule.Severity,
		Title: title, Detail: detail, InstanceID: instanceID, ResourceKind: resourceKind,
		Value: value, Threshold: threshold, Context: context,
	}
}

func alertFingerprint(parts ...string) string {
	hash := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(hash[:])
}

func alertUsageValue(summaries []domain.UsageLayerSummary, metric string) float64 {
	var value float64
	for _, summary := range summaries {
		switch metric {
		case "requests":
			value += float64(summary.Requests)
		case "attempts":
			value += float64(summary.Attempts)
		case "errors":
			value += float64(summary.Errors)
		case "total_tokens":
			value += float64(summary.TotalTokens)
		case "cost_usd":
			value += float64(summary.CostMicrounits) / 1_000_000
		}
	}
	return value
}

func (s *Service) ListNotificationChannels(ctx context.Context) ([]domain.NotificationChannel, error) {
	return s.store.ListNotificationChannels(ctx)
}

func (s *Service) CreateNotificationChannel(ctx context.Context, input CreateNotificationChannelInput) (domain.NotificationChannel, error) {
	if s.secretBox == nil {
		return domain.NotificationChannel{}, errors.New("notification encryption is not configured")
	}
	name := strings.TrimSpace(input.Name)
	typeName := strings.TrimSpace(input.Type)
	if len(name) < 1 || len(name) > 160 {
		return domain.NotificationChannel{}, errors.New("notification channel name must be between 1 and 160 characters")
	}
	if !oneOfString(typeName, domain.NotificationWebhook, domain.NotificationTelegram, domain.NotificationEmail) {
		return domain.NotificationChannel{}, errors.New("notification channel type is invalid")
	}
	normalized, target, err := normalizeNotificationConfig(typeName, input.Config)
	if err != nil {
		return domain.NotificationChannel{}, err
	}
	now := s.now()
	channel := domain.NotificationChannel{ID: newID(), Name: name, Type: typeName, Enabled: true, Configured: true, Target: target, CreatedAt: now, UpdatedAt: now}
	if input.Enabled != nil {
		channel.Enabled = *input.Enabled
	}
	encrypted, err := s.secretBox.Encrypt(normalized, notificationChannelAAD(channel))
	if err != nil {
		return domain.NotificationChannel{}, err
	}
	return s.store.CreateNotificationChannel(ctx, channel, encrypted)
}

func (s *Service) UpdateNotificationChannel(ctx context.Context, id string, input UpdateNotificationChannelInput) (domain.NotificationChannel, error) {
	channel, _, err := s.store.GetNotificationChannelConfig(ctx, id)
	if err != nil {
		return domain.NotificationChannel{}, err
	}
	if input.Name != nil {
		channel.Name = strings.TrimSpace(*input.Name)
	}
	if len(channel.Name) < 1 || len(channel.Name) > 160 {
		return domain.NotificationChannel{}, errors.New("notification channel name must be between 1 and 160 characters")
	}
	if input.Enabled != nil {
		channel.Enabled = *input.Enabled
	}
	var encryptedConfig *domain.EncryptedCredential
	if input.Config != nil {
		normalized, target, err := normalizeNotificationConfig(channel.Type, input.Config)
		if err != nil {
			return domain.NotificationChannel{}, err
		}
		channel.Target = target
		encrypted, err := s.secretBox.Encrypt(normalized, notificationChannelAAD(channel))
		if err != nil {
			return domain.NotificationChannel{}, err
		}
		encryptedConfig = &encrypted
	}
	channel.UpdatedAt = s.now()
	return s.store.UpdateNotificationChannel(ctx, channel, encryptedConfig)
}

func (s *Service) ArchiveNotificationChannel(ctx context.Context, id string) error {
	return s.store.ArchiveNotificationChannel(ctx, id, s.now())
}

func (s *Service) QueueTestNotification(ctx context.Context, id string) (domain.NotificationDelivery, error) {
	return s.store.QueueTestNotification(ctx, id, s.now())
}

func (s *Service) ListNotificationDeliveries(ctx context.Context, filter domain.NotificationDeliveryFilter) ([]domain.NotificationDelivery, error) {
	return s.store.ListNotificationDeliveries(ctx, filter)
}

func (s *Service) RunAlertWorker(ctx context.Context, logger *slog.Logger) error {
	if logger == nil {
		logger = slog.Default()
	}
	worker := "alert-worker-" + newID()
	evaluationTicker := time.NewTicker(defaultAlertEvaluationInterval)
	deliveryTicker := time.NewTicker(defaultNotificationPollInterval)
	defer evaluationTicker.Stop()
	defer deliveryTicker.Stop()

	logger.InfoContext(ctx, "alert worker started", "evaluationInterval", defaultAlertEvaluationInterval)
	s.runAlertEvaluation(ctx, logger)
	s.runNotificationBatch(ctx, worker, logger)
	for {
		select {
		case <-ctx.Done():
			logger.Info("alert worker stopped")
			return nil
		case <-evaluationTicker.C:
			s.runAlertEvaluation(ctx, logger)
		case <-deliveryTicker.C:
			s.runNotificationBatch(ctx, worker, logger)
		}
	}
}

func (s *Service) runAlertEvaluation(ctx context.Context, logger *slog.Logger) {
	evaluationCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	changed, err := s.EvaluateAlerts(evaluationCtx)
	if err != nil {
		if ctx.Err() == nil {
			logger.ErrorContext(ctx, "evaluate alerts", "error", err)
		}
		return
	}
	if len(changed) > 0 {
		logger.InfoContext(ctx, "alert incidents changed", "count", len(changed))
	}
}

func (s *Service) runNotificationBatch(ctx context.Context, worker string, logger *slog.Logger) {
	claimCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	deliveries, err := s.store.ClaimNotificationDeliveries(claimCtx, worker, 5, notificationLeaseDuration)
	cancel()
	if err != nil {
		if ctx.Err() == nil {
			logger.ErrorContext(ctx, "claim notification deliveries", "error", err)
		}
		return
	}
	for _, delivery := range deliveries {
		result := s.sendNotification(ctx, delivery)
		now := s.now()
		completion := domain.NotificationDeliveryCompletion{
			DeliveryID: delivery.ID, Worker: delivery.LeaseOwner, AttemptedAt: now,
			Delivered: result.ErrorCode == "", ResponseStatus: result.ResponseStatus, ErrorCode: result.ErrorCode,
		}
		if result.ErrorCode != "" && result.Retryable && delivery.AttemptCount < maxNotificationAttempts {
			retryAt := now.Add(notificationRetryDelay(delivery.AttemptCount))
			completion.RetryAt = &retryAt
		}
		completeCtx, completeCancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := s.store.CompleteNotificationDelivery(completeCtx, completion)
		completeCancel()
		if err != nil {
			logger.Error("complete notification delivery", "deliveryId", delivery.ID, "error", err)
		} else if result.ErrorCode != "" {
			logger.Warn("notification delivery failed", "deliveryId", delivery.ID, "channelType", delivery.ChannelType, "errorCode", result.ErrorCode, "retry", completion.RetryAt != nil)
		}
	}
}

func (s *Service) sendNotification(ctx context.Context, delivery domain.NotificationDelivery) notificationSendResult {
	channel, encrypted, err := s.store.GetNotificationChannelConfig(ctx, delivery.ChannelID)
	if err != nil {
		return notificationSendResult{ErrorCode: "channel_unavailable"}
	}
	if !channel.Enabled {
		return notificationSendResult{ErrorCode: "channel_disabled"}
	}
	plaintext, err := s.secretBox.Decrypt(encrypted, notificationChannelAAD(channel))
	if err != nil {
		return notificationSendResult{ErrorCode: "config_decryption_failed"}
	}
	payload := notificationPayload{SchemaVersion: 1, EventType: delivery.EventType, GeneratedAt: s.now()}
	if delivery.EventType == "test" {
		payload.Test = true
	} else {
		incident, err := s.store.GetAlertIncident(ctx, delivery.IncidentID)
		if err != nil {
			return notificationSendResult{ErrorCode: "incident_unavailable"}
		}
		payload.Incident = &incident
	}
	switch channel.Type {
	case domain.NotificationWebhook:
		var config webhookChannelConfig
		if json.Unmarshal(plaintext, &config) != nil {
			return notificationSendResult{ErrorCode: "config_invalid"}
		}
		return sendWebhookNotification(ctx, config, delivery.ID, payload)
	case domain.NotificationTelegram:
		var config telegramChannelConfig
		if json.Unmarshal(plaintext, &config) != nil {
			return notificationSendResult{ErrorCode: "config_invalid"}
		}
		return sendTelegramNotification(ctx, config, payload)
	case domain.NotificationEmail:
		var config emailChannelConfig
		if json.Unmarshal(plaintext, &config) != nil {
			return notificationSendResult{ErrorCode: "config_invalid"}
		}
		return sendEmailNotification(ctx, config, payload)
	default:
		return notificationSendResult{ErrorCode: "channel_type_invalid"}
	}
}

func normalizeNotificationConfig(channelType string, input map[string]any) ([]byte, string, error) {
	if input == nil {
		return nil, "", errors.New("notification channel config is required")
	}
	encoded, err := json.Marshal(input)
	if err != nil {
		return nil, "", errors.New("notification channel config is invalid")
	}
	switch channelType {
	case domain.NotificationWebhook:
		var config webhookChannelConfig
		if err := decodeStrictJSON(encoded, &config); err != nil {
			return nil, "", errors.New("webhook config is invalid")
		}
		config.URL = strings.TrimSpace(config.URL)
		parsed, err := url.Parse(config.URL)
		if err != nil || parsed.Host == "" || parsed.User != nil || !oneOfString(strings.ToLower(parsed.Scheme), "http", "https") {
			return nil, "", errors.New("webhook URL must be an absolute HTTP or HTTPS URL")
		}
		if strings.EqualFold(parsed.Scheme, "http") && !isNotificationLoopbackHost(parsed.Hostname()) {
			return nil, "", errors.New("webhook HTTP URLs are allowed only for loopback hosts")
		}
		if len(config.Secret) > 500 {
			return nil, "", errors.New("webhook secret is too long")
		}
		normalized, _ := json.Marshal(config)
		return normalized, parsed.Host, nil

	case domain.NotificationTelegram:
		var config telegramChannelConfig
		if err := decodeStrictJSON(encoded, &config); err != nil {
			return nil, "", errors.New("Telegram config is invalid")
		}
		config.BotToken = strings.TrimSpace(config.BotToken)
		config.ChatID = strings.TrimSpace(config.ChatID)
		if config.BotToken == "" || len(config.BotToken) > 300 || config.ChatID == "" || len(config.ChatID) > 100 {
			return nil, "", errors.New("Telegram bot token and chat ID are required")
		}
		normalized, _ := json.Marshal(config)
		return normalized, "chat " + maskTarget(config.ChatID), nil

	case domain.NotificationEmail:
		var config emailChannelConfig
		if err := decodeStrictJSON(encoded, &config); err != nil {
			return nil, "", errors.New("email config is invalid")
		}
		config.SMTPHost = strings.TrimSpace(config.SMTPHost)
		config.Encryption = strings.ToLower(strings.TrimSpace(config.Encryption))
		config.Username = strings.TrimSpace(config.Username)
		config.From = strings.TrimSpace(config.From)
		if config.SMTPHost == "" || config.SMTPPort < 1 || config.SMTPPort > 65535 || !oneOfString(config.Encryption, "tls", "starttls", "none") {
			return nil, "", errors.New("SMTP host, port, and encryption are invalid")
		}
		if _, err := mail.ParseAddress(config.From); err != nil {
			return nil, "", errors.New("email sender address is invalid")
		}
		if len(config.To) == 0 || len(config.To) > 20 {
			return nil, "", errors.New("email recipients must contain between 1 and 20 addresses")
		}
		for index, recipient := range config.To {
			config.To[index] = strings.TrimSpace(recipient)
			if _, err := mail.ParseAddress(config.To[index]); err != nil {
				return nil, "", errors.New("email recipient address is invalid")
			}
		}
		if len(config.Password) > 1000 {
			return nil, "", errors.New("SMTP password is too long")
		}
		normalized, _ := json.Marshal(config)
		return normalized, strings.Join(config.To, ", "), nil
	}
	return nil, "", errors.New("notification channel type is invalid")
}

func isNotificationLoopbackHost(host string) bool {
	host = strings.TrimSuffix(strings.TrimSpace(host), ".")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func sendWebhookNotification(ctx context.Context, config webhookChannelConfig, deliveryID string, payload notificationPayload) notificationSendResult {
	body, err := json.Marshal(payload)
	if err != nil {
		return notificationSendResult{ErrorCode: "payload_invalid"}
	}
	requestCtx, cancel := context.WithTimeout(ctx, notificationRequestTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodPost, config.URL, bytes.NewReader(body))
	if err != nil {
		return notificationSendResult{ErrorCode: "request_invalid"}
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("User-Agent", "RelayCtl-Notifier/1.0")
	request.Header.Set("X-RelayCtl-Webhook-Version", "1")
	request.Header.Set("X-RelayCtl-Delivery", deliveryID)
	request.Header.Set("X-RelayCtl-Timestamp", payload.GeneratedAt.UTC().Format(time.RFC3339Nano))
	if config.Secret != "" {
		mac := hmac.New(sha256.New, []byte(config.Secret))
		_, _ = mac.Write(body)
		request.Header.Set("X-RelayCtl-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	client := &http.Client{Timeout: notificationRequestTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		return notificationSendResult{ErrorCode: "network_error", Retryable: true}
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 32<<10))
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return notificationHTTPFailure(response.StatusCode)
	}
	return notificationSendResult{ResponseStatus: response.StatusCode}
}

func sendTelegramNotification(ctx context.Context, config telegramChannelConfig, payload notificationPayload) notificationSendResult {
	message := notificationText(payload)
	body, _ := json.Marshal(map[string]any{"chat_id": config.ChatID, "text": message, "disable_web_page_preview": true})
	endpoint := "https://api.telegram.org/bot" + url.PathEscape(config.BotToken) + "/sendMessage"
	requestCtx, cancel := context.WithTimeout(ctx, notificationRequestTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return notificationSendResult{ErrorCode: "request_invalid"}
	}
	request.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: notificationRequestTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		return notificationSendResult{ErrorCode: "network_error", Retryable: true}
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 32<<10))
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return notificationHTTPFailure(response.StatusCode)
	}
	return notificationSendResult{ResponseStatus: response.StatusCode}
}

func sendEmailNotification(ctx context.Context, config emailChannelConfig, payload notificationPayload) notificationSendResult {
	if err := ctx.Err(); err != nil {
		return notificationSendResult{ErrorCode: "canceled", Retryable: true}
	}
	address := net.JoinHostPort(config.SMTPHost, strconv.Itoa(config.SMTPPort))
	dialer := &net.Dialer{Timeout: notificationRequestTimeout}
	var connection net.Conn
	var err error
	tlsConfig := &tls.Config{ServerName: config.SMTPHost, MinVersion: tls.VersionTLS12}
	if config.Encryption == "tls" {
		connection, err = tls.DialWithDialer(dialer, "tcp", address, tlsConfig)
	} else {
		connection, err = dialer.DialContext(ctx, "tcp", address)
	}
	if err != nil {
		return notificationSendResult{ErrorCode: "network_error", Retryable: true}
	}
	defer connection.Close()
	_ = connection.SetDeadline(time.Now().Add(notificationRequestTimeout))
	client, err := smtp.NewClient(connection, config.SMTPHost)
	if err != nil {
		return notificationSendResult{ErrorCode: "smtp_handshake_failed", Retryable: true}
	}
	defer client.Close()
	if config.Encryption == "starttls" {
		if err := client.StartTLS(tlsConfig); err != nil {
			return notificationSendResult{ErrorCode: "smtp_tls_failed", Retryable: true}
		}
	}
	if config.Username != "" {
		if err := client.Auth(smtp.PlainAuth("", config.Username, config.Password, config.SMTPHost)); err != nil {
			return notificationSendResult{ErrorCode: "smtp_auth_failed"}
		}
	}
	fromAddress, _ := mail.ParseAddress(config.From)
	if err := client.Mail(fromAddress.Address); err != nil {
		return notificationSendResult{ErrorCode: "smtp_sender_rejected"}
	}
	recipientHeaders := make([]string, 0, len(config.To))
	for _, rawRecipient := range config.To {
		recipient, _ := mail.ParseAddress(rawRecipient)
		if err := client.Rcpt(recipient.Address); err != nil {
			return notificationSendResult{ErrorCode: "smtp_recipient_rejected"}
		}
		recipientHeaders = append(recipientHeaders, recipient.String())
	}
	writer, err := client.Data()
	if err != nil {
		return notificationSendResult{ErrorCode: "smtp_data_failed", Retryable: true}
	}
	subject := "[RelayCtl] 测试通知"
	if payload.Incident != nil {
		subject = "[RelayCtl] " + payload.Incident.Title
	}
	message := "From: " + fromAddress.String() + "\r\n" +
		"To: " + strings.Join(recipientHeaders, ", ") + "\r\n" +
		"Subject: " + sanitizeMailHeader(subject) + "\r\n" +
		"MIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n" + notificationText(payload)
	if _, err := io.WriteString(writer, message); err != nil {
		_ = writer.Close()
		return notificationSendResult{ErrorCode: "smtp_write_failed", Retryable: true}
	}
	if err := writer.Close(); err != nil {
		return notificationSendResult{ErrorCode: "smtp_send_failed", Retryable: true}
	}
	if err := client.Quit(); err != nil {
		return notificationSendResult{ErrorCode: "smtp_quit_failed", Retryable: true}
	}
	return notificationSendResult{}
}

func notificationText(payload notificationPayload) string {
	if payload.Test || payload.Incident == nil {
		return "RelayCtl 测试通知\n通知渠道配置正常。\n时间：" + payload.GeneratedAt.Format(time.RFC3339)
	}
	incident := payload.Incident
	state := "触发"
	if payload.EventType == "resolved" {
		state = "恢复"
	}
	lines := []string{
		"RelayCtl 告警" + state,
		"级别：" + incident.Severity,
		"标题：" + incident.Title,
		"详情：" + incident.Detail,
	}
	if incident.InstanceName != "" {
		lines = append(lines, "实例："+incident.InstanceName)
	}
	lines = append(lines, "时间："+payload.GeneratedAt.Format(time.RFC3339))
	return strings.Join(lines, "\n")
}

func notificationHTTPFailure(status int) notificationSendResult {
	retryable := status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status >= 500
	code := "remote_rejected"
	if status >= 500 {
		code = "remote_unavailable"
	} else if status == http.StatusTooManyRequests {
		code = "rate_limited"
	}
	return notificationSendResult{ResponseStatus: status, ErrorCode: code, Retryable: retryable}
}

func notificationRetryDelay(attempt int) time.Duration {
	switch attempt {
	case 1:
		return 30 * time.Second
	case 2:
		return 2 * time.Minute
	default:
		return 10 * time.Minute
	}
}

func notificationChannelAAD(channel domain.NotificationChannel) []byte {
	return []byte("relayctl:notification-channel:" + channel.ID + ":" + channel.Type + ":v1")
}

func decodeStrictJSON(value []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(value))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	return nil
}

func maskTarget(value string) string {
	if len(value) <= 4 {
		return "••••"
	}
	return "••••" + value[len(value)-4:]
}

func oneOfString(value string, allowed ...string) bool {
	for _, candidate := range allowed {
		if value == candidate {
			return true
		}
	}
	return false
}

func alertStreamLabel(stream string) string {
	switch stream {
	case domain.CollectionStreamHealth:
		return "健康"
	case domain.CollectionStreamResources:
		return "资源"
	case domain.CollectionStreamUsage:
		return "用量"
	default:
		return stream
	}
}

func resourceKindLabel(kind string) string {
	switch kind {
	case "account":
		return "账号"
	case "channel":
		return "渠道"
	case "auth_file":
		return "认证文件"
	default:
		return "资源"
	}
}

func alertMetricLabel(metric string) string {
	switch metric {
	case "requests":
		return "边缘请求数"
	case "attempts":
		return "上游尝试数"
	case "errors":
		return "错误数"
	case "total_tokens":
		return "Token 用量"
	case "cost_usd":
		return "预估成本"
	default:
		return metric
	}
}

func alertWindowLabel(seconds int) string {
	duration := time.Duration(seconds) * time.Second
	if seconds%86_400 == 0 {
		return fmt.Sprintf("%d 天", seconds/86_400)
	}
	if seconds%3600 == 0 {
		return fmt.Sprintf("%d 小时", seconds/3600)
	}
	return duration.String()
}

func formatAlertValue(metric string, value float64) string {
	if metric == "cost_usd" {
		return fmt.Sprintf("$%.2f", value)
	}
	return strconv.FormatFloat(value, 'f', -1, 64)
}

func sanitizeMailHeader(value string) string {
	value = strings.Join(strings.Fields(value), " ")
	runes := []rune(value)
	if len(runes) > 240 {
		value = string(runes[:240])
	}
	return value
}

func sortAlertIncidents(items []domain.AlertIncident) {
	sort.Slice(items, func(i, j int) bool { return items[i].UpdatedAt.After(items[j].UpdatedAt) })
}

package application

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

const (
	upgradeCheckInterval = 12 * time.Hour
	upgradeResponseLimit = 256 * 1024
)

var (
	releaseRepositoryPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}/[A-Za-z0-9_.-]{1,100}$`)
	semanticVersionPattern   = regexp.MustCompile(`^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-([0-9A-Za-z.-]+))?(?:\+[0-9A-Za-z.-]+)?$`)
)

type UpgradeConfig struct {
	Enabled        bool
	CurrentVersion string
	Repository     string
}

type upgradeChecker struct {
	mu         sync.RWMutex
	enabled    bool
	endpoint   string
	etag       string
	client     *http.Client
	status     domain.UpgradeStatus
	checking   bool
	configured bool
}

type githubRelease struct {
	TagName     string    `json:"tag_name"`
	Name        string    `json:"name"`
	HTMLURL     string    `json:"html_url"`
	PublishedAt time.Time `json:"published_at"`
}

func newUpgradeChecker() *upgradeChecker {
	return &upgradeChecker{
		client: &http.Client{
			Timeout: 15 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		status: domain.UpgradeStatus{Status: "disabled", CurrentVersion: "dev", Source: "github_releases"},
	}
}

func (s *Service) ConfigureUpgrade(config UpgradeConfig) error {
	current := strings.TrimSpace(config.CurrentVersion)
	if current == "" {
		current = "dev"
	}
	repository := strings.TrimSpace(config.Repository)
	if repository == "" {
		repository = "Sen62455/relayctl"
	}
	if !releaseRepositoryPattern.MatchString(repository) {
		return errors.New("release repository must use the owner/repository form")
	}
	if current != "dev" && semanticVersionPattern.FindStringSubmatch(current) == nil {
		return errors.New("current version must be semantic versioning or dev")
	}
	checker := s.upgrade
	checker.mu.Lock()
	defer checker.mu.Unlock()
	checker.enabled = config.Enabled && current != "dev"
	checker.endpoint = "https://api.github.com/repos/" + repository + "/releases/latest"
	checker.configured = true
	checker.etag = ""
	checker.status = domain.UpgradeStatus{CurrentVersion: current, Source: "github_releases"}
	if !config.Enabled {
		checker.status.Status = "disabled"
	} else if current == "dev" {
		checker.status.Status = "development"
	} else {
		checker.status.Status = "unchecked"
	}
	return nil
}

func (s *Service) UpgradeStatus() domain.UpgradeStatus {
	checker := s.upgrade
	checker.mu.RLock()
	defer checker.mu.RUnlock()
	return cloneUpgradeStatus(checker.status)
}

func (s *Service) CheckUpgrade(ctx context.Context) (domain.UpgradeStatus, error) {
	checker := s.upgrade
	checker.mu.Lock()
	if !checker.enabled {
		status := cloneUpgradeStatus(checker.status)
		checker.mu.Unlock()
		return status, nil
	}
	if checker.checking {
		status := cloneUpgradeStatus(checker.status)
		checker.mu.Unlock()
		return status, errors.New("upgrade check is already running")
	}
	checker.checking = true
	endpoint, etag, current, client := checker.endpoint, checker.etag, checker.status.CurrentVersion, checker.client
	checker.mu.Unlock()

	status, nextETag, err := fetchUpgradeStatus(ctx, client, endpoint, etag, current, s.now())
	checker.mu.Lock()
	checker.checking = false
	if nextETag != "" {
		checker.etag = nextETag
	}
	if err == nil {
		if status.Status == "not_modified" {
			checked := status.CheckedAt
			status = cloneUpgradeStatus(checker.status)
			status.CheckedAt = checked
			status.ErrorCode = ""
			if status.UpdateAvailable {
				status.Status = "update_available"
			} else {
				status.Status = "current"
			}
		}
		checker.status = status
	} else {
		checker.status.Status = "error"
		checker.status.ErrorCode = upgradeErrorCode(err)
		checked := s.now()
		checker.status.CheckedAt = &checked
	}
	result := cloneUpgradeStatus(checker.status)
	checker.mu.Unlock()
	return result, err
}

func (s *Service) RunUpgradeWorker(ctx context.Context, logger *slog.Logger) error {
	if logger == nil {
		logger = slog.Default()
	}
	if status := s.UpgradeStatus(); status.Status == "disabled" || status.Status == "development" {
		<-ctx.Done()
		return nil
	}
	check := func() {
		checkCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		if _, err := s.CheckUpgrade(checkCtx); err != nil && ctx.Err() == nil {
			logger.WarnContext(ctx, "upgrade metadata check failed", "code", upgradeErrorCode(err))
		}
	}
	check()
	ticker := time.NewTicker(upgradeCheckInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			check()
		}
	}
}

func fetchUpgradeStatus(ctx context.Context, client *http.Client, endpoint, etag, current string, now time.Time) (domain.UpgradeStatus, string, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return domain.UpgradeStatus{}, "", fmt.Errorf("build release request: %w", err)
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("User-Agent", "RelayCtl-Upgrade-Check")
	request.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if etag != "" {
		request.Header.Set("If-None-Match", etag)
	}
	response, err := client.Do(request)
	if err != nil {
		return domain.UpgradeStatus{}, "", fmt.Errorf("fetch release metadata: %w", err)
	}
	defer response.Body.Close()
	checked := now.UTC()
	if response.StatusCode == http.StatusNotModified {
		return domain.UpgradeStatus{Status: "not_modified", CurrentVersion: current, CheckedAt: &checked, Source: "github_releases"}, boundedETag(response.Header.Get("ETag")), nil
	}
	if response.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		return domain.UpgradeStatus{}, "", fmt.Errorf("release service returned HTTP %d", response.StatusCode)
	}
	decoder := json.NewDecoder(io.LimitReader(response.Body, upgradeResponseLimit+1))
	var release githubRelease
	if err := decoder.Decode(&release); err != nil {
		return domain.UpgradeStatus{}, "", fmt.Errorf("decode release metadata: %w", err)
	}
	if decoder.Decode(&struct{}{}) != io.EOF {
		return domain.UpgradeStatus{}, "", errors.New("release metadata exceeds the supported JSON boundary")
	}
	latest := strings.TrimSpace(release.TagName)
	comparison, err := compareSemanticVersions(current, latest)
	if err != nil {
		return domain.UpgradeStatus{}, "", err
	}
	releaseURL, err := validateReleaseURL(release.HTMLURL)
	if err != nil {
		return domain.UpgradeStatus{}, "", err
	}
	name := strings.TrimSpace(release.Name)
	if len(name) > 200 {
		name = name[:200]
	}
	status := domain.UpgradeStatus{
		Status: "current", CurrentVersion: current, LatestVersion: latest,
		UpdateAvailable: comparison < 0, ReleaseName: name, ReleaseURL: releaseURL,
		CheckedAt: &checked, Source: "github_releases",
	}
	if !release.PublishedAt.IsZero() {
		published := release.PublishedAt.UTC()
		status.PublishedAt = &published
	}
	if status.UpdateAvailable {
		status.Status = "update_available"
	}
	return status, boundedETag(response.Header.Get("ETag")), nil
}

func compareSemanticVersions(current, latest string) (int, error) {
	left, err := parseSemanticVersion(current)
	if err != nil {
		return 0, fmt.Errorf("invalid current version: %w", err)
	}
	right, err := parseSemanticVersion(latest)
	if err != nil {
		return 0, fmt.Errorf("invalid release version: %w", err)
	}
	for index := 0; index < 3; index++ {
		if left.numbers[index] < right.numbers[index] {
			return -1, nil
		}
		if left.numbers[index] > right.numbers[index] {
			return 1, nil
		}
	}
	if left.prerelease != "" && right.prerelease == "" {
		return -1, nil
	}
	if left.prerelease == "" && right.prerelease != "" {
		return 1, nil
	}
	return strings.Compare(left.prerelease, right.prerelease), nil
}

type parsedSemanticVersion struct {
	numbers    [3]uint64
	prerelease string
}

func parseSemanticVersion(value string) (parsedSemanticVersion, error) {
	matches := semanticVersionPattern.FindStringSubmatch(strings.TrimSpace(value))
	if matches == nil {
		return parsedSemanticVersion{}, errors.New("not semantic versioning")
	}
	var result parsedSemanticVersion
	for index := 0; index < 3; index++ {
		parsed, err := strconv.ParseUint(matches[index+1], 10, 64)
		if err != nil {
			return parsedSemanticVersion{}, errors.New("version component is too large")
		}
		result.numbers[index] = parsed
	}
	result.prerelease = matches[4]
	return result, nil
}

func validateReleaseURL(value string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(value))
	if err != nil || parsed.Scheme != "https" || !strings.EqualFold(parsed.Hostname(), "github.com") || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", errors.New("release metadata contains an invalid release URL")
	}
	return parsed.String(), nil
}

func upgradeErrorCode(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	var networkError net.Error
	if errors.As(err, &networkError) {
		return "network_error"
	}
	message := err.Error()
	switch {
	case strings.Contains(message, "HTTP 403"), strings.Contains(message, "HTTP 429"):
		return "rate_limited"
	case strings.Contains(message, "HTTP "):
		return "upstream_error"
	case strings.Contains(message, "release version"), strings.Contains(message, "release URL"):
		return "invalid_release"
	default:
		return "invalid_response"
	}
}

func boundedETag(value string) string {
	value = strings.TrimSpace(value)
	if len(value) > 256 {
		return ""
	}
	return value
}

func cloneUpgradeStatus(value domain.UpgradeStatus) domain.UpgradeStatus {
	if value.PublishedAt != nil {
		copy := *value.PublishedAt
		value.PublishedAt = &copy
	}
	if value.CheckedAt != nil {
		copy := *value.CheckedAt
		value.CheckedAt = &copy
	}
	return value
}

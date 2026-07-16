package connectors

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/Sen62455/relayctl/internal/domain"
)

func TestNewAPIChannelRoutingFormUsesSafeFixedFields(t *testing.T) {
	fixture := newAPIRoutingFixture{
		channel: newAPIRoutingChannel(42, 10, -5, "legacy-model,gpt-5,gpt-5", "legacy,default"),
		models:  []string{"gpt-5", "claude"},
		groups:  []string{"premium", "default"},
	}
	server := httptest.NewServer(fixture.handler(t))
	defer server.Close()

	connector := NewAPI{}
	resource := newAPIRoutingResource()
	forms := connector.ResourceForms(ResourceActionContext{}, resource)
	if len(forms) != 1 || forms[0].ID != newAPIChannelRoutingFormID {
		t.Fatalf("unexpected resource forms: %+v", forms)
	}
	form, err := connector.GetResourceForm(
		context.Background(), testTarget(server), newAPIRoutingCredential(), ResourceActionContext{}, resource, newAPIChannelRoutingFormID,
	)
	if err != nil {
		t.Fatal(err)
	}
	if form.ID != newAPIChannelRoutingFormID || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(form.Revision) || len(form.Fields) != 4 {
		t.Fatalf("unexpected routing form: %+v", form)
	}
	if form.Values["weight"] != int64(10) || form.Values["priority"] != int64(-5) ||
		!reflect.DeepEqual(form.Values["models"], []string{"gpt-5", "legacy-model"}) ||
		!reflect.DeepEqual(form.Values["groups"], []string{"default", "legacy"}) {
		t.Fatalf("unexpected canonical form values: %#v", form.Values)
	}
	fields := make(map[string]domain.ManagementFormField, len(form.Fields))
	for _, field := range form.Fields {
		fields[field.ID] = field
	}
	if fields["weight"].Type != "integer" || fields["priority"].Type != "integer" {
		t.Fatalf("routing numeric fields must be integers: weight=%+v priority=%+v", fields["weight"], fields["priority"])
	}
	if fields["weight"].Min == nil || *fields["weight"].Min != 0 || fields["weight"].Max == nil || *fields["weight"].Max != 1_000_000 {
		t.Fatalf("unexpected weight bounds: %+v", fields["weight"])
	}
	if fields["priority"].Min == nil || *fields["priority"].Min != -999 || fields["priority"].Max == nil || *fields["priority"].Max != 1_000_000 {
		t.Fatalf("unexpected priority bounds: %+v", fields["priority"])
	}
	if !fields["models"].Multiple || !fields["groups"].Multiple ||
		!reflect.DeepEqual(optionValues(fields["models"].Options), []string{"claude", "gpt-5", "legacy-model"}) ||
		!reflect.DeepEqual(optionValues(fields["groups"].Options), []string{"default", "legacy", "premium"}) {
		t.Fatalf("unexpected routing options: models=%+v groups=%+v", fields["models"], fields["groups"])
	}
	serialized, err := json.Marshal(form)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"must-not-escape-key", "secret-upstream", "header_override"} {
		if strings.Contains(strings.ToLower(string(serialized)), forbidden) {
			t.Fatalf("form leaked forbidden channel metadata %q: %s", forbidden, serialized)
		}
	}

	deletedAt := resource.LastSeenAt
	resource.DeletedAt = &deletedAt
	if forms := connector.ResourceForms(ResourceActionContext{}, resource); len(forms) != 0 {
		t.Fatalf("deleted resource exposed routing form: %+v", forms)
	}
}

func TestNewAPIChannelRoutingPreviewReportsAbilityImpact(t *testing.T) {
	fixture := newAPIRoutingFixture{
		channel: newAPIRoutingChannel(42, 10, -5, "gpt-4o,gpt-5", "premium,default"),
		models:  []string{"gpt-4o", "gpt-5", "claude"},
		groups:  []string{"premium", "default"},
	}
	server := httptest.NewServer(fixture.handler(t))
	defer server.Close()

	before := newAPIChannelRoutingState{
		ChannelID: 42,
		Weight:    10,
		Priority:  -5,
		Models:    []string{"gpt-4o", "gpt-5"},
		Groups:    []string{"default", "premium"},
	}
	preview, err := (NewAPI{}).PreviewResourceMutation(
		context.Background(), testTarget(server), newAPIRoutingCredential(), ResourceActionContext{}, newAPIRoutingResource(), newAPIChannelRoutingFormID,
		domain.ResourceMutationRequest{
			ExpectedRevision: newAPIChannelRoutingRevision(before),
			Values: map[string]any{
				"weight": 20, "priority": 0,
				"models": []any{"claude", "gpt-5"},
				"groups": []any{"default"},
			},
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if !preview.Changed || !reflect.DeepEqual(preview.ChangedFields, []string{"weight", "priority", "models", "groups"}) {
		t.Fatalf("unexpected changed fields: %+v", preview)
	}
	wantImpact := map[string]any{
		"abilityCombinationsBefore":  int64(4),
		"abilityCombinationsAfter":   int64(2),
		"abilityCombinationsAdded":   int64(1),
		"abilityCombinationsRemoved": int64(3),
	}
	if !reflect.DeepEqual(preview.Impact, wantImpact) {
		t.Fatalf("unexpected ability impact: %#v", preview.Impact)
	}
	if !reflect.DeepEqual(preview.After["models"], []string{"claude", "gpt-5"}) || !reflect.DeepEqual(preview.After["groups"], []string{"default"}) {
		t.Fatalf("preview values were not canonical: %#v", preview.After)
	}
}

func TestNewAPIChannelRoutingExecuteUsesStrictPayloadAndReadBack(t *testing.T) {
	fixture := newAPIRoutingFixture{
		channel:    newAPIRoutingChannel(42, 10, -5, "gpt-4o,gpt-5", "premium,default"),
		models:     []string{"gpt-4o", "gpt-5", "claude"},
		groups:     []string{"premium", "default"},
		putSuccess: true,
		applyPut:   true,
	}
	server := httptest.NewServer(fixture.handler(t))
	defer server.Close()

	before := newAPIChannelRoutingState{
		ChannelID: 42, Weight: 10, Priority: -5,
		Models: []string{"gpt-4o", "gpt-5"}, Groups: []string{"default", "premium"},
	}
	result, err := (NewAPI{}).ExecuteResourceMutation(
		context.Background(), testTarget(server), newAPIRoutingCredential(), ResourceActionContext{}, newAPIRoutingResource(), newAPIChannelRoutingFormID,
		domain.ResourceMutationRequest{
			ExpectedRevision: newAPIChannelRoutingRevision(before),
			Values: map[string]any{
				"weight": float64(25), "priority": float64(7),
				"models": []any{"gpt-5", "claude"},
				"groups": []any{"default"},
			},
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Changed || result.HTTPStatus != http.StatusOK || result.OneTimeSecret != "" {
		t.Fatalf("unexpected mutation result: %+v", result)
	}
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	if fixture.putCount != 1 || fixture.channelReads != 2 {
		t.Fatalf("unexpected request counts: puts=%d channelReads=%d", fixture.putCount, fixture.channelReads)
	}
	wantPayload := map[string]any{
		"id": float64(42), "weight": float64(25), "priority": float64(7),
		"models": "claude,gpt-5", "group": "default",
	}
	if !reflect.DeepEqual(fixture.lastPut, wantPayload) {
		t.Fatalf("PUT payload escaped the fixed allowlist: %#v", fixture.lastPut)
	}
}

func TestNewAPIChannelRoutingExecuteRejectsStaleRevisionBeforeWrite(t *testing.T) {
	fixture := newAPIRoutingFixture{
		channel: newAPIRoutingChannel(42, 10, 0, "gpt-5", "default"),
		models:  []string{"gpt-5"}, groups: []string{"default"},
		putSuccess: true, applyPut: true,
	}
	server := httptest.NewServer(fixture.handler(t))
	defer server.Close()

	_, err := (NewAPI{}).ExecuteResourceMutation(
		context.Background(), testTarget(server), newAPIRoutingCredential(), ResourceActionContext{}, newAPIRoutingResource(), newAPIChannelRoutingFormID,
		domain.ResourceMutationRequest{ExpectedRevision: strings.Repeat("0", 64), Values: newAPIRoutingValues(20, 0, []string{"gpt-5"}, []string{"default"})},
	)
	if !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("expected revision conflict, got %v", err)
	}
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	if fixture.putCount != 0 {
		t.Fatalf("stale revision reached PUT %d times", fixture.putCount)
	}
}

func TestNewAPIChannelRoutingExecuteRejectsFailedWriteAndReadBackMismatch(t *testing.T) {
	tests := []struct {
		name       string
		putSuccess bool
		applyPut   bool
		want       string
		wantReads  int
	}{
		{name: "HTTP 200 success false", putSuccess: false, want: "reported failure", wantReads: 1},
		{name: "read-back mismatch", putSuccess: true, applyPut: false, want: "read-back", wantReads: 2},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fixture := newAPIRoutingFixture{
				channel: newAPIRoutingChannel(42, 10, 0, "gpt-5", "default"),
				models:  []string{"gpt-5"}, groups: []string{"default"},
				putSuccess: test.putSuccess, applyPut: test.applyPut,
			}
			server := httptest.NewServer(fixture.handler(t))
			defer server.Close()
			before := newAPIChannelRoutingState{ChannelID: 42, Weight: 10, Models: []string{"gpt-5"}, Groups: []string{"default"}}

			_, err := (NewAPI{}).ExecuteResourceMutation(
				context.Background(), testTarget(server), newAPIRoutingCredential(), ResourceActionContext{}, newAPIRoutingResource(), newAPIChannelRoutingFormID,
				domain.ResourceMutationRequest{ExpectedRevision: newAPIChannelRoutingRevision(before), Values: newAPIRoutingValues(20, 0, []string{"gpt-5"}, []string{"default"})},
			)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want %q", err, test.want)
			}
			fixture.mu.Lock()
			defer fixture.mu.Unlock()
			if fixture.putCount != 1 || fixture.channelReads != test.wantReads {
				t.Fatalf("unexpected request counts: puts=%d reads=%d", fixture.putCount, fixture.channelReads)
			}
		})
	}
}

func TestNewAPIChannelRoutingValidationIsClosedAndStrict(t *testing.T) {
	longModel := strings.Repeat("模", newAPIMaxRoutingModelRunes+1)
	longGroupA := strings.Repeat("a", 32)
	longGroupB := strings.Repeat("b", 32)
	snapshot := newAPIChannelRoutingSnapshot{
		State:        newAPIChannelRoutingState{ChannelID: 42},
		ModelOptions: []string{"gpt-5", "model-two", longModel},
		GroupOptions: []string{"default", longGroupA, longGroupB},
	}
	tests := []struct {
		name   string
		mutate func(map[string]any)
	}{
		{name: "unknown field", mutate: func(values map[string]any) { values["base_url"] = "https://forbidden.invalid" }},
		{name: "missing field", mutate: func(values map[string]any) { delete(values, "priority") }},
		{name: "negative weight", mutate: func(values map[string]any) { values["weight"] = -1 }},
		{name: "fractional weight", mutate: func(values map[string]any) { values["weight"] = 1.5 }},
		{name: "priority below minimum", mutate: func(values map[string]any) { values["priority"] = -1000 }},
		{name: "CSV scalar", mutate: func(values map[string]any) { values["models"] = "gpt-5,model-two" }},
		{name: "model comma", mutate: func(values map[string]any) { values["models"] = []string{"bad,model"} }},
		{name: "model control", mutate: func(values map[string]any) { values["models"] = []string{"bad\nmodel"} }},
		{name: "model too long", mutate: func(values map[string]any) { values["models"] = []string{longModel} }},
		{name: "duplicate model", mutate: func(values map[string]any) { values["models"] = []string{"gpt-5", "gpt-5"} }},
		{name: "unavailable model", mutate: func(values map[string]any) { values["models"] = []string{"unknown"} }},
		{name: "group CSV too long", mutate: func(values map[string]any) { values["groups"] = []string{longGroupA, longGroupB} }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			values := newAPIRoutingValues(1, 0, []string{"gpt-5"}, []string{"default"})
			test.mutate(values)
			if _, err := newAPIChannelRoutingRequest(snapshot, values); err == nil {
				t.Fatal("expected strict routing validation error")
			}
		})
	}
	if _, err := newAPINormalizeRoutingItems([]string{longGroupA, longGroupB}, "group", false, false); err != nil {
		t.Fatalf("the complete group option catalog was incorrectly limited to one channel CSV: %v", err)
	}
}

func TestNewAPIChannelRoutingRejectsMalformedUpstreamCSV(t *testing.T) {
	tests := []struct {
		name  string
		value string
		kind  string
	}{
		{name: "empty CSV member", value: "gpt-5,,gpt-4o", kind: "model"},
		{name: "control-only CSV", value: "\n", kind: "model"},
		{name: "control character", value: "gpt-5,broken\nmodel", kind: "model"},
		{name: "model rune limit", value: strings.Repeat("模", newAPIMaxRoutingModelRunes+1), kind: "model"},
		{name: "group byte limit", value: strings.Repeat("a", 32) + "," + strings.Repeat("b", 32), kind: "group"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := newAPIParseRoutingCSV(test.value, test.kind); err == nil {
				t.Fatal("expected malformed upstream CSV error")
			}
		})
	}
}

func TestNewAPIChannelRoutingRevisionCanonicalizesSetOrder(t *testing.T) {
	left := newAPIChannelRoutingState{
		ChannelID: 42, Weight: 10, Priority: -5,
		Models: []string{"gpt-5", "claude"}, Groups: []string{"premium", "default"},
	}
	right := newAPIChannelRoutingState{
		ChannelID: 42, Weight: 10, Priority: -5,
		Models: []string{"claude", "gpt-5"}, Groups: []string{"default", "premium"},
	}
	if newAPIChannelRoutingRevision(left) != newAPIChannelRoutingRevision(right) {
		t.Fatal("canonical routing revision depended on model or group order")
	}
	right.Weight++
	if newAPIChannelRoutingRevision(left) == newAPIChannelRoutingRevision(right) {
		t.Fatal("routing revision ignored a safe field change")
	}
}

func TestNewAPIChannelRoutingArbitraryFormDoesNotReachUpstream(t *testing.T) {
	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { requests++ }))
	defer server.Close()
	_, err := (NewAPI{}).GetResourceForm(
		context.Background(), testTarget(server), newAPIRoutingCredential(), ResourceActionContext{}, newAPIRoutingResource(), "channel-delete",
	)
	if err == nil || requests != 0 {
		t.Fatalf("arbitrary form reached upstream: requests=%d err=%v", requests, err)
	}
}

type newAPIRoutingFixture struct {
	mu           sync.Mutex
	channel      newAPIChannel
	models       []string
	groups       []string
	putSuccess   bool
	applyPut     bool
	putCount     int
	channelReads int
	lastPut      map[string]any
}

func (fixture *newAPIRoutingFixture) handler(t *testing.T) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer admin-token" || r.Header.Get("New-Api-User") != "1" {
			t.Fatal("missing NewAPI management headers")
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/channel/42":
			fixture.mu.Lock()
			fixture.channelReads++
			channel := fixture.channel
			fixture.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"id": channel.ID, "weight": channel.Weight, "priority": channel.Priority,
					"models": channel.Models, "group": channel.Group,
					"key": "must-not-escape-key", "base_url": "https://secret-upstream.invalid",
					"header_override": map[string]any{"Authorization": "must-not-escape-key"},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/group/":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": fixture.groups})
		case r.Method == http.MethodGet && r.URL.Path == "/api/channel/models_enabled":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": fixture.models})
		case r.Method == http.MethodPut && r.URL.Path == "/api/channel/":
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Fatal(err)
			}
			var raw map[string]json.RawMessage
			if err := json.Unmarshal(body, &raw); err != nil {
				t.Fatalf("decode PUT body: %v", err)
			}
			for _, key := range []string{"id", "weight", "priority", "models", "group"} {
				if _, exists := raw[key]; !exists {
					t.Fatalf("PUT omitted required allowlisted key %q: %s", key, body)
				}
			}
			if len(raw) != 5 {
				t.Fatalf("PUT included non-allowlisted fields: %s", body)
			}
			var decoded map[string]any
			if err := json.Unmarshal(body, &decoded); err != nil {
				t.Fatal(err)
			}
			fixture.mu.Lock()
			fixture.putCount++
			fixture.lastPut = decoded
			if fixture.putSuccess && fixture.applyPut {
				weight := uint64(decoded["weight"].(float64))
				priority := int64(decoded["priority"].(float64))
				fixture.channel.Weight = &weight
				fixture.channel.Priority = &priority
				fixture.channel.Models = decoded["models"].(string)
				fixture.channel.Group = decoded["group"].(string)
			}
			putSuccess := fixture.putSuccess
			fixture.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"success": putSuccess, "message": "write rejected"})
		default:
			t.Fatalf("unexpected NewAPI routing request %s %s", r.Method, r.URL.Path)
		}
	}
}

func newAPIRoutingChannel(id, weight uint64, priority int64, models, groups string) newAPIChannel {
	return newAPIChannel{ID: int64(id), Weight: &weight, Priority: &priority, Models: models, Group: groups}
}

func newAPIRoutingResource() domain.ExternalResource {
	return domain.ExternalResource{Kind: "channel", ExternalID: "42", Attributes: map[string]any{}}
}

func newAPIRoutingCredential() Credential {
	return Credential{"access_token": "admin-token", "user_id": "1"}
}

func newAPIRoutingValues(weight, priority int64, models, groups []string) map[string]any {
	return map[string]any{
		"weight": weight, "priority": priority,
		"models": append([]string(nil), models...), "groups": append([]string(nil), groups...),
	}
}

func optionValues(options []domain.ManagementFormOption) []string {
	values := make([]string, 0, len(options))
	for _, option := range options {
		values = append(values, option.Value)
	}
	return values
}

package provider

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-provider-awsex/internal/provider/bedrockagentcore"
)

// mockBedrockAgentCore is an in-process Bedrock AgentCore control plane that serves
// GetHarness and UpdateHarness for the harnesses added with addHarness.
//
// Like the real API, an update leaves the harness UPDATING for one poll, keeps the
// hooks when the request has no hooks member, and fills in Lambda target defaults.
type mockBedrockAgentCore struct {
	t *testing.T

	mu        sync.Mutex
	harnesses map[string]*mockHarness
	// updates holds the top-level members of every UpdateHarness body, in order.
	updates [][]string
}

type mockHarness struct {
	hooks    []any
	updating int
}

func testAccMockBedrockAgentCore(t *testing.T) *mockBedrockAgentCore {
	m := &mockBedrockAgentCore{t: t, harnesses: map[string]*mockHarness{}}
	srv := httptest.NewServer(http.HandlerFunc(m.serve))
	t.Cleanup(srv.Close)

	interval := bedrockagentcore.PollInterval
	bedrockagentcore.PollInterval = 10 * time.Millisecond
	t.Cleanup(func() { bedrockagentcore.PollInterval = interval })

	testAccMockAws(t)
	t.Setenv("AWS_ENDPOINT_URL_BEDROCK_AGENTCORE_CONTROL", srv.URL)
	return m
}

func (m *mockBedrockAgentCore) addHarness(id string, hooks ...any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if hooks == nil {
		hooks = []any{}
	}
	m.harnesses[id] = &mockHarness{hooks: hooks}
}

func (m *mockBedrockAgentCore) removeHarness(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.harnesses, id)
}

func (m *mockBedrockAgentCore) setHooks(id string, hooks ...any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.harnesses[id].hooks = hooks
}

// hooks returns the hooks of the harness as JSON.
func (m *mockBedrockAgentCore) hooks(id string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	raw, _ := json.Marshal(m.harnesses[id].hooks)
	return string(raw)
}

func (m *mockBedrockAgentCore) lastUpdate() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.updates) == 0 {
		return nil
	}
	return m.updates[len(m.updates)-1]
}

func (m *mockBedrockAgentCore) serve(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) != 2 || parts[0] != "harnesses" {
		m.t.Errorf("mock bedrock agentcore: unexpected request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	id := parts[1]
	harness, ok := m.harnesses[id]
	if !ok {
		w.Header().Set("X-Amzn-Errortype", "ResourceNotFoundException")
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprintf(w, `{"message":"harness %s not found"}`, id)
		return
	}

	switch r.Method {
	case http.MethodGet:
		status := "READY"
		if harness.updating > 0 {
			harness.updating--
			status = "UPDATING"
		}
		m.writeHarness(w, id, status, harness)
	case http.MethodPatch:
		if harness.updating > 0 {
			w.Header().Set("X-Amzn-Errortype", "ConflictException")
			w.WriteHeader(http.StatusConflict)
			fmt.Fprint(w, `{"message":"harness is updating"}`)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		body := map[string]any{}
		if err := json.Unmarshal(raw, &body); err != nil {
			m.t.Errorf("mock bedrock agentcore: invalid update body %q: %s", raw, err)
		}
		members := make([]string, 0, len(body))
		for k := range body {
			members = append(members, k)
		}
		sort.Strings(members)
		m.updates = append(m.updates, members)

		if hooks, ok := body["hooks"].([]any); ok {
			for _, hook := range hooks {
				mockDefaultLambdaTarget(hook)
			}
			harness.hooks = hooks
		}
		harness.updating = 1
		m.writeHarness(w, id, "UPDATING", harness)
	default:
		m.t.Errorf("mock bedrock agentcore: unexpected request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusBadRequest)
	}
}

func (m *mockBedrockAgentCore) writeHarness(w http.ResponseWriter, id, status string, harness *mockHarness) {
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"harness": map[string]any{
			"harnessId":   id,
			"harnessName": "mock",
			"arn":         "arn:aws:bedrock-agentcore:us-east-1:123456789012:harness/" + id,
			"status":      status,
			"hooks":       harness.hooks,
		},
	})
}

// mockDefaultLambdaTarget fills in the Lambda target defaults of a hook, as the API does.
func mockDefaultLambdaTarget(hook any) {
	kinds, _ := hook.(map[string]any)
	for _, cfg := range kinds {
		cfgMap, _ := cfg.(map[string]any)
		target, _ := cfgMap["target"].(map[string]any)
		lambda, ok := target["lambda"].(map[string]any)
		if !ok {
			continue
		}
		if _, ok := lambda["timeoutSeconds"]; !ok {
			lambda["timeoutSeconds"] = 60
		}
		if _, ok := lambda["failureMode"]; !ok {
			lambda["failureMode"] = "deny"
		}
	}
}

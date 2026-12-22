//go:build load

package load

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	openccconfig "github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/store"
)

type config struct {
	baseURL     string
	username    string
	password    string
	domain      string
	node        string
	driver      string
	dsn         string
	count       int
	concurrency int
	rate        int
	timeout     time.Duration
}

func loadConfig(t *testing.T) config {
	t.Helper()
	cfg := config{
		baseURL:     strings.TrimRight(envOr("OPENCC_LOADTEST_URL", "http://127.0.0.1:32180"), "/"),
		username:    strings.TrimSpace(os.Getenv("OPENCC_LOADTEST_USERNAME")),
		password:    os.Getenv("OPENCC_LOADTEST_PASSWORD"),
		domain:      envOr("OPENCC_LOADTEST_DOMAIN", "ssa.dialme.cn"),
		node:        envOr("OPENCC_LOADTEST_NODE", "fs1"),
		driver:      envOr("OPENCC_LOADTEST_DRIVER", "mysql"),
		dsn:         os.Getenv("OPENCC_LOADTEST_DSN"),
		count:       envInt("OPENCC_LOADTEST_COUNT", 50),
		concurrency: envInt("OPENCC_LOADTEST_CONCURRENCY", 20),
		rate:        envInt("OPENCC_LOADTEST_RATE", 10),
		timeout:     10 * time.Second,
	}
	if cfg.username == "" || cfg.password == "" {
		t.Skip("OPENCC_LOADTEST_USERNAME and OPENCC_LOADTEST_PASSWORD are not set")
	}
	if cfg.count <= 0 {
		cfg.count = 50
	}
	if cfg.concurrency <= 0 {
		cfg.concurrency = 20
	}
	return cfg
}

func envOr(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func envInt(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return value
}

type apiClient struct {
	baseURL  string
	username string
	password string
	client   *http.Client

	mu           sync.Mutex
	accessToken  string
	refreshToken string
}

func newAPIClient(cfg config) *apiClient {
	return &apiClient{
		baseURL:  cfg.baseURL,
		username: cfg.username,
		password: cfg.password,
		client:   &http.Client{Timeout: cfg.timeout},
	}
}

type loginResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
}

type apiEnvelope struct {
	Code      string          `json:"code"`
	Message   string          `json:"message"`
	Data      json.RawMessage `json:"data"`
	RequestID string          `json:"request_id"`
}

func decodeEnvelopeData(data []byte, out any) error {
	var env apiEnvelope
	if err := json.Unmarshal(data, &env); err != nil {
		return err
	}
	if env.Code != "OK" {
		return fmt.Errorf("API error %s: %s", env.Code, env.Message)
	}
	if out == nil {
		return nil
	}
	if len(env.Data) == 0 || string(env.Data) == "null" {
		return nil
	}
	return json.Unmarshal(env.Data, out)
}

func (c *apiClient) login(ctx context.Context) error {
	status, data, err := c.rawDo(ctx, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": c.username,
		"password": c.password,
	}, "")
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("login: HTTP %d %s", status, truncate(data))
	}
	var response loginResponse
	if err := decodeEnvelopeData(data, &response); err != nil {
		return fmt.Errorf("decode login: %w", err)
	}
	if response.AccessToken == "" {
		return fmt.Errorf("login response has no access token")
	}
	c.accessToken = response.AccessToken
	c.refreshToken = response.RefreshToken
	return nil
}

func (c *apiClient) ensureToken(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.accessToken == "" {
		if err := c.login(ctx); err != nil {
			return "", err
		}
	}
	return c.accessToken, nil
}

func (c *apiClient) refreshTokenValue(ctx context.Context, used string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.accessToken != "" && c.accessToken != used {
		return nil
	}
	if c.refreshToken == "" {
		return c.login(ctx)
	}
	status, data, err := c.rawDo(ctx, http.MethodPost, "/api/v1/auth/refresh", map[string]string{
		"refresh_token": c.refreshToken,
	}, "")
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		// Refresh token may have been revoked; fall back to a clean login.
		c.accessToken = ""
		c.refreshToken = ""
		return c.login(ctx)
	}
	var response loginResponse
	if err := decodeEnvelopeData(data, &response); err != nil {
		return fmt.Errorf("decode refresh: %w", err)
	}
	c.accessToken = response.AccessToken
	c.refreshToken = response.RefreshToken
	return nil
}

func (c *apiClient) do(ctx context.Context, method, path string, body any) (int, []byte, error) {
	token, err := c.ensureToken(ctx)
	if err != nil {
		return 0, nil, err
	}
	status, data, err := c.rawDo(ctx, method, path, body, token)
	if err != nil {
		return status, data, err
	}
	if status != http.StatusUnauthorized {
		return status, data, nil
	}
	if err := c.refreshTokenValue(ctx, token); err != nil {
		return status, data, err
	}
	token, err = c.ensureToken(ctx)
	if err != nil {
		return 0, nil, err
	}
	return c.rawDo(ctx, method, path, body, token)
}

func (c *apiClient) rawDo(ctx context.Context, method, path string, body any, token string) (int, []byte, error) {
	var reader io.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		reader = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return 0, nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if readErr != nil {
		return resp.StatusCode, nil, readErr
	}
	return resp.StatusCode, data, nil
}

func (c *apiClient) getJSON(ctx context.Context, path string, out any) (int, error) {
	status, data, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return 0, err
	}
	if out != nil && len(data) > 0 {
		if err := decodeEnvelopeData(data, out); err != nil {
			return status, fmt.Errorf("decode %s: %w: %s", path, err, truncate(data))
		}
	}
	return status, nil
}

func (c *apiClient) postJSON(ctx context.Context, path string, body, out any) (int, error) {
	status, data, err := c.do(ctx, http.MethodPost, path, body)
	if err != nil {
		return 0, err
	}
	if out != nil && len(data) > 0 {
		if err := decodeEnvelopeData(data, out); err != nil {
			return status, fmt.Errorf("decode %s: %w: %s", path, err, truncate(data))
		}
	}
	return status, nil
}

func truncate(data []byte) string {
	const limit = 300
	if len(data) <= limit {
		return string(data)
	}
	return string(data[:limit]) + "..."
}

type systemStatus struct {
	ActiveCalls int `json:"active_call_count"`
}

func (c *apiClient) status(ctx context.Context) (systemStatus, error) {
	var out systemStatus
	status, err := c.getJSON(ctx, "/api/v1/system/status", &out)
	if err != nil {
		return out, err
	}
	if status != http.StatusOK {
		return out, fmt.Errorf("system status: HTTP %d", status)
	}
	return out, nil
}

type eslAPIResponse struct {
	Node   string `json:"node"`
	Output string `json:"output"`
}

func (c *apiClient) eslCommand(ctx context.Context, node, command string) (string, int, error) {
	var out eslAPIResponse
	status, err := c.postJSON(ctx, "/api/v1/system/esl/api", map[string]string{
		"node":    node,
		"command": command,
	}, &out)
	return out.Output, status, err
}

var channelCountPattern = regexp.MustCompile(`(?m)^\s*(\d+)\s+total\.?\s*$`)

func (c *apiClient) channelCount(ctx context.Context, node string) (int, bool, error) {
	output, status, err := c.eslCommand(ctx, node, "show channels count")
	if err != nil {
		return 0, false, err
	}
	if status == http.StatusNotFound {
		return 0, false, nil
	}
	if status != http.StatusOK {
		return 0, false, fmt.Errorf("esl api: HTTP %d", status)
	}
	match := channelCountPattern.FindStringSubmatch(output)
	if len(match) != 2 {
		return 0, false, fmt.Errorf("unexpected show channels count output: %q", strings.TrimSpace(output))
	}
	count, err := strconv.Atoi(match[1])
	if err != nil {
		return 0, false, err
	}
	return count, true, nil
}

func (c *apiClient) waitActiveCallsZero(ctx context.Context, t *testing.T, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		status, err := c.status(ctx)
		if err == nil && status.ActiveCalls == 0 {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	status, err := c.status(ctx)
	t.Fatalf("active calls did not return to zero: status=%+v err=%v", status, err)
}

func (c *apiClient) waitChannelsZero(ctx context.Context, t *testing.T, node string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		count, supported, err := c.channelCount(ctx, node)
		if err != nil {
			t.Fatalf("query channels: %v", err)
		}
		if !supported {
			t.Log("debug ESL API is disabled; skipping channel count assertion")
			return
		}
		if count == 0 {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	count, supported, err := c.channelCount(ctx, node)
	if err != nil {
		t.Fatalf("query channels: %v", err)
	}
	if supported {
		t.Fatalf("channels after load = %d, want 0", count)
	}
}

type flowNext struct {
	Result string `json:"result"`
	Target string `json:"next"`
}

type flowNode struct {
	ID      string         `json:"id"`
	Title   string         `json:"title,omitempty"`
	Runable string         `json:"runnable"`
	Args    map[string]any `json:"arguments,omitempty"`
	Nexts   []flowNext     `json:"transitions,omitempty"`
}

type flowDefinition struct {
	FlowID string     `json:"flow_id"`
	Name   string     `json:"name"`
	Start  string     `json:"start"`
	Nodes  []flowNode `json:"nodes"`
}

// ensureFlow makes sure the domain runs exactly this definition. A stored
// flow is reused only when it already matches: one that differs, or one the
// engine no longer accepts, gets a new version instead of being run as it is.
func (c *apiClient) ensureFlow(ctx context.Context, domain, flowID, name string, nodes []flowNode) error {
	status, data, err := c.do(ctx, http.MethodGet, "/api/v1/flows/"+flowID, nil)
	if err != nil {
		return err
	}
	if status == http.StatusOK && isDefinition(data, nodes) {
		return nil
	}
	if status != http.StatusOK && status != http.StatusNotFound {
		return fmt.Errorf("get flow %s: HTTP %d %s", flowID, status, truncate(data))
	}

	// The first node is where the flow starts.
	body := flowDefinition{FlowID: flowID, Name: name, Start: nodes[0].ID, Nodes: nodes}
	status, data, err = c.do(ctx, http.MethodPost, "/api/v1/flows", body)
	if err != nil {
		return err
	}
	if status == http.StatusCreated {
		return nil
	}
	if status != http.StatusConflict {
		return fmt.Errorf("create flow %s: HTTP %d %s", flowID, status, truncate(data))
	}
	status, data, err = c.do(ctx, http.MethodPost, "/api/v1/flows/"+flowID+"/versions", body)
	if err != nil {
		return err
	}
	if status != http.StatusCreated {
		return fmt.Errorf("create flow version %s: HTTP %d %s", flowID, status, truncate(data))
	}
	return nil
}

// isDefinition reports whether the stored flow already is this definition.
func isDefinition(stored []byte, nodes []flowNode) bool {
	var flow struct {
		Definition flowDefinition `json:"definition"`
	}
	if err := decodeEnvelopeData(stored, &flow); err != nil {
		return false
	}
	// Arguments come back as generic JSON; comparing the encoded forms keeps
	// a number written as 5 equal to the 5 that was sent.
	want, err := json.Marshal(flowDefinition{Start: nodes[0].ID, Nodes: nodes})
	if err != nil {
		return false
	}
	have, err := json.Marshal(flowDefinition{Start: flow.Definition.Start, Nodes: flow.Definition.Nodes})
	if err != nil {
		return false
	}
	return bytes.Equal(want, have)
}

type inboundRoute struct {
	Destination string `json:"destination"`
	FlowID      string `json:"flow_id"`
	FlowVersion int    `json:"flow_version"`
	Enabled     bool   `json:"enabled"`
	Revision    uint64 `json:"revision,omitempty"`
}

func (c *apiClient) getRoute(ctx context.Context, domain, destination string) (*inboundRoute, error) {
	var route inboundRoute
	status, err := c.getJSON(ctx, "/api/v1/inbound-routes/"+destination, &route)
	if err != nil {
		return nil, err
	}
	switch status {
	case http.StatusOK:
		return &route, nil
	case http.StatusNotFound:
		return nil, nil
	default:
		return nil, fmt.Errorf("get route %s: HTTP %d", destination, status)
	}
}

func (c *apiClient) setRoute(ctx context.Context, domain, destination, flowID string) error {
	return c.setRouteVersion(ctx, domain, inboundRoute{
		Destination: destination,
		FlowID:      flowID,
		FlowVersion: 0,
		Enabled:     true,
	})
}

func (c *apiClient) setRouteVersion(ctx context.Context, domain string, route inboundRoute) error {
	if route.Destination == "" {
		return fmt.Errorf("route destination is required")
	}
	if route.Revision == 0 {
		if existing, err := c.getRoute(ctx, domain, route.Destination); err == nil && existing != nil {
			route.Revision = existing.Revision
		}
	}
	status, data, err := c.do(ctx, http.MethodPut, "/api/v1/inbound-routes/"+route.Destination, route)
	if err != nil {
		return err
	}
	if status == http.StatusOK {
		return nil
	}
	if status != http.StatusNotFound {
		return fmt.Errorf("update route %s: HTTP %d %s", route.Destination, status, truncate(data))
	}
	status, data, err = c.do(ctx, http.MethodPost, "/api/v1/inbound-routes", route)
	if err != nil {
		return err
	}
	if status != http.StatusCreated {
		return fmt.Errorf("create route %s: HTTP %d %s", route.Destination, status, truncate(data))
	}
	return nil
}

func (c *apiClient) deleteRoute(ctx context.Context, domain, destination string) error {
	status, data, err := c.do(ctx, http.MethodDelete, "/api/v1/inbound-routes/"+destination, nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK && status != http.StatusNotFound {
		return fmt.Errorf("delete route %s: HTTP %d %s", destination, status, truncate(data))
	}
	return nil
}

type queueMemberBody struct {
	UserID  uint64 `json:"user_id"`
	Penalty int    `json:"penalty"`
	Enabled bool   `json:"enabled"`
}

type queueBody struct {
	Revision                  uint64            `json:"revision,omitempty"`
	Name                      string            `json:"name"`
	Strategy                  string            `json:"strategy"`
	MaxWaitSeconds            int               `json:"max_wait_seconds"`
	RingTimeoutSeconds        int               `json:"ring_timeout_seconds"`
	RetryDelaySeconds         int               `json:"retry_delay_seconds"`
	WrapUpSeconds             int               `json:"wrap_up_seconds"`
	MaxWaitingCalls           int               `json:"max_waiting_calls"`
	ServiceLevelTargetSeconds int               `json:"service_level_target_seconds"`
	MOH                       string            `json:"moh"`
	AnnounceIntervalSeconds   int               `json:"announce_interval_seconds"`
	Enabled                   bool              `json:"enabled"`
	Members                   []queueMemberBody `json:"members"`
}

type loadUser struct {
	ID                  uint64 `json:"id"`
	Username            string `json:"username"`
	Role                string `json:"role"`
	PrimaryDeviceNumber string `json:"primary_device_number"`
	ACDEnabled          bool   `json:"acd_enabled"`
}

func (c *apiClient) listUsers(ctx context.Context) ([]loadUser, error) {
	var all []loadUser
	for offset := 0; ; offset += 200 {
		var body struct {
			Items []loadUser `json:"items"`
			Total int64      `json:"total"`
		}
		path := fmt.Sprintf("/api/v1/users?limit=200&offset=%d", offset)
		status, err := c.getJSON(ctx, path, &body)
		if err != nil {
			return nil, err
		}
		if status != http.StatusOK {
			return nil, fmt.Errorf("list users: HTTP %d", status)
		}
		all = append(all, body.Items...)
		if len(body.Items) == 0 || int64(len(all)) >= body.Total {
			break
		}
	}
	return all, nil
}

func (c *apiClient) ensureAgentUser(ctx context.Context, domain, deviceNumber string) (uint64, error) {
	users, err := c.listUsers(ctx)
	if err != nil {
		return 0, err
	}
	for _, user := range users {
		if user.PrimaryDeviceNumber == deviceNumber && user.Role == "agent" && user.ACDEnabled {
			return user.ID, nil
		}
	}
	username := "load-" + strings.NewReplacer(".", "-", "@", "-", ":", "-").Replace(domain) + "-" + deviceNumber
	body := map[string]any{
		"username":              username,
		"password":              "Pwd#" + deviceNumber,
		"display_name":          "load " + deviceNumber,
		"role":                  "agent",
		"primary_device_number": deviceNumber,
		"acd_enabled":           true,
		"enabled":               true,
	}
	status, data, err := c.do(ctx, http.MethodPost, "/api/v1/users", body)
	if err != nil {
		return 0, err
	}
	switch status {
	case http.StatusCreated:
		var user loadUser
		if err := decodeEnvelopeData(data, &user); err != nil {
			return 0, fmt.Errorf("decode created user: %w", err)
		}
		return user.ID, nil
	case http.StatusConflict:
		users, err := c.listUsers(ctx)
		if err != nil {
			return 0, err
		}
		for _, user := range users {
			if user.PrimaryDeviceNumber == deviceNumber && user.Role == "agent" {
				return user.ID, nil
			}
		}
		return 0, fmt.Errorf("agent user for %s exists but was not found", deviceNumber)
	default:
		return 0, fmt.Errorf("create agent user %s: HTTP %d %s", deviceNumber, status, truncate(data))
	}
}

func (c *apiClient) ensureQueue(ctx context.Context, domain, name string, members []string) error {
	body := queueBody{
		Name:                      name,
		Strategy:                  "longest_idle_agent",
		MaxWaitSeconds:            15,
		RingTimeoutSeconds:        10,
		RetryDelaySeconds:         2,
		MaxWaitingCalls:           0,
		ServiceLevelTargetSeconds: 20,
		MOH:                       "local_stream://default",
		AnnounceIntervalSeconds:   0,
		Enabled:                   true,
	}
	for _, extension := range members {
		userID, err := c.ensureAgentUser(ctx, domain, extension)
		if err != nil {
			return err
		}
		body.Members = append(body.Members, queueMemberBody{UserID: userID, Penalty: 0, Enabled: true})
	}
	status, data, err := c.do(ctx, http.MethodPost, "/api/v1/queues", body)
	if err != nil {
		return err
	}
	if status == http.StatusCreated {
		return nil
	}
	if status != http.StatusConflict {
		return fmt.Errorf("create queue %s: HTTP %d %s", name, status, truncate(data))
	}
	var existing queueBody
	if status, err = c.getJSON(ctx, "/api/v1/queues/"+name, &existing); err != nil {
		return err
	} else if status != http.StatusOK {
		return fmt.Errorf("get queue %s: HTTP %d", name, status)
	}
	body.Revision = existing.Revision
	status, data, err = c.do(ctx, http.MethodPut, "/api/v1/queues/"+name, body)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("update queue %s: HTTP %d %s", name, status, truncate(data))
	}
	return nil
}

func (c *apiClient) deleteQueue(ctx context.Context, domain, name string) error {
	status, data, err := c.do(ctx, http.MethodDelete, "/api/v1/queues/"+name, nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK && status != http.StatusNotFound {
		return fmt.Errorf("delete queue %s: HTTP %d %s", name, status, truncate(data))
	}
	return nil
}

var errAgentNotRegistered = errors.New("agent device is not registered")

func (c *apiClient) agentLogin(ctx context.Context, domain, extension string) error {
	userID, err := c.ensureAgentUser(ctx, domain, extension)
	if err != nil {
		return err
	}
	status, data, err := c.do(ctx, http.MethodPost, "/api/v1/users/"+strconv.FormatUint(userID, 10)+"/agent/login", map[string]string{"device_number": extension})
	if err != nil {
		return err
	}
	if status == http.StatusConflict && strings.Contains(string(data), "AGENT_NOT_REGISTERED") {
		return errAgentNotRegistered
	}
	if status != http.StatusOK {
		return fmt.Errorf("agent login %s: HTTP %d %s", extension, status, truncate(data))
	}
	return nil
}

func (c *apiClient) agentLogout(ctx context.Context, domain, extension string) error {
	users, err := c.listUsers(ctx)
	if err != nil {
		return err
	}
	var userID uint64
	for _, user := range users {
		if user.PrimaryDeviceNumber == extension && user.Role == "agent" {
			userID = user.ID
			break
		}
	}
	if userID == 0 {
		return nil
	}
	status, data, err := c.do(ctx, http.MethodPost, "/api/v1/users/"+strconv.FormatUint(userID, 10)+"/agent/logout", nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK && status != http.StatusConflict {
		return fmt.Errorf("agent logout %s: HTTP %d %s", extension, status, truncate(data))
	}
	return nil
}

func (c *apiClient) hangupAll(ctx context.Context, node string) error {
	_, status, err := c.eslCommand(ctx, node, "hupall NORMAL_CLEARING")
	if err != nil {
		return err
	}
	if status != http.StatusOK && status != http.StatusNotFound {
		return fmt.Errorf("hupall: HTTP %d", status)
	}
	return nil
}

type originateBody struct {
	Node           string            `json:"node"`
	Endpoint       string            `json:"endpoint"`
	CallerIDNumber string            `json:"caller_id_number"`
	TimeoutSeconds int               `json:"timeout_seconds"`
	Vars           map[string]string `json:"vars,omitempty"`
}

func (c *apiClient) originate(ctx context.Context, domain, node, caller string) (int, time.Duration, error) {
	start := time.Now()
	status, data, err := c.do(ctx, http.MethodPost, "/api/v1/calls", originateBody{
		Node:           node,
		Endpoint:       "loopback/9999",
		CallerIDNumber: caller,
		TimeoutSeconds: 30,
		Vars:           map[string]string{"cc_loadtest": caller},
	})
	if err != nil {
		return 0, time.Since(start), err
	}
	if status != http.StatusAccepted {
		return status, time.Since(start), fmt.Errorf("originate: HTTP %d %s", status, truncate(data))
	}
	return status, time.Since(start), nil
}

type queueState struct {
	WaitingCalls   int `json:"waiting_calls"`
	AssignedAgents int `json:"assigned_agents"`
	Agents         struct {
		Total     int `json:"total"`
		Available int `json:"available"`
		Paused    int `json:"paused"`
		WrapUp    int `json:"wrap_up"`
		Busy      int `json:"busy"`
		LoggedOut int `json:"logged_out"`
	} `json:"agents"`
	Stats struct {
		Enqueued  uint64 `json:"enqueued"`
		Answered  uint64 `json:"answered"`
		Abandoned uint64 `json:"abandoned"`
		Timeout   uint64 `json:"timeout"`
		Overflow  uint64 `json:"overflow"`
	} `json:"stats"`
}

func (c *apiClient) queueState(ctx context.Context, domain, name string) (queueState, error) {
	var state queueState
	status, err := c.getJSON(ctx, "/api/v1/queues/"+name+"/state", &state)
	if err != nil {
		return state, err
	}
	if status != http.StatusOK {
		return state, fmt.Errorf("queue state %s: HTTP %d", name, status)
	}
	return state, nil
}

func (c *apiClient) waitForCDR(ctx context.Context, t *testing.T, cfg config, caller string, since time.Time, expected int) {
	t.Helper()
	if cfg.dsn == "" {
		t.Log("OPENCC_LOADTEST_DSN is not set; skipping CDR assertions")
		return
	}
	db, err := store.Open(ctx, openccconfig.Database{
		Driver: cfg.driver,
		DSN:    cfg.dsn,
	})
	if err != nil {
		t.Fatalf("open CDR database: %v", err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var completed, active int
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		query := `SELECT
			COALESCE(SUM(CASE WHEN state = 'ended' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN state IN ('initiated','ringing','answered','bridged','ending') THEN 1 ELSE 0 END), 0)
			FROM cdr_calls WHERE node = ? AND domain = ? AND caller = ? AND started_epoch >= ?`
		if err := db.GORM().WithContext(ctx).Raw(query, cfg.node, cfg.domain, caller, since.Unix()).Row().Scan(&completed, &active); err != nil {
			t.Fatalf("query CDR: %v", err)
		}
		if completed >= expected {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if completed < expected {
		t.Fatalf("completed CDR = %d, want at least %d", completed, expected)
	}
	if active != 0 {
		t.Fatalf("active CDR = %d, want 0", active)
	}
}

// waitForQueueCDR asserts that queue calls produced completed CDR rows and
// that at least one row carries the agent extension in the device column.
func (c *apiClient) waitForQueueCDR(ctx context.Context, t *testing.T, cfg config, caller string, since time.Time, expected int) {
	t.Helper()
	if cfg.dsn == "" {
		t.Log("OPENCC_LOADTEST_DSN is not set; skipping queue CDR assertions")
		return
	}
	db, err := store.Open(ctx, openccconfig.Database{
		Driver: cfg.driver,
		DSN:    cfg.dsn,
	})
	if err != nil {
		t.Fatalf("open CDR database: %v", err)
	}
	defer db.Close()

	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	deadline := time.Now().Add(15 * time.Second)
	var completed, active, withDevice int
	for time.Now().Before(deadline) {
		query := `SELECT
			COALESCE(SUM(CASE WHEN state = 'ended' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN state IN ('initiated','ringing','answered','bridged','ending') THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN last_agent_device_number <> '' THEN 1 ELSE 0 END), 0)
			FROM cdr_calls WHERE node = ? AND domain = ? AND caller = ? AND started_epoch >= ?`
		if err := db.GORM().WithContext(ctx).Raw(query, cfg.node, cfg.domain, caller, since.Unix()).Row().Scan(&completed, &active, &withDevice); err != nil {
			t.Fatalf("query queue CDR: %v", err)
		}
		if completed >= expected && active == 0 {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if completed < expected {
		t.Fatalf("completed queue CDR = %d, want at least %d", completed, expected)
	}
	if active != 0 {
		t.Fatalf("active queue CDR = %d, want 0", active)
	}
	if withDevice == 0 {
		t.Fatal("queue CDR has no agent device")
	}
	t.Logf("queue CDR: completed=%d with_device=%d", completed, withDevice)
}

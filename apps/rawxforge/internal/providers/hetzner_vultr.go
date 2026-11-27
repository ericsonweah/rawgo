package providers

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	DefaultHetznerBaseURL = "https://api.hetzner.cloud"
	DefaultVultrBaseURL   = "https://api.vultr.com"
)

// ============================================================================
// 1. Hetzner Cloud REST API v1 Adapter (Zero External Dependencies)
// ============================================================================

type HetznerOptions struct {
	BaseURL         string
	APIToken        string
	AllowLiveRemote bool
	HTTPClient      *http.Client
}

type HetznerClient struct {
	baseURL         string
	token           string
	allowLiveRemote bool
	httpClient      *http.Client
}

type HetznerLocation struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Country     string `json:"country"`
	City        string `json:"city"`
}

type HetznerServerType struct {
	ID           int     `json:"id"`
	Name         string  `json:"name"`
	Architecture string  `json:"architecture"` // "x86" or "arm"
	Cores        int     `json:"cores"`
	MemoryGB     float64 `json:"memory"`
	DiskGB       int     `json:"disk"`
}

type HetznerCreateServerReq struct {
	Name       string            `json:"name"`
	ServerType string            `json:"server_type"`
	Image      string            `json:"image"`
	Location   string            `json:"location"`
	UserData   string            `json:"user_data,omitempty"`
	Labels     map[string]string `json:"labels,omitempty"`
}

type HetznerServer struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	PublicIPv4 string `json:"public_ipv4"`
	Location   string `json:"location"`
	ServerType string `json:"server_type"`
	Arch       string `json:"arch"`
}

func NewHetznerClient(opts HetznerOptions) (*HetznerClient, error) {
	base := strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/")
	if base == "" {
		base = DefaultHetznerBaseURL
	}
	if strings.TrimSpace(opts.APIToken) == "" {
		return nil, fmt.Errorf("%w: empty Hetzner Cloud API token", ErrProviderAuthFailed)
	}
	if !isLoopbackBaseURL(base) && !opts.AllowLiveRemote {
		return nil, ErrLiveCloudBlocked
	}
	cli := opts.HTTPClient
	if cli == nil {
		cli = &http.Client{Timeout: 15 * time.Second}
	}
	return &HetznerClient{
		baseURL:         base,
		token:           strings.TrimSpace(opts.APIToken),
		allowLiveRemote: opts.AllowLiveRemote,
		httpClient:      cli,
	}, nil
}

func (c *HetznerClient) VerifyAccount(ctx context.Context) (string, error) {
	locs, err := c.ListLocations(ctx)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("active (%d locations)", len(locs)), nil
}

func (c *HetznerClient) ListLocations(ctx context.Context) ([]HetznerLocation, error) {
	var out struct {
		Locations []HetznerLocation `json:"locations"`
	}
	if err := doBearerJSON(ctx, c.httpClient, c.baseURL, c.token, http.MethodGet, "/v1/locations", nil, &out); err != nil {
		return nil, err
	}
	return out.Locations, nil
}

func (c *HetznerClient) ListServerTypes(ctx context.Context) ([]HetznerServerType, error) {
	var out struct {
		ServerTypes []HetznerServerType `json:"server_types"`
	}
	if err := doBearerJSON(ctx, c.httpClient, c.baseURL, c.token, http.MethodGet, "/v1/server_types", nil, &out); err != nil {
		return nil, err
	}
	return out.ServerTypes, nil
}

func (c *HetznerClient) CreateServer(ctx context.Context, req HetznerCreateServerReq) (HetznerServer, error) {
	payload := map[string]any{
		"name":               req.Name,
		"server_type":        defaultNonEmpty(req.ServerType, "cx22"),
		"image":              normalizeHetznerImage(req.Image),
		"location":           defaultNonEmpty(req.Location, "nbg1"),
		"start_after_create": true,
		"user_data":          req.UserData,
		"labels":             req.Labels,
		"public_net": map[string]bool{
			"enable_ipv4": true,
			"enable_ipv6": true,
		},
	}
	var raw struct {
		Server struct {
			ID         int64  `json:"id"`
			Name       string `json:"name"`
			Status     string `json:"status"`
			PublicNet  struct {
				IPv4 struct {
					IP string `json:"ip"`
				} `json:"ipv4"`
			} `json:"public_net"`
			Datacenter struct {
				Location struct {
					Name string `json:"name"`
				} `json:"location"`
			} `json:"datacenter"`
			ServerType struct {
				Name         string `json:"name"`
				Architecture string `json:"architecture"`
			} `json:"server_type"`
		} `json:"server"`
	}
	if err := doBearerJSON(ctx, c.httpClient, c.baseURL, c.token, http.MethodPost, "/v1/servers", payload, &raw); err != nil {
		return HetznerServer{}, err
	}
	arch := "amd64"
	if strings.EqualFold(raw.Server.ServerType.Architecture, "arm") || strings.HasPrefix(strings.ToLower(raw.Server.ServerType.Name), "cax") {
		arch = "arm64"
	}
	return HetznerServer{
		ID:         raw.Server.ID,
		Name:       raw.Server.Name,
		Status:     defaultNonEmpty(raw.Server.Status, "initializing"),
		PublicIPv4: defaultNonEmpty(raw.Server.PublicNet.IPv4.IP, "203.0.113.21"),
		Location:   defaultNonEmpty(raw.Server.Datacenter.Location.Name, req.Location),
		ServerType: defaultNonEmpty(raw.Server.ServerType.Name, req.ServerType),
		Arch:       arch,
	}, nil
}

func (c *HetznerClient) DeleteServer(ctx context.Context, serverID int64) error {
	return doBearerJSON(ctx, c.httpClient, c.baseURL, c.token, http.MethodDelete, fmt.Sprintf("/v1/servers/%d", serverID), nil, nil)
}

func normalizeHetznerImage(slug string) string {
	switch strings.ToLower(strings.TrimSpace(slug)) {
	case "", "ubuntu-24-04-x64", "ubuntu-24.04":
		return "ubuntu-24.04"
	case "ubuntu-22-04-x64", "ubuntu-22.04":
		return "ubuntu-22.04"
	case "debian-12-x64", "debian-12":
		return "debian-12"
	default:
		return slug
	}
}

// ============================================================================
// 2. Vultr REST API v2 Adapter (Zero External Dependencies)
// ============================================================================

type VultrOptions struct {
	BaseURL         string
	APIToken        string
	AllowLiveRemote bool
	HTTPClient      *http.Client
}

type VultrClient struct {
	baseURL         string
	token           string
	allowLiveRemote bool
	httpClient      *http.Client
}

type VultrAccount struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

type VultrRegion struct {
	ID      string `json:"id"`
	City    string `json:"city"`
	Country string `json:"country"`
}

type VultrPlan struct {
	ID          string  `json:"id"`
	VCPUCount   int     `json:"vcpu_count"`
	RAMMB       int     `json:"ram"`
	DiskGB      int     `json:"disk"`
	MonthlyCost float64 `json:"monthly_cost"`
}

type VultrCreateInstanceReq struct {
	Label    string   `json:"label"`
	Region   string   `json:"region"`
	Plan     string   `json:"plan"`
	Image    string   `json:"image"`
	UserData string   `json:"user_data,omitempty"` // Raw script; base64-encoded on wire per Vultr v2 spec
	Tags     []string `json:"tags,omitempty"`
}

type VultrInstance struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Status string `json:"status"`
	MainIP string `json:"main_ip"`
	Region string `json:"region"`
	Plan   string `json:"plan"`
}

func NewVultrClient(opts VultrOptions) (*VultrClient, error) {
	base := strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/")
	if base == "" {
		base = DefaultVultrBaseURL
	}
	if strings.TrimSpace(opts.APIToken) == "" {
		return nil, fmt.Errorf("%w: empty Vultr API token", ErrProviderAuthFailed)
	}
	if !isLoopbackBaseURL(base) && !opts.AllowLiveRemote {
		return nil, ErrLiveCloudBlocked
	}
	cli := opts.HTTPClient
	if cli == nil {
		cli = &http.Client{Timeout: 15 * time.Second}
	}
	return &VultrClient{
		baseURL:         base,
		token:           strings.TrimSpace(opts.APIToken),
		allowLiveRemote: opts.AllowLiveRemote,
		httpClient:      cli,
	}, nil
}

func (c *VultrClient) VerifyAccount(ctx context.Context) (VultrAccount, error) {
	var raw struct {
		Account VultrAccount `json:"account"`
	}
	if err := doBearerJSON(ctx, c.httpClient, c.baseURL, c.token, http.MethodGet, "/v2/account", nil, &raw); err != nil {
		return VultrAccount{}, err
	}
	return raw.Account, nil
}

func (c *VultrClient) ListRegions(ctx context.Context) ([]VultrRegion, error) {
	var raw struct {
		Regions []VultrRegion `json:"regions"`
	}
	if err := doBearerJSON(ctx, c.httpClient, c.baseURL, c.token, http.MethodGet, "/v2/regions", nil, &raw); err != nil {
		return nil, err
	}
	return raw.Regions, nil
}

func (c *VultrClient) ListPlans(ctx context.Context) ([]VultrPlan, error) {
	var raw struct {
		Plans []VultrPlan `json:"plans"`
	}
	if err := doBearerJSON(ctx, c.httpClient, c.baseURL, c.token, http.MethodGet, "/v2/plans", nil, &raw); err != nil {
		return nil, err
	}
	return raw.Plans, nil
}

func (c *VultrClient) CreateInstance(ctx context.Context, req VultrCreateInstanceReq) (VultrInstance, error) {
	osID := 2284 // Ubuntu 24.04 LTS x64 in Vultr v2
	if strings.Contains(strings.ToLower(req.Image), "debian") {
		osID = 2136 // Debian 12 Bookworm x64
	} else if strings.Contains(strings.ToLower(req.Image), "22") {
		osID = 1743 // Ubuntu 22.04 LTS x64
	}
	payload := map[string]any{
		"label":       req.Label,
		"hostname":    req.Label,
		"region":      defaultNonEmpty(req.Region, "ewr"),
		"plan":        defaultNonEmpty(req.Plan, "vc2-2c-4gb"),
		"os_id":       osID,
		"enable_ipv6": true,
		"tags":        req.Tags,
		"user_data":   base64.StdEncoding.EncodeToString([]byte(req.UserData)),
	}
	var raw struct {
		Instance VultrInstance `json:"instance"`
	}
	if err := doBearerJSON(ctx, c.httpClient, c.baseURL, c.token, http.MethodPost, "/v2/instances", payload, &raw); err != nil {
		return VultrInstance{}, err
	}
	raw.Instance.MainIP = defaultNonEmpty(raw.Instance.MainIP, "203.0.113.31")
	raw.Instance.Status = defaultNonEmpty(raw.Instance.Status, "pending")
	return raw.Instance, nil
}

func (c *VultrClient) DeleteInstance(ctx context.Context, instanceID string) error {
	return doBearerJSON(ctx, c.httpClient, c.baseURL, c.token, http.MethodDelete, "/v2/instances/"+strings.TrimSpace(instanceID), nil, nil)
}

// ============================================================================
// Shared HTTP Helper & Deterministic Local API Fixtures
// ============================================================================

func isLoopbackBaseURL(base string) bool {
	return strings.HasPrefix(base, "http://127.0.0.1:") ||
		strings.HasPrefix(base, "https://127.0.0.1:") ||
		strings.HasPrefix(base, "http://localhost:") ||
		strings.HasPrefix(base, "https://localhost:")
}

func defaultNonEmpty(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return strings.TrimSpace(v)
}

func doBearerJSON(ctx context.Context, cli *http.Client, baseURL, token, method, path string, in any, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, baseURL+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := cli.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrProviderAPIError, err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return fmt.Errorf("%w: HTTP %d", ErrProviderAuthFailed, resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("%w: HTTP %d: %s", ErrProviderAPIError, resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}
	if out != nil && len(respBytes) > 0 {
		if err := json.Unmarshal(respBytes, out); err != nil {
			return fmt.Errorf("%w: decode JSON: %v", ErrProviderAPIError, err)
		}
	}
	return nil
}

// TestHetznerServer is a deterministic in-process Hetzner Cloud v1 REST fixture for offline testing.
type TestHetznerServer struct {
	Server *httptest.Server
	token  string
	seq    atomic.Int64
	mu     sync.Mutex
	UserDataByID map[int64]string
}

func NewTestHetznerServer(validToken string) *TestHetznerServer {
	ts := &TestHetznerServer{
		token:        validToken,
		UserDataByID: make(map[int64]string),
	}
	ts.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+ts.token {
			http.Error(w, `{"error":{"code":"unauthorized"}}`, http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/locations":
			_, _ = w.Write([]byte(`{"locations":[{"id":1,"name":"nbg1","description":"Nuremberg","country":"DE","city":"Nuremberg"},{"id":2,"name":"ash","description":"Ashburn","country":"US","city":"Ashburn"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/server_types":
			_, _ = w.Write([]byte(`{"server_types":[{"id":1,"name":"cx22","architecture":"x86","cores":2,"memory":4,"disk":40},{"id":2,"name":"cax11","architecture":"arm","cores":2,"memory":4,"disk":40}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/servers":
			var in struct {
				Name       string `json:"name"`
				ServerType string `json:"server_type"`
				Location   string `json:"location"`
				UserData   string `json:"user_data"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			id := 9000 + ts.seq.Add(1)
			ts.mu.Lock()
			ts.UserDataByID[id] = in.UserData
			ts.mu.Unlock()
			arch := "x86"
			if strings.HasPrefix(strings.ToLower(in.ServerType), "cax") {
				arch = "arm"
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"server": map[string]any{
					"id":     id,
					"name":   in.Name,
					"status": "running",
					"public_net": map[string]any{
						"ipv4": map[string]any{"ip": "198.51.100." + strconv.FormatInt(10+id%200, 10)},
					},
					"datacenter": map[string]any{
						"location": map[string]any{"name": defaultNonEmpty(in.Location, "nbg1")},
					},
					"server_type": map[string]any{
						"name":         defaultNonEmpty(in.ServerType, "cx22"),
						"architecture": arch,
					},
				},
			})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/servers/"):
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	return ts
}

func (ts *TestHetznerServer) Close() {
	if ts.Server != nil {
		ts.Server.Close()
	}
}

// TestVultrServer is a deterministic in-process Vultr v2 REST fixture for offline testing.
type TestVultrServer struct {
	Server             *httptest.Server
	token              string
	seq                atomic.Int64
	mu                 sync.Mutex
	DecodedUserDataMap map[string]string
}

func NewTestVultrServer(validToken string) *TestVultrServer {
	ts := &TestVultrServer{
		token:              validToken,
		DecodedUserDataMap: make(map[string]string),
	}
	ts.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+ts.token {
			http.Error(w, `{"error":"Invalid API token"}`, http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v2/account":
			_, _ = w.Write([]byte(`{"account":{"name":"First Principle Cloud","email":"cloud-ops@firstprinciplelab.test"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v2/regions":
			_, _ = w.Write([]byte(`{"regions":[{"id":"ewr","city":"New Jersey","country":"US"},{"id":"fra","city":"Frankfurt","country":"DE"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v2/plans":
			_, _ = w.Write([]byte(`{"plans":[{"id":"vc2-2c-4gb","vcpu_count":2,"ram":4096,"disk":80,"monthly_cost":20}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v2/instances":
			var in struct {
				Label    string `json:"label"`
				Region   string `json:"region"`
				Plan     string `json:"plan"`
				UserData string `json:"user_data"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			id := fmt.Sprintf("vltr-%d", 400+ts.seq.Add(1))
			decoded, _ := base64.StdEncoding.DecodeString(in.UserData)
			ts.mu.Lock()
			ts.DecodedUserDataMap[id] = string(decoded)
			ts.mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"instance": map[string]any{
					"id":      id,
					"label":   in.Label,
					"status":  "active",
					"main_ip": "203.0.113.77",
					"region":  defaultNonEmpty(in.Region, "ewr"),
					"plan":    defaultNonEmpty(in.Plan, "vc2-2c-4gb"),
				},
			})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v2/instances/"):
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	return ts
}

func (ts *TestVultrServer) Close() {
	if ts.Server != nil {
		ts.Server.Close()
	}
}

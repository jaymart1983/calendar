package domain

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jaymart1983/homelab-ops/platform/pkg/auth"
	"github.com/jaymart1983/homelab-ops/platform/pkg/config"
	"github.com/jaymart1983/homelab-ops/platform/pkg/mcp"
	"github.com/jaymart1983/homelab-ops/platform/pkg/security"
)

func newTestConfig() *config.Config {
	cfg := &config.Config{
		AppSlug:             "calendar",
		AppName:             "Calendar",
		PublicOrigin:        "http://localhost:8080",
		SessionKey:          []byte("0123456789abcdef0123456789abcdef"),
		DevLogin:            true,
		PasswordAuthEnabled: true,
		AllowPublicSignup:   false,
		DefaultUserRole:     "member",
		SessionDays:         60,
		AllowedEmails: map[string]struct{}{
			"admin@example.com":      {},
			"member@example.com":     {},
			"babysitter@example.com": {},
		},
		AdminEmails: map[string]struct{}{
			"admin@example.com": {},
		},
		ProfileFields: config.ProfileFields{
			Timezone: true,
			Phone:    true,
		},
	}
	if err := cfg.Validate(); err != nil {
		panic(err)
	}
	return cfg
}

type testHarness struct {
	cfg       *config.Config
	authStore *auth.MemoryStore
	authSvc   *auth.Service
	mcpStore  *mcp.MemoryStore
	mcpSrv    *mcp.Server
	store     *MemoryStore
	svc       *Service
	mux       *http.ServeMux
}

func newTestHarness(t *testing.T) *testHarness {
	t.Helper()
	cfg := newTestConfig()
	authStore := auth.NewMemoryStore()
	authSvc := auth.NewService(cfg, authStore, nil)
	mcpStore := mcp.NewMemoryStore()
	mcpSrv := mcp.NewServer(cfg, mcpStore, authSvc, authStore)
	box, err := NewSecretBox("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", cfg.SessionKey)
	if err != nil {
		t.Fatalf("secret box: %v", err)
	}
	store := NewMemoryStore()
	svc := NewService(Options{
		Config:    cfg,
		Store:     store,
		AuthSvc:   authSvc,
		AuthStore: authStore,
		SecretBox: box,
	})
	mux := http.NewServeMux()
	authSvc.RegisterRoutes(mux)
	mcpSrv.RegisterRoutes(mux)
	svc.Register(mux, mcpSrv)
	return &testHarness{
		cfg:       cfg,
		authStore: authStore,
		authSvc:   authSvc,
		mcpStore:  mcpStore,
		mcpSrv:    mcpSrv,
		store:     store,
		svc:       svc,
		mux:       mux,
	}
}

func (h *testHarness) createSessionCookie(t *testing.T, email, name, authRole, domainRole string) (*auth.User, *http.Cookie) {
	t.Helper()
	ctx := context.Background()
	u, err := h.authStore.UpsertUser(ctx, &auth.User{
		GoogleSub:   "sub:" + email,
		Email:       email,
		DisplayName: name,
		Role:        authRole,
		Active:      true,
		Profile:     auth.UserProfile{Timezone: "America/Chicago"},
	})
	if err != nil {
		t.Fatalf("upsert auth user: %v", err)
	}
	_, err = h.store.UpsertProfile(ctx, &Profile{
		UserID:      u.ID,
		Email:       email,
		DisplayName: name,
		DomainRole:  domainRole,
		Timezone:    "America/Chicago",
		Active:      true,
	})
	if err != nil {
		t.Fatalf("upsert profile: %v", err)
	}
	rawTok := "tok_" + email + "_secret"
	hash := security.HashToken(h.cfg.SessionKey, rawTok)
	if err := h.authStore.CreateSession(ctx, &auth.Session{
		ID:         "sess_" + u.ID,
		UserID:     u.ID,
		TokenHash:  hash,
		CreatedAt:  time.Now().UTC(),
		LastSeenAt: time.Now().UTC(),
		ExpiresAt:  time.Now().UTC().Add(24 * time.Hour),
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}
	return u, &http.Cookie{Name: h.cfg.SessionCookieName(), Value: rawTok}
}

func (h *testHarness) createPAT(t *testing.T, userID string, scopes []string) string {
	t.Helper()
	raw := h.cfg.TokenPrefix("pat") + userID + "_testtoken"
	hash := security.HashToken(h.cfg.SessionKey, raw)
	err := h.mcpStore.CreatePAT(context.Background(), &mcp.PersonalAccessToken{
		ID:            "pat_" + userID,
		UserID:        userID,
		Name:          "test",
		TokenHash:     hash,
		DisplayPrefix: raw[:16],
		Scopes:        scopes,
		CreatedAt:     time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("create pat: %v", err)
	}
	return raw
}

func TestSecretBoxRoundTrip(t *testing.T) {
	box, err := NewSecretBox("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", nil)
	if err != nil {
		t.Fatalf("new box: %v", err)
	}
	ct1, err := box.Encrypt("super-secret-refresh-token")
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	ct2, err := box.Encrypt("super-secret-refresh-token")
	if err != nil {
		t.Fatalf("encrypt 2: %v", err)
	}
	if ct1 == ct2 {
		t.Fatal("expected random nonces to produce distinct ciphertexts")
	}
	if strings.Contains(ct1, "super-secret") {
		t.Fatal("ciphertext must not contain plaintext")
	}
	pt, err := box.Decrypt(ct1)
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if pt != "super-secret-refresh-token" {
		t.Fatalf("got %q, want original plaintext", pt)
	}
}

func TestEventCRUDRecurrenceConflictsAndFreeSlots(t *testing.T) {
	h := newTestHarness(t)
	_, adminCookie := h.createSessionCookie(t, "admin@example.com", "Admin User", "admin", RoleAdmin)

	base := time.Date(2026, 6, 1, 14, 0, 0, 0, time.UTC) // Monday 9am CDT
	body, _ := json.Marshal(map[string]any{
		"title":    "Weekly Piano Lesson",
		"location": "Music Studio",
		"start_at": base.Format(time.RFC3339),
		"end_at":   base.Add(time.Hour).Format(time.RFC3339),
		"timezone": "America/Chicago",
		"rrule":    "FREQ=WEEKLY;COUNT=3",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/calendar/events", bytes.NewReader(body))
	req.AddCookie(adminCookie)
	rec := httptest.NewRecorder()
	h.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create event status = %d, body = %s", rec.Code, rec.Body.String())
	}

	// Overlapping event on week 1 to trigger conflict detection.
	body2, _ := json.Marshal(map[string]any{
		"title":    "Dentist Checkup",
		"start_at": base.Add(30 * time.Minute).Format(time.RFC3339),
		"end_at":   base.Add(90 * time.Minute).Format(time.RFC3339),
		"timezone": "America/Chicago",
	})
	req2 := httptest.NewRequest(http.MethodPost, "/api/calendar/events", bytes.NewReader(body2))
	req2.AddCookie(adminCookie)
	rec2 := httptest.NewRecorder()
	h.mux.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusCreated {
		t.Fatalf("create overlapping event status = %d", rec2.Code)
	}

	// List over 3-week range -> expect 3 recurring + 1 dentist = 4 occurrences, with week-1 overlap marked.
	listURL := "/api/calendar/events?start=" + base.Add(-24*time.Hour).Format(time.RFC3339) + "&end=" + base.AddDate(0, 0, 21).Format(time.RFC3339)
	reqList := httptest.NewRequest(http.MethodGet, listURL, nil)
	reqList.AddCookie(adminCookie)
	recList := httptest.NewRecorder()
	h.mux.ServeHTTP(recList, reqList)
	if recList.Code != http.StatusOK {
		t.Fatalf("list events status = %d", recList.Code)
	}
	var listResp struct {
		Events []Event `json:"events"`
	}
	if err := json.Unmarshal(recList.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("unmarshal list: %v", err)
	}
	if len(listResp.Events) != 4 {
		t.Fatalf("expected 4 expanded occurrences, got %d", len(listResp.Events))
	}
	conflicts := 0
	for _, ev := range listResp.Events {
		if ev.HasConflict {
			conflicts++
		}
	}
	if conflicts != 2 {
		t.Fatalf("expected 2 conflicting events on week 1, got %d", conflicts)
	}

	// Free slots on Monday should skip 14:00-15:30 UTC (9:00-10:30 CDT).
	slots := ComputeFreeSlots(listResp.Events, base.Add(-time.Hour), base.Add(8*time.Hour), 30, 0, "America/Chicago", DefaultAvailability(), base.Add(-2*time.Hour))
	if len(slots) == 0 {
		t.Fatal("expected open slots after 10:30 CDT")
	}
	for _, sl := range slots {
		if sl.StartAt.Before(base.Add(90*time.Minute)) && base.Before(sl.EndAt) {
			t.Fatalf("slot %s-%s overlapped busy block", sl.StartAt, sl.EndAt)
		}
	}
}

func TestContributorBlockedFromHouseholdAPIAndMCP(t *testing.T) {
	h := newTestHarness(t)
	_, adminCookie := h.createSessionCookie(t, "admin@example.com", "Admin", "admin", RoleAdmin)
	contribUser, contribCookie := h.createSessionCookie(t, "babysitter@example.com", "Caregiver", "member", RoleContributor)

	// Seed a private household event.
	_, _ = h.store.CreateEvent(context.Background(), &Event{
		Title:   "Private Family Dinner",
		StartAt: time.Now().UTC().Add(time.Hour),
		EndAt:   time.Now().UTC().Add(2 * time.Hour),
		Source:  SourceLocal,
	})

	// Admin can read events.
	reqAdmin := httptest.NewRequest(http.MethodGet, "/api/calendar/events", nil)
	reqAdmin.AddCookie(adminCookie)
	recAdmin := httptest.NewRecorder()
	h.mux.ServeHTTP(recAdmin, reqAdmin)
	if recAdmin.Code != http.StatusOK {
		t.Fatalf("admin list events = %d, want 200", recAdmin.Code)
	}

	// Collaborator (default availability_only) receives sanitized Busy-only block on /api/calendar/events
	// (ZERO private title/details) and 403 Forbidden on household-only endpoints (/free-slots, /triage).
	reqCollabEv := httptest.NewRequest(http.MethodGet, "/api/calendar/events", nil)
	reqCollabEv.AddCookie(contribCookie)
	recCollabEv := httptest.NewRecorder()
	h.mux.ServeHTTP(recCollabEv, reqCollabEv)
	if recCollabEv.Code != http.StatusOK {
		t.Fatalf("collaborator GET /api/calendar/events = %d, want 200", recCollabEv.Code)
	}
	if strings.Contains(recCollabEv.Body.String(), "Private Family Dinner") {
		t.Fatalf("SECURITY FAILURE: private event title leaked to availability_only collaborator: %s", recCollabEv.Body.String())
	}
	if !strings.Contains(recCollabEv.Body.String(), `"title":"Busy"`) {
		t.Fatalf("expected Busy-only redacted block for availability_only collaborator, got: %s", recCollabEv.Body.String())
	}

	for _, ep := range []string{"/api/calendar/free-slots", "/api/calendar/triage"} {
		req := httptest.NewRequest(http.MethodGet, ep, nil)
		req.AddCookie(contribCookie)
		rec := httptest.NewRecorder()
		h.mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("contributor GET %s = %d, want 403", ep, rec.Code)
		}
	}

	// Contributor calling MCP calendar_list_events MUST be denied.
	contribPAT := h.createPAT(t, contribUser.ID, []string{mcp.ScopeRead, mcp.ScopeWrite})
	callBody := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"calendar_list_events","arguments":{}}}`
	reqMCP := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(callBody))
	reqMCP.Host = "localhost:8080"
	reqMCP.Header.Set("Authorization", "Bearer "+contribPAT)
	reqMCP.Header.Set("Content-Type", "application/json")
	recMCP := httptest.NewRecorder()
	h.mux.ServeHTTP(recMCP, reqMCP)
	if !strings.Contains(recMCP.Body.String(), "forbidden") {
		t.Fatalf("expected contributor MCP tool call to return forbidden error, got: %s", recMCP.Body.String())
	}
}

func TestMCPRegistersAll10Tools(t *testing.T) {
	h := newTestHarness(t)
	adminUser, _ := h.createSessionCookie(t, "admin@example.com", "Admin", "admin", RoleAdmin)
	pat := h.createPAT(t, adminUser.ID, []string{mcp.ScopeRead, mcp.ScopeWrite})

	listBody := `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(listBody))
	req.Host = "localhost:8080"
	req.Header.Set("Authorization", "Bearer "+pat)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("tools/list status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal tools/list: %v", err)
	}
	got := map[string]bool{}
	for _, tool := range resp.Result.Tools {
		got[tool.Name] = true
	}
	want := []string{
		"calendar_list_events",
		"calendar_find_free_slots",
		"calendar_create_event",
		"calendar_update_event",
		"calendar_delete_event",
		"calendar_list_triage",
		"calendar_approve_triage",
		"calendar_get_contributor_availability",
		"calendar_list_booking_links",
		"calendar_trigger_sync",
	}
	for _, name := range want {
		if !got[name] {
			t.Fatalf("missing required MCP tool %q (got %v)", name, got)
		}
	}
}

func TestMigration0007RoleGrantHygiene(t *testing.T) {
	path := filepath.Join("..", "..", "db", "migrations", "0007_calendar_domain.sql")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read migration 0007: %v", err)
	}
	sql := string(raw)
	for _, mustContain := range []string{
		"CREATE SCHEMA IF NOT EXISTS calendar AUTHORIZATION calendar_owner;",
		"REVOKE ALL ON calendar.google_integrations FROM PUBLIC, calendar_explorer, calendar_readonly;",
		"REVOKE ALL ON calendar.ics_feeds FROM PUBLIC, calendar_explorer, calendar_readonly;",
		"COMMENT ON TABLE calendar.events",
		"COMMENT ON TABLE calendar.profiles",
	} {
		if !strings.Contains(sql, mustContain) {
			t.Fatalf("migration 0007 missing required statement: %s", mustContain)
		}
	}
}

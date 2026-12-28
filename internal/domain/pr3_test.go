package domain

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jaymart1983/homelab-ops/platform/pkg/comms"
	"github.com/jaymart1983/homelab-ops/platform/pkg/mcp"
)

type stubTurnstile struct {
	allowToken string
}

func (s stubTurnstile) Verify(_ context.Context, token, _ string) error {
	if token == s.allowToken {
		return nil
	}
	return errors.New("turnstile rejected")
}

// minimal valid 1x1 PNG bytes for multipart upload tests
var testPNGBytes = []byte{
	0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
	0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
	0x89, 0x00, 0x00, 0x00, 0x0a, 0x49, 0x44, 0x41,
	0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
	0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00,
	0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae,
	0x42, 0x60, 0x82,
}

func TestPublicBookingEndToEndWithTurnstileAndICS(t *testing.T) {
	h := newTestHarness(t)
	h.cfg.TurnstileSiteKey = "site-key-test"
	h.cfg.TurnstileSecretKey = "secret-key-test"
	h.svc.SetTurnstileVerifier(stubTurnstile{allowToken: "valid-ts-token"})
	h.svc.commsSvc = comms.NewService(h.cfg, nil)

	fixedNow := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC) // Monday 7am CDT
	h.svc.nowFn = func() time.Time { return fixedNow }

	_, adminCookie := h.createSessionCookie(t, "admin@example.com", "Admin", "admin", RoleAdmin)

	// Seed an M365 busy block at 14:00-15:00Z (9:00-10:00 CDT) on Monday June 1.
	_, _ = h.store.CreateEvent(context.Background(), &Event{
		Title:      "Busy — Work",
		StartAt:    time.Date(2026, 6, 1, 14, 0, 0, 0, time.UTC),
		EndAt:      time.Date(2026, 6, 1, 15, 0, 0, 0, time.UTC),
		Source:     SourceM365Busy,
		Visibility: VisibilityBusyOnly,
	})

	// Admin creates booking link /book/coffee-chat (30m, 0 buffer).
	linkPayload, _ := json.Marshal(map[string]any{
		"slug":             "coffee-chat",
		"title":            "30-Min Coffee Chat",
		"duration_minutes": 30,
		"buffer_minutes":   0,
		"horizon_days":     7,
		"timezone":         "America/Chicago",
	})
	reqCreate := httptest.NewRequest(http.MethodPost, "/api/calendar/booking-links", bytes.NewReader(linkPayload))
	reqCreate.AddCookie(adminCookie)
	recCreate := httptest.NewRecorder()
	h.mux.ServeHTTP(recCreate, reqCreate)
	if recCreate.Code != http.StatusCreated {
		t.Fatalf("create booking link = %d, body = %s", recCreate.Code, recCreate.Body.String())
	}

	// Unauthenticated GET /api/public/book/coffee-chat returns metadata + Turnstile site key, ZERO private events.
	recInfo := httptest.NewRecorder()
	h.mux.ServeHTTP(recInfo, httptest.NewRequest(http.MethodGet, "/api/public/book/coffee-chat", nil))
	if recInfo.Code != http.StatusOK || !strings.Contains(recInfo.Body.String(), "site-key-test") {
		t.Fatalf("public info = %d, body = %s", recInfo.Code, recInfo.Body.String())
	}
	if strings.Contains(recInfo.Body.String(), "Busy — Work") {
		t.Fatal("public booking info must never leak private events")
	}

	// Unauthenticated GET slots excludes M365 busy block (14:00-15:00Z).
	recSlots := httptest.NewRecorder()
	h.mux.ServeHTTP(recSlots, httptest.NewRequest(http.MethodGet, "/api/public/book/coffee-chat/slots?start=2026-06-01T13:00:00Z&end=2026-06-01T18:00:00Z", nil))
	if recSlots.Code != http.StatusOK {
		t.Fatalf("public slots = %d", recSlots.Code)
	}
	var slotsResp struct {
		Slots []FreeSlot `json:"slots"`
	}
	_ = json.Unmarshal(recSlots.Body.Bytes(), &slotsResp)
	if len(slotsResp.Slots) == 0 {
		t.Fatal("expected open slots after 15:00Z")
	}
	for _, sl := range slotsResp.Slots {
		if sl.StartAt.Equal(time.Date(2026, 6, 1, 14, 0, 0, 0, time.UTC)) || sl.StartAt.Equal(time.Date(2026, 6, 1, 14, 30, 0, 0, time.UTC)) {
			t.Fatalf("M365 busy slot %s should be blocked", sl.StartAt)
		}
	}

	// POST booking WITHOUT valid Turnstile MUST fail with 403.
	badBook := `{"start_at":"2026-06-01T15:00:00Z","guest_name":"Guest User","guest_email":"guest@example.com","turnstile_token":"bad"}`
	recBad := httptest.NewRecorder()
	h.mux.ServeHTTP(recBad, httptest.NewRequest(http.MethodPost, "/api/public/book/coffee-chat", strings.NewReader(badBook)))
	if recBad.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for invalid turnstile, got %d", recBad.Code)
	}

	// POST booking WITH valid Turnstile succeeds, creates event + booking + .ics download link.
	goodBook := `{"start_at":"2026-06-01T15:00:00Z","guest_name":"Guest User","guest_email":"guest@example.com","guest_notes":"Looking forward","turnstile_token":"valid-ts-token"}`
	recGood := httptest.NewRecorder()
	h.mux.ServeHTTP(recGood, httptest.NewRequest(http.MethodPost, "/api/public/book/coffee-chat", strings.NewReader(goodBook)))
	if recGood.Code != http.StatusCreated {
		t.Fatalf("expected 201 booking created, got %d: %s", recGood.Code, recGood.Body.String())
	}
	var bookResp struct {
		Booking        Booking `json:"booking"`
		ICSDownloadURL string  `json:"ics_download_url"`
		ICSContent     string  `json:"ics_content"`
	}
	_ = json.Unmarshal(recGood.Body.Bytes(), &bookResp)
	if !strings.Contains(bookResp.ICSContent, "BEGIN:VEVENT") || bookResp.ICSDownloadURL == "" {
		t.Fatalf("expected valid ICS content & download URL, got %+v", bookResp)
	}

	// Download .ics using signed token works; tampered token returns 403.
	recICS := httptest.NewRecorder()
	h.mux.ServeHTTP(recICS, httptest.NewRequest(http.MethodGet, bookResp.ICSDownloadURL, nil))
	if recICS.Code != http.StatusOK || !strings.Contains(recICS.Body.String(), "30-Min Coffee Chat") {
		t.Fatalf("download ics = %d, body = %s", recICS.Code, recICS.Body.String())
	}
	recICSTampered := httptest.NewRecorder()
	h.mux.ServeHTTP(recICSTampered, httptest.NewRequest(http.MethodGet, "/api/public/bookings/"+bookResp.Booking.ID+"/invite.ics?token=forged", nil))
	if recICSTampered.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for forged ics token, got %d", recICSTampered.Code)
	}

	// Double-booking the same slot returns 409 Conflict.
	recDup := httptest.NewRecorder()
	h.mux.ServeHTTP(recDup, httptest.NewRequest(http.MethodPost, "/api/public/book/coffee-chat", strings.NewReader(goodBook)))
	if recDup.Code != http.StatusConflict {
		t.Fatalf("expected 409 on double booking, got %d", recDup.Code)
	}
}

func TestStrictContributorAuthIsolationAndShiftWorkflow(t *testing.T) {
	h := newTestHarness(t)
	h.cfg.GeminiAPIKey = "test-gemini-key"
	fixedNow := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	h.svc.nowFn = func() time.Time { return fixedNow }

	// Mock Gemini multimodal server for schedule screenshot parsing.
	geminiMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		items, _ := json.Marshal([]map[string]any{
			{
				"title":      "Biology 101 Lecture",
				"kind":       "class",
				"start_at":   "2026-06-02T14:00:00Z",
				"end_at":     "2026-06-02T15:30:00Z",
				"rrule":      "FREQ=WEEKLY;BYDAY=TU,TH",
				"confidence": 0.95,
			},
		})
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []map[string]any{
				{"content": map[string]any{"parts": []map[string]any{{"text": string(items)}}}},
			},
		})
	}))
	defer geminiMock.Close()
	h.svc.SetEndpoints(ExternalEndpoints{GeminiAPIURL: geminiMock.URL})

	_, adminCookie := h.createSessionCookie(t, "admin@example.com", "Admin", "admin", RoleAdmin)

	// Admin invites Contributor A (babysitter-a@example.com) -> creates domain_role='contributor' + allowlists email.
	invBody := `{"email":"sitter-a@example.com","display_name":"Sitter A"}`
	reqInv := httptest.NewRequest(http.MethodPost, "/api/calendar/contributors/invite", strings.NewReader(invBody))
	reqInv.AddCookie(adminCookie)
	recInv := httptest.NewRecorder()
	h.mux.ServeHTTP(recInv, reqInv)
	if recInv.Code != http.StatusCreated {
		t.Fatalf("invite contributor = %d, body = %s", recInv.Code, recInv.Body.String())
	}
	if !h.cfg.IsAllowedEmail("sitter-a@example.com") {
		t.Fatal("invited contributor email must be allowlisted for invite-only Google/Password sign-in")
	}

	sitterA, sitterACookie := h.createSessionCookie(t, "sitter-a@example.com", "Sitter A", "member", RoleContributor)
	sitterB, sitterBCookie := h.createSessionCookie(t, "sitter-b@example.com", "Sitter B", "member", RoleContributor)

	// Seed private household event & triage item.
	_, _ = h.store.CreateEvent(context.Background(), &Event{
		Title:   "Private Medical Appointment",
		StartAt: fixedNow.Add(2 * time.Hour),
		EndAt:   fixedNow.Add(3 * time.Hour),
		Source:  SourceLocal,
	})

	// 1. STRICT ISOLATION: Contributor A MUST receive 403 Forbidden on ALL household/admin endpoints!
	forbiddenEndpoints := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/calendar/events", ""},
		{http.MethodPost, "/api/calendar/events", `{"title":"Hack","start_at":"2026-06-02T10:00:00Z","end_at":"2026-06-02T11:00:00Z"}`},
		{http.MethodGet, "/api/calendar/free-slots", ""},
		{http.MethodGet, "/api/calendar/triage", ""},
		{http.MethodPost, "/api/calendar/triage/scan", ""},
		{http.MethodGet, "/api/integrations/google/start", ""},
		{http.MethodGet, "/api/integrations/google/status", ""},
		{http.MethodGet, "/api/integrations/google/calendars", ""},
		{http.MethodGet, "/api/integrations/ics-feeds", ""},
		{http.MethodPost, "/api/integrations/ics-feeds", `{"name":"x","url":"https://example.com/a.ics"}`},
		{http.MethodGet, "/api/calendar/booking-links", ""},
		{http.MethodGet, "/api/calendar/bookings", ""},
		{http.MethodGet, "/api/calendar/contributors", ""},
		{http.MethodPost, "/api/calendar/contributors/invite", `{"email":"other@example.com"}`},
		{http.MethodGet, "/api/calendar/shift-requests", ""},
	}
	for _, tc := range forbiddenEndpoints {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.AddCookie(sitterACookie)
		rec := httptest.NewRecorder()
		h.mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("SECURITY FAILURE: contributor %s %s returned %d (want 403)", tc.method, tc.path, rec.Code)
		}
	}

	// 2. Contributor A adds own availability + parses school schedule screenshot via Gemini.
	availBody := `{"title":"Friday Evening Free","kind":"available","start_at":"2026-06-05T22:00:00Z","end_at":"2026-06-06T03:00:00Z"}`
	reqAvail := httptest.NewRequest(http.MethodPost, "/api/contributor/availability", strings.NewReader(availBody))
	reqAvail.AddCookie(sitterACookie)
	recAvail := httptest.NewRecorder()
	h.mux.ServeHTTP(recAvail, reqAvail)
	if recAvail.Code != http.StatusCreated {
		t.Fatalf("contributor create availability = %d: %s", recAvail.Code, recAvail.Body.String())
	}
	var availResp struct {
		Block ContributorAvailability `json:"block"`
	}
	_ = json.Unmarshal(recAvail.Body.Bytes(), &availResp)

	// Contributor B CANNOT edit or delete Contributor A's availability (403!).
	reqCrossDel := httptest.NewRequest(http.MethodDelete, "/api/contributor/availability/"+availResp.Block.ID, nil)
	reqCrossDel.AddCookie(sitterBCookie)
	recCrossDel := httptest.NewRecorder()
	h.mux.ServeHTTP(recCrossDel, reqCrossDel)
	if recCrossDel.Code != http.StatusForbidden {
		t.Fatalf("SECURITY FAILURE: contributor B deleted contributor A block with status %d (want 403)", recCrossDel.Code)
	}

	// Contributor A uploads school schedule screenshot -> Gemini parses editable blocks.
	var mbuf bytes.Buffer
	mw := multipart.NewWriter(&mbuf)
	fw, _ := mw.CreateFormFile("image", "schedule.png")
	_, _ = io.Copy(fw, bytes.NewReader(testPNGBytes))
	_ = mw.Close()
	reqParse := httptest.NewRequest(http.MethodPost, "/api/contributor/availability/parse-schedule", &mbuf)
	reqParse.Header.Set("Content-Type", mw.FormDataContentType())
	reqParse.AddCookie(sitterACookie)
	recParse := httptest.NewRecorder()
	h.mux.ServeHTTP(recParse, reqParse)
	if recParse.Code != http.StatusOK || !strings.Contains(recParse.Body.String(), "Biology 101 Lecture") {
		t.Fatalf("parse school schedule = %d, body = %s", recParse.Code, recParse.Body.String())
	}

	// Contributor A uses /api/calendar/import/commit -> MUST write ONLY to contributor_availability, NOT household calendar.events!
	commitBody := `{"items":[{"title":"Biology 101 Lecture","kind":"class","start_at":"2026-06-02T14:00:00Z","end_at":"2026-06-02T15:30:00Z"}]}`
	reqCommit := httptest.NewRequest(http.MethodPost, "/api/calendar/import/commit", strings.NewReader(commitBody))
	reqCommit.AddCookie(sitterACookie)
	recCommit := httptest.NewRecorder()
	h.mux.ServeHTTP(recCommit, reqCommit)
	if recCommit.Code != http.StatusCreated || !strings.Contains(recCommit.Body.String(), `"target":"contributor_availability"`) {
		t.Fatalf("contributor import commit = %d, body = %s", recCommit.Code, recCommit.Body.String())
	}
	hhEventsBefore, _ := h.store.ListEvents(context.Background(), EventFilter{Source: SourceAIScreenshot})
	if len(hhEventsBefore) != 0 {
		t.Fatalf("contributor import must NEVER create household events, got %d", len(hhEventsBefore))
	}

	// 3. Household sends shift request to Sitter A; Sitter B cannot see or respond (403); Sitter A accepts -> creates babysitter event!
	shiftBody, _ := json.Marshal(map[string]any{
		"contributor_user_id": sitterA.ID,
		"title":               "Date Night Babysitting",
		"start_at":            "2026-06-05T23:00:00Z",
		"end_at":              "2026-06-06T02:00:00Z",
	})
	reqShift := httptest.NewRequest(http.MethodPost, "/api/calendar/shift-requests", bytes.NewReader(shiftBody))
	reqShift.AddCookie(adminCookie)
	recShift := httptest.NewRecorder()
	h.mux.ServeHTTP(recShift, reqShift)
	if recShift.Code != http.StatusCreated {
		t.Fatalf("create shift request = %d, body = %s", recShift.Code, recShift.Body.String())
	}
	var shiftResp struct {
		Shift ShiftRequest `json:"shift"`
	}
	_ = json.Unmarshal(recShift.Body.Bytes(), &shiftResp)

	// Sitter B sees 0 shifts and gets 403 responding to Sitter A's shift.
	reqBShifts := httptest.NewRequest(http.MethodGet, "/api/contributor/shifts", nil)
	reqBShifts.AddCookie(sitterBCookie)
	recBShifts := httptest.NewRecorder()
	h.mux.ServeHTTP(recBShifts, reqBShifts)
	if strings.Contains(recBShifts.Body.String(), shiftResp.Shift.ID) {
		t.Fatalf("SECURITY FAILURE: sitter B saw sitter A shift: %s", recBShifts.Body.String())
	}
	reqBResp := httptest.NewRequest(http.MethodPost, "/api/contributor/shifts/"+shiftResp.Shift.ID+"/respond", strings.NewReader(`{"action":"accept"}`))
	reqBResp.AddCookie(sitterBCookie)
	recBResp := httptest.NewRecorder()
	h.mux.ServeHTTP(recBResp, reqBResp)
	if recBResp.Code != http.StatusForbidden {
		t.Fatalf("SECURITY FAILURE: sitter B responded to sitter A shift with %d (want 403)", recBResp.Code)
	}

	// Sitter A accepts -> creates household babysitter event!
	reqAResp := httptest.NewRequest(http.MethodPost, "/api/contributor/shifts/"+shiftResp.Shift.ID+"/respond", strings.NewReader(`{"action":"accept"}`))
	reqAResp.AddCookie(sitterACookie)
	recAResp := httptest.NewRecorder()
	h.mux.ServeHTTP(recAResp, reqAResp)
	if recAResp.Code != http.StatusOK {
		t.Fatalf("sitter A accept shift = %d, body = %s", recAResp.Code, recAResp.Body.String())
	}
	bsEvents, _ := h.store.ListEvents(context.Background(), EventFilter{Source: SourceBabysitter})
	if len(bsEvents) != 1 || !strings.Contains(bsEvents[0].Title, "Date Night Babysitting") {
		t.Fatalf("expected babysitter household event on accept, got %+v", bsEvents)
	}

	// Verify Contributor B's MCP PAT is also denied on household MCP tools.
	bPAT := h.createPAT(t, sitterB.ID, []string{mcp.ScopeRead, mcp.ScopeWrite})
	for _, tool := range []string{"calendar_list_events", "calendar_list_triage", "calendar_list_booking_links", "calendar_get_contributor_availability"} {
		body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tool + `","arguments":{}}}`
		reqMCP := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
		reqMCP.Host = "localhost:8080"
		reqMCP.Header.Set("Authorization", "Bearer "+bPAT)
		reqMCP.Header.Set("Content-Type", "application/json")
		recMCP := httptest.NewRecorder()
		h.mux.ServeHTTP(recMCP, reqMCP)
		if !strings.Contains(recMCP.Body.String(), "forbidden") {
			t.Fatalf("SECURITY FAILURE: contributor MCP tool %s was not forbidden: %s", tool, recMCP.Body.String())
		}
	}
}

func TestHouseholdScreenshotAIImport(t *testing.T) {
	h := newTestHarness(t)
	h.cfg.GeminiAPIKey = "test-gemini-key"
	_, adminCookie := h.createSessionCookie(t, "admin@example.com", "Admin", "admin", RoleAdmin)

	geminiMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		items, _ := json.Marshal([]map[string]any{
			{
				"title":       "Soccer Tournament Finals",
				"start_at":    "2026-06-14T15:00:00Z",
				"end_at":      "2026-06-14T17:00:00Z",
				"location":    "West Park Field 3",
				"description": "Bring water and shin guards",
				"confidence":  0.96,
			},
		})
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []map[string]any{
				{"content": map[string]any{"parts": []map[string]any{{"text": string(items)}}}},
			},
		})
	}))
	defer geminiMock.Close()
	h.svc.SetEndpoints(ExternalEndpoints{GeminiAPIURL: geminiMock.URL})

	var mbuf bytes.Buffer
	mw := multipart.NewWriter(&mbuf)
	fw, _ := mw.CreateFormFile("image", "flyer.png")
	_, _ = io.Copy(fw, bytes.NewReader(testPNGBytes))
	_ = mw.Close()

	reqParse := httptest.NewRequest(http.MethodPost, "/api/calendar/import/parse", &mbuf)
	reqParse.Header.Set("Content-Type", mw.FormDataContentType())
	reqParse.AddCookie(adminCookie)
	recParse := httptest.NewRecorder()
	h.mux.ServeHTTP(recParse, reqParse)
	if recParse.Code != http.StatusOK || !strings.Contains(recParse.Body.String(), "Soccer Tournament Finals") {
		t.Fatalf("household import parse = %d, body = %s", recParse.Code, recParse.Body.String())
	}

	commitBody := `{"items":[{"title":"Soccer Tournament Finals","start_at":"2026-06-14T15:00:00Z","end_at":"2026-06-14T17:00:00Z","location":"West Park Field 3"}]}`
	reqCommit := httptest.NewRequest(http.MethodPost, "/api/calendar/import/commit", strings.NewReader(commitBody))
	reqCommit.AddCookie(adminCookie)
	recCommit := httptest.NewRecorder()
	h.mux.ServeHTTP(recCommit, reqCommit)
	if recCommit.Code != http.StatusCreated {
		t.Fatalf("household import commit = %d, body = %s", recCommit.Code, recCommit.Body.String())
	}
	evs, _ := h.store.ListEvents(context.Background(), EventFilter{Source: SourceAIScreenshot})
	if len(evs) != 1 || evs[0].Title != "Soccer Tournament Finals" {
		t.Fatalf("expected ai_screenshot event committed, got %+v", evs)
	}
}

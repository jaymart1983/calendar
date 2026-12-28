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

	// Seed an M365 busy block on Main Shared Calendar at 14:00-15:00Z (9:00-10:00 CDT).
	_, _ = h.store.CreateEvent(context.Background(), &Event{
		CalendarID:      MainCalendarID,
		Title:           "Busy — Work",
		StartAt:         time.Date(2026, 6, 1, 14, 0, 0, 0, time.UTC),
		EndAt:           time.Date(2026, 6, 1, 15, 0, 0, 0, time.UTC),
		Source:          SourceM365Busy,
		Visibility:      VisibilityBusyOnly,
		ShareVisibility: ShareVisibilityAvailabilityOnly,
	})

	// Seed a collaborator personal calendar event at 15:00-16:00Z — MUST NOT block Main Shared Calendar public booking!
	collabCal, _ := h.store.UpsertCalendar(context.Background(), &Calendar{
		ID:          "cal_collab_1",
		Name:        "Collaborator Calendar",
		Kind:        CalendarKindCollaborator,
		OwnerUserID: "collab_1",
		Color:       "#9333ea",
	})
	_, _ = h.store.CreateEvent(context.Background(), &Event{
		CalendarID: collabCal.ID,
		Title:      "Collaborator Personal Class",
		StartAt:    time.Date(2026, 6, 1, 15, 0, 0, 0, time.UTC),
		EndAt:      time.Date(2026, 6, 1, 16, 0, 0, 0, time.UTC),
		Source:     SourceCollaborator,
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
	if strings.Contains(recInfo.Body.String(), "Busy — Work") || strings.Contains(recInfo.Body.String(), "Collaborator Personal Class") {
		t.Fatal("public booking info must never leak private events")
	}

	// Unauthenticated GET slots excludes M365 busy block (14:00-15:00Z), but KEEPS 15:00Z open (collaborator calendar is separate!).
	recSlots := httptest.NewRecorder()
	h.mux.ServeHTTP(recSlots, httptest.NewRequest(http.MethodGet, "/api/public/book/coffee-chat/slots?start=2026-06-01T13:00:00Z&end=2026-06-01T18:00:00Z", nil))
	if recSlots.Code != http.StatusOK {
		t.Fatalf("public slots = %d", recSlots.Code)
	}
	var slotsResp struct {
		Slots []FreeSlot `json:"slots"`
	}
	_ = json.Unmarshal(recSlots.Body.Bytes(), &slotsResp)
	found1500 := false
	for _, sl := range slotsResp.Slots {
		if sl.StartAt.Equal(time.Date(2026, 6, 1, 14, 0, 0, 0, time.UTC)) || sl.StartAt.Equal(time.Date(2026, 6, 1, 14, 30, 0, 0, time.UTC)) {
			t.Fatalf("M365 busy slot %s should be blocked", sl.StartAt)
		}
		if sl.StartAt.Equal(time.Date(2026, 6, 1, 15, 0, 0, 0, time.UTC)) {
			found1500 = true
		}
	}
	if !found1500 {
		t.Fatal("expected 15:00Z to be open for booking (collaborator personal calendar must not block Main Shared Calendar)")
	}

	// POST booking WITHOUT valid Turnstile MUST fail with 403.
	badBook := `{"start_at":"2026-06-01T15:00:00Z","guest_name":"Guest User","guest_email":"guest@example.com","turnstile_token":"bad"}`
	recBad := httptest.NewRecorder()
	h.mux.ServeHTTP(recBad, httptest.NewRequest(http.MethodPost, "/api/public/book/coffee-chat", strings.NewReader(badBook)))
	if recBad.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for invalid turnstile, got %d", recBad.Code)
	}

	// POST booking WITH valid Turnstile succeeds, creates event DIRECTLY on Main Shared Calendar + .ics download link.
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
	bookedEv, err := h.store.GetEvent(context.Background(), bookResp.Booking.EventID)
	if err != nil || bookedEv.CalendarID != MainCalendarID || bookedEv.Source != SourceBooking {
		t.Fatalf("expected guest booking to land directly on Main Shared Calendar, got %+v err=%v", bookedEv, err)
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

func TestStrictCollaboratorIsolationSeparateCalendarsAndNoShifts(t *testing.T) {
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

	// Admin invites Collaborator A -> defaults to main_calendar_access='availability_only' + separate calendar.
	invBody := `{"email":"collab-a@example.com","display_name":"Alex"}`
	reqInv := httptest.NewRequest(http.MethodPost, "/api/calendar/collaborators/invite", strings.NewReader(invBody))
	reqInv.AddCookie(adminCookie)
	recInv := httptest.NewRecorder()
	h.mux.ServeHTTP(recInv, reqInv)
	if recInv.Code != http.StatusCreated {
		t.Fatalf("invite collaborator = %d, body = %s", recInv.Code, recInv.Body.String())
	}
	if !h.cfg.IsAllowedEmail("collab-a@example.com") {
		t.Fatal("invited collaborator email must be allowlisted for invite-only Google/Password sign-in")
	}
	var invResp struct {
		Collaborator Profile  `json:"collaborator"`
		Calendar     Calendar `json:"calendar"`
	}
	_ = json.Unmarshal(recInv.Body.Bytes(), &invResp)
	if invResp.Collaborator.MainCalendarAccess != AccessAvailabilityOnly {
		t.Fatalf("default main_calendar_access = %q, want availability_only", invResp.Collaborator.MainCalendarAccess)
	}
	if invResp.Calendar.Kind != CalendarKindCollaborator || invResp.Calendar.ID == MainCalendarID {
		t.Fatalf("expected dedicated separate calendar, got %+v", invResp.Calendar)
	}

	collabA, collabACookie := h.createSessionCookie(t, "collab-a@example.com", "Alex", "member", RoleContributor)
	collabB, collabBCookie := h.createSessionCookie(t, "collab-b@example.com", "Sam", "member", RoleContributor)

	// 1. Shift-request endpoints are completely removed (404).
	for _, ep := range []string{"/api/calendar/shift-requests", "/api/contributor/shifts"} {
		req := httptest.NewRequest(http.MethodGet, ep, nil)
		req.AddCookie(adminCookie)
		rec := httptest.NewRecorder()
		h.mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("removed shift route %s returned %d, want 404", ep, rec.Code)
		}
	}

	// 2. STRICT ISOLATION: Collaborator A MUST receive 403 Forbidden on ALL admin/household-only endpoints!
	forbiddenEndpoints := []struct {
		method string
		path   string
		body   string
	}{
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
		{http.MethodGet, "/api/calendar/collaborators", ""},
		{http.MethodPost, "/api/calendar/collaborators/invite", `{"email":"other@example.com"}`},
		{http.MethodPatch, "/api/calendar/collaborators/" + collabA.ID, `{"main_calendar_access":"full_details"}`},
	}
	for _, tc := range forbiddenEndpoints {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.AddCookie(collabACookie)
		rec := httptest.NewRecorder()
		h.mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("SECURITY FAILURE: collaborator %s %s returned %d (want 403)", tc.method, tc.path, rec.Code)
		}
	}

	// 3. Collaborator A CANNOT write to Main Shared Calendar (403!), ONLY to their own separate calendar!
	hackMainBody := `{"calendar_id":"main","title":"Injected Into Main","start_at":"2026-06-02T10:00:00Z","end_at":"2026-06-02T11:00:00Z"}`
	reqHack := httptest.NewRequest(http.MethodPost, "/api/calendar/events", strings.NewReader(hackMainBody))
	reqHack.AddCookie(collabACookie)
	recHack := httptest.NewRecorder()
	h.mux.ServeHTTP(recHack, reqHack)
	if recHack.Code != http.StatusForbidden {
		t.Fatalf("SECURITY FAILURE: collaborator posted to main calendar with status %d (want 403)", recHack.Code)
	}

	// Creating event without specifying main lands exclusively on Collaborator A's own calendar.
	ownBody := `{"title":"Alex Chemistry Lab","start_at":"2026-06-02T10:00:00Z","end_at":"2026-06-02T11:00:00Z"}`
	reqOwn := httptest.NewRequest(http.MethodPost, "/api/calendar/events", strings.NewReader(ownBody))
	reqOwn.AddCookie(collabACookie)
	recOwn := httptest.NewRecorder()
	h.mux.ServeHTTP(recOwn, reqOwn)
	if recOwn.Code != http.StatusCreated {
		t.Fatalf("collaborator create own event = %d: %s", recOwn.Code, recOwn.Body.String())
	}
	var ownEvResp struct {
		Event Event `json:"event"`
	}
	_ = json.Unmarshal(recOwn.Body.Bytes(), &ownEvResp)
	if ownEvResp.Event.CalendarID == MainCalendarID || ownEvResp.Event.CalendarID != "cal_"+collabA.ID {
		t.Fatalf("expected event on cal_%s, got %s", collabA.ID, ownEvResp.Event.CalendarID)
	}

	// Collaborator A AI screenshot import commits EXCLUSIVELY to Collaborator A's own calendar (NEVER main!).
	commitBody := `{"items":[{"title":"Biology 101 Lecture","start_at":"2026-06-02T14:00:00Z","end_at":"2026-06-02T15:30:00Z"}]}`
	reqCommit := httptest.NewRequest(http.MethodPost, "/api/calendar/import/commit", strings.NewReader(commitBody))
	reqCommit.AddCookie(collabACookie)
	recCommit := httptest.NewRecorder()
	h.mux.ServeHTTP(recCommit, reqCommit)
	if recCommit.Code != http.StatusCreated || !strings.Contains(recCommit.Body.String(), `"target":"collaborator_calendar"`) {
		t.Fatalf("collaborator import commit = %d, body = %s", recCommit.Code, recCommit.Body.String())
	}
	mainEvents, _ := h.store.ListEvents(context.Background(), EventFilter{CalendarID: MainCalendarID})
	if len(mainEvents) != 0 {
		t.Fatalf("collaborator events & AI imports must NEVER pollute Main Shared Calendar, found %d main events", len(mainEvents))
	}

	// 4. Collaborator B CANNOT view, edit, or delete Collaborator A's calendar or events (403!).
	reqBListA := httptest.NewRequest(http.MethodGet, "/api/calendar/events?calendar_id=cal_"+collabA.ID, nil)
	reqBListA.AddCookie(collabBCookie)
	recBListA := httptest.NewRecorder()
	h.mux.ServeHTTP(recBListA, reqBListA)
	if recBListA.Code != http.StatusForbidden {
		t.Fatalf("SECURITY FAILURE: collaborator B listed collaborator A calendar with %d (want 403)", recBListA.Code)
	}
	reqBDelA := httptest.NewRequest(http.MethodDelete, "/api/calendar/events/"+ownEvResp.Event.ID, nil)
	reqBDelA.AddCookie(collabBCookie)
	recBDelA := httptest.NewRecorder()
	h.mux.ServeHTTP(recBDelA, reqBDelA)
	if recBDelA.Code != http.StatusForbidden {
		t.Fatalf("SECURITY FAILURE: collaborator B deleted collaborator A event with %d (want 403)", recBDelA.Code)
	}

	// 5. Collaborator B's MCP PAT is also denied on household MCP tools.
	bPAT := h.createPAT(t, collabB.ID, []string{mcp.ScopeRead, mcp.ScopeWrite})
	for _, tool := range []string{"calendar_list_events", "calendar_list_triage", "calendar_list_booking_links", "calendar_get_contributor_availability"} {
		body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tool + `","arguments":{}}}`
		reqMCP := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
		reqMCP.Host = "localhost:8080"
		reqMCP.Header.Set("Authorization", "Bearer "+bPAT)
		reqMCP.Header.Set("Content-Type", "application/json")
		recMCP := httptest.NewRecorder()
		h.mux.ServeHTTP(recMCP, reqMCP)
		if !strings.Contains(recMCP.Body.String(), "forbidden") {
			t.Fatalf("SECURITY FAILURE: collaborator MCP tool %s was not forbidden: %s", tool, recMCP.Body.String())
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
	evs, _ := h.store.ListEvents(context.Background(), EventFilter{CalendarID: MainCalendarID, Source: SourceAIScreenshot})
	if len(evs) != 1 || evs[0].Title != "Soccer Tournament Finals" || evs[0].CalendarID != MainCalendarID {
		t.Fatalf("expected ai_screenshot event committed to Main Shared Calendar, got %+v", evs)
	}
}

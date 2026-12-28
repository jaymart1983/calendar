package domain

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestParseICS_VTimezoneRRuleExdateTransparent(t *testing.T) {
	rawICS := strings.Join([]string{
		"BEGIN:VCALENDAR",
		"VERSION:2.0",
		"PRODID:-//Contoso//M365//EN",
		"BEGIN:VTIMEZONE",
		"TZID:Central Standard Time",
		"BEGIN:STANDARD",
		"TZOFFSETFROM:-0500",
		"TZOFFSETTO:-0600",
		"END:STANDARD",
		"END:VTIMEZONE",
		"BEGIN:VEVENT",
		"UID:standup-1@work.example",
		"SUMMARY:Confidential Work",
		"  Standup",
		"DTSTART;TZID=Central Standard Time:20260601T090000",
		"DTEND;TZID=Central Standard Time:20260601T093000",
		"RRULE:FREQ=DAILY;COUNT=4",
		"EXDATE;TZID=Central Standard Time:20260602T090000",
		"TRANSP:OPAQUE",
		"END:VEVENT",
		"BEGIN:VEVENT",
		"UID:free-reminder@work.example",
		"SUMMARY:OOO Reminder (Free)",
		"DTSTART:20260601T120000Z",
		"DTEND:20260601T130000Z",
		"TRANSP:TRANSPARENT",
		"END:VEVENT",
		"BEGIN:VEVENT",
		"UID:cancelled-1@work.example",
		"SUMMARY:Cancelled Sync",
		"DTSTART:20260601T160000Z",
		"DTEND:20260601T170000Z",
		"STATUS:CANCELLED",
		"END:VEVENT",
		"END:VCALENDAR",
	}, "\r\n")

	winStart := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	winEnd := time.Date(2026, 6, 10, 0, 0, 0, 0, time.UTC)
	events := ParseICS(rawICS, winStart, winEnd)

	// COUNT=4 minus 1 EXDATE = 3 occurrences; TRANSP:TRANSPARENT and STATUS:CANCELLED skipped!
	if len(events) != 3 {
		t.Fatalf("expected 3 parsed ICS events, got %d: %+v", len(events), events)
	}
	if events[0].Title != "Confidential Work Standup" {
		t.Fatalf("folded summary got %q, want %q", events[0].Title, "Confidential Work Standup")
	}
	// June 1 09:00 America/Chicago (CDT = UTC-5) -> 14:00Z
	wantFirst := time.Date(2026, 6, 1, 14, 0, 0, 0, time.UTC)
	if !events[0].StartAt.Equal(wantFirst) {
		t.Fatalf("first occurrence start = %s, want %s", events[0].StartAt, wantFirst)
	}
	// June 2 was excluded via EXDATE -> second occurrence should be June 3 14:00Z
	wantSecond := time.Date(2026, 6, 3, 14, 0, 0, 0, time.UTC)
	if !events[1].StartAt.Equal(wantSecond) {
		t.Fatalf("second occurrence start = %s, want %s", events[1].StartAt, wantSecond)
	}
}

func TestGoogleOAuthBidirectionalSyncGmailTriageAndICSFeed(t *testing.T) {
	h := newTestHarness(t)
	h.cfg.GoogleClientID = "test-google-client-id"
	h.cfg.GoogleClientSecret = "test-google-client-secret"
	h.cfg.GeminiAPIKey = "test-gemini-key"
	fixedNow := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	h.svc.nowFn = func() time.Time { return fixedNow }

	_, adminCookie := h.createSessionCookie(t, "admin@example.com", "Admin", "admin", RoleAdmin)
	_, contribCookie := h.createSessionCookie(t, "babysitter@example.com", "Caregiver", "member", RoleContributor)

	var (
		mu             sync.Mutex
		pushedToGoogle []map[string]any
		googleEvents   = []map[string]any{
			{
				"id":       "gcal_ext_1",
				"etag":     `"etag-1"`,
				"status":   "confirmed",
				"summary":  "Soccer Game (Google)",
				"location": "North Field",
				"start":    map[string]string{"dateTime": "2026-06-02T15:00:00Z", "timeZone": "America/Chicago"},
				"end":      map[string]string{"dateTime": "2026-06-02T16:30:00Z", "timeZone": "America/Chicago"},
			},
		}
	)

	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/token":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "ya29.mock-access",
				"refresh_token": "1//mock-refresh-secret",
				"expires_in":    3600,
			})
		case r.URL.Path == "/userinfo":
			_ = json.NewEncoder(w).Encode(map[string]any{"email": "admin@example.com"})
		case r.URL.Path == "/calendar/v3/users/me/calendarList":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{
					{"id": "family@group.calendar.google.com", "summary": "Household Shared", "primary": false, "accessRole": "owner"},
				},
			})
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/events"):
			mu.Lock()
			items := append([]map[string]any(nil), googleEvents...)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"items": items, "nextSyncToken": "sync-tok-1"})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/events"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			pushedToGoogle = append(pushedToGoogle, body)
			id := "gcal_pushed_" + string(rune('a'+len(pushedToGoogle)))
			body["id"] = id
			body["etag"] = `"etag-pushed"`
			googleEvents = append(googleEvents, body)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "etag": `"etag-pushed"`})
		case r.Method == http.MethodDelete && strings.Contains(r.URL.Path, "/events/"):
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/gmail/v1/users/me/messages":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"messages": []map[string]any{{"id": "msg_school_1"}},
			})
		case r.URL.Path == "/gmail/v1/users/me/messages/msg_school_1":
			bodyData := base64.RawURLEncoding.EncodeToString([]byte("School spring concert is June 2 from 3:30 PM to 4:30 PM UTC at Main Auditorium."))
			_ = json.NewEncoder(w).Encode(map[string]any{
				"snippet": "School spring concert reminder",
				"payload": map[string]any{
					"headers": []map[string]any{{"name": "Subject", "value": "Spring Concert Reminder"}},
					"body":    map[string]any{"data": bodyData},
				},
			})
		case strings.Contains(r.URL.Path, ":generateContent"):
			extracted, _ := json.Marshal([]map[string]any{
				{
					"title":       "Spring Concert",
					"start_at":    "2026-06-02T15:30:00Z",
					"end_at":      "2026-06-02T16:30:00Z",
					"all_day":     false,
					"location":    "Main Auditorium",
					"description": "School concert",
					"confidence":  0.94,
				},
			})
			_ = json.NewEncoder(w).Encode(map[string]any{
				"candidates": []map[string]any{
					{"content": map[string]any{"parts": []map[string]any{{"text": string(extracted)}}}},
				},
			})
		case r.URL.Path == "/m365.ics":
			w.Header().Set("Content-Type", "text/calendar")
			_, _ = w.Write([]byte("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VEVENT\r\nUID:m365-secret-1\r\nSUMMARY:Private Q2 Board Review\r\nDTSTART:20260603T140000Z\r\nDTEND:20260603T150000Z\r\nTRANSP:OPAQUE\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockServer.Close()

	h.svc.SetEndpoints(ExternalEndpoints{
		GoogleAuthURL:     mockServer.URL + "/oauth/auth",
		GoogleTokenURL:    mockServer.URL + "/token",
		GoogleUserInfoURL: mockServer.URL + "/userinfo",
		GoogleCalendarURL: mockServer.URL + "/calendar/v3",
		GmailAPIURL:       mockServer.URL + "/gmail/v1",
		GeminiAPIURL:      mockServer.URL + "/gemini",
	})

	// 1. Contributor is strictly blocked (403) from Google & ICS integration endpoints.
	for _, ep := range []string{"/api/integrations/google/start", "/api/integrations/google/status", "/api/integrations/ics-feeds"} {
		req := httptest.NewRequest(http.MethodGet, ep, nil)
		req.AddCookie(contribCookie)
		rec := httptest.NewRecorder()
		h.mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("contributor GET %s = %d, want 403", ep, rec.Code)
		}
	}

	// 2. Admin incremental OAuth start -> callback -> encrypted refresh token stored.
	reqStart := httptest.NewRequest(http.MethodGet, "/api/integrations/google/start", nil)
	reqStart.AddCookie(adminCookie)
	recStart := httptest.NewRecorder()
	h.mux.ServeHTTP(recStart, reqStart)
	if recStart.Code != http.StatusFound {
		t.Fatalf("google start = %d, want 302", recStart.Code)
	}
	loc, _ := url.Parse(recStart.Header().Get("Location"))
	state := loc.Query().Get("state")
	if !strings.Contains(loc.Query().Get("scope"), "gmail.readonly") || loc.Query().Get("access_type") != "offline" {
		t.Fatalf("unexpected google oauth params: %v", loc.Query())
	}
	var stateCookie *http.Cookie
	for _, c := range recStart.Result().Cookies() {
		if c.Name == "calendar_gint_state" {
			stateCookie = c
		}
	}
	reqCB := httptest.NewRequest(http.MethodGet, "/api/integrations/google/callback?code=authcode123&state="+url.QueryEscape(state), nil)
	reqCB.AddCookie(adminCookie)
	reqCB.AddCookie(stateCookie)
	recCB := httptest.NewRecorder()
	h.mux.ServeHTTP(recCB, reqCB)
	if recCB.Code != http.StatusSeeOther || !strings.Contains(recCB.Header().Get("Location"), "google=connected") {
		t.Fatalf("callback status=%d loc=%s", recCB.Code, recCB.Header().Get("Location"))
	}

	// Verify refresh token is encrypted at rest in store.
	gint, err := h.store.GetActiveGoogleIntegration(context.Background())
	if err != nil {
		t.Fatalf("get integration: %v", err)
	}
	if strings.Contains(gint.EncryptedRefreshToken, "mock-refresh-secret") {
		t.Fatal("refresh token must be AES-256-GCM encrypted at rest")
	}

	// Select shared calendar.
	selBody := `{"calendar_id":"family@group.calendar.google.com","calendar_name":"Household Shared","gmail_enabled":true}`
	reqSel := httptest.NewRequest(http.MethodPost, "/api/integrations/google/select", strings.NewReader(selBody))
	reqSel.AddCookie(adminCookie)
	recSel := httptest.NewRecorder()
	h.mux.ServeHTTP(recSel, reqSel)
	if recSel.Code != http.StatusOK {
		t.Fatalf("select calendar = %d", recSel.Code)
	}

	// 3. Pull Google Calendar -> imports gcal_ext_1. Second pull must skip via ETag loop prevention.
	pulled1, err := h.svc.SyncGoogleCalendar(context.Background())
	if err != nil || pulled1 != 1 {
		t.Fatalf("first pull = %d, err = %v", pulled1, err)
	}
	pulled2, err := h.svc.SyncGoogleCalendar(context.Background())
	if err != nil || pulled2 != 0 {
		t.Fatalf("second pull should skip unchanged via ETag loop prevention, got %d err=%v", pulled2, err)
	}

	// 4. Gmail AI Triage scan extracts Spring Concert with conflict warning against Soccer Game (15:00-16:30Z).
	added, err := h.svc.ScanGmailForScheduleItems(context.Background())
	if err != nil || added != 1 {
		t.Fatalf("gmail scan added=%d err=%v", added, err)
	}
	items, _ := h.store.ListTriageItems(context.Background(), TriageStatusPending)
	if len(items) != 1 || !strings.Contains(items[0].ConflictWarning, "Soccer Game") {
		t.Fatalf("expected conflict warning on triage item, got: %+v", items)
	}

	// 1-click Approve adds to local calendar AND pushes to shared Google Calendar.
	reqApp := httptest.NewRequest(http.MethodPost, "/api/calendar/triage/"+items[0].ID+"/approve", nil)
	reqApp.AddCookie(adminCookie)
	recApp := httptest.NewRecorder()
	h.mux.ServeHTTP(recApp, reqApp)
	if recApp.Code != http.StatusOK {
		t.Fatalf("approve triage = %d, body = %s", recApp.Code, recApp.Body.String())
	}

	// 5. M365 ICS Feed: stored encrypted, default busy_only masks title to custom label, pushes busy block to Google, blocks booking slots.
	feedBody, _ := json.Marshal(map[string]any{
		"name":           "Work M365",
		"label":          "Busy — Work",
		"url":            mockServer.URL + "/m365.ics",
		"privacy_mode":   "busy_only",
		"push_to_google": true,
	})
	reqFeed := httptest.NewRequest(http.MethodPost, "/api/integrations/ics-feeds", bytes.NewReader(feedBody))
	reqFeed.AddCookie(adminCookie)
	recFeed := httptest.NewRecorder()
	h.mux.ServeHTTP(recFeed, reqFeed)
	if recFeed.Code != http.StatusCreated {
		t.Fatalf("create ics feed = %d, body = %s", recFeed.Code, recFeed.Body.String())
	}
	if strings.Contains(recFeed.Body.String(), "/m365.ics") {
		t.Fatal("ICS feed response must never leak plaintext URL")
	}
	var feedResp struct {
		Feed ICSFeed `json:"feed"`
	}
	_ = json.Unmarshal(recFeed.Body.Bytes(), &feedResp)

	mirrored, err := h.svc.SyncICSFeed(context.Background(), feedResp.Feed.ID)
	if err != nil || mirrored != 1 {
		t.Fatalf("sync ics feed mirrored=%d err=%v", mirrored, err)
	}
	icsEvents, _ := h.store.ListEvents(context.Background(), EventFilter{Source: SourceM365Busy})
	if len(icsEvents) != 1 || icsEvents[0].Title != "Busy — Work" || icsEvents[0].Visibility != VisibilityBusyOnly {
		t.Fatalf("expected masked busy_only event, got %+v", icsEvents)
	}

	// Verify both the approved triage event AND the M365 busy-only block were pushed to Google Calendar.
	mu.Lock()
	pushedCount := len(pushedToGoogle)
	lastPushedTitle := ""
	if pushedCount > 0 {
		lastPushedTitle, _ = pushedToGoogle[pushedCount-1]["summary"].(string)
	}
	mu.Unlock()
	if pushedCount < 2 || lastPushedTitle != "Busy — Work" {
		t.Fatalf("expected triage + M365 busy block pushed to Google, count=%d lastTitle=%q", pushedCount, lastPushedTitle)
	}

	// Verify M365 busy block blocks public booking slots on June 3 14:00-15:00Z (9:00-10:00 CDT).
	allEv, _ := h.store.ListEvents(context.Background(), EventFilter{})
	slots := ComputeFreeSlots(
		allEv,
		time.Date(2026, 6, 3, 13, 0, 0, 0, time.UTC),
		time.Date(2026, 6, 3, 17, 0, 0, 0, time.UTC),
		30, 0, "America/Chicago", DefaultAvailability(), fixedNow,
	)
	for _, sl := range slots {
		if sl.StartAt.Before(time.Date(2026, 6, 3, 15, 0, 0, 0, time.UTC)) && time.Date(2026, 6, 3, 14, 0, 0, 0, time.UTC).Before(sl.EndAt) {
			t.Fatalf("booking slot %s-%s overlapped M365 busy block", sl.StartAt, sl.EndAt)
		}
	}
}

package domain

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPR8_ProvenanceAndPersistentMainApproval(t *testing.T) {
	h := newTestHarness(t)
	h.cfg.GoogleClientID = "test-cid"
	h.cfg.GoogleClientSecret = "test-csec"
	fixedNow := time.Date(2026, 7, 6, 12, 0, 0, 0, time.UTC) // Monday
	h.svc.nowFn = func() time.Time { return fixedNow }

	adminUser, adminCookie := h.createSessionCookie(t, "admin@example.com", "Alex Admin", "admin", RoleAdmin)
	collabUser, collabCookie := h.createSessionCookie(t, "caregiver@example.com", "Sam Caregiver", "member", RoleContributor)

	// Connect an active Google Calendar sync account with a mocked Google Calendar server
	// so we can verify push, in-place PATCH on collaborator edit, pull dedupe, and DELETE on unapprove.
	var (
		mu          sync.Mutex
		postCount   int
		patchCount  int
		deleteCount int
		lastPatched map[string]any
		gcalEvents  = map[string]map[string]any{}
	)
	mockGCal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/events"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			postCount++
			gid := "gcal_main_approved_1"
			body["id"] = gid
			body["etag"] = `"etag-v1"`
			gcalEvents[gid] = body
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"id": gid, "etag": `"etag-v1"`})
		case r.Method == http.MethodPatch && strings.Contains(r.URL.Path, "/events/"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			patchCount++
			lastPatched = body
			gid := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			body["id"] = gid
			body["etag"] = `"etag-v2"`
			gcalEvents[gid] = body
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"id": gid, "etag": `"etag-v2"`})
		case r.Method == http.MethodDelete && strings.Contains(r.URL.Path, "/events/"):
			mu.Lock()
			deleteCount++
			gid := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			delete(gcalEvents, gid)
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/events"):
			mu.Lock()
			items := make([]map[string]any, 0, len(gcalEvents))
			for _, ev := range gcalEvents {
				items = append(items, ev)
			}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockGCal.Close()
	h.svc.SetEndpoints(ExternalEndpoints{GoogleCalendarURL: mockGCal.URL + "/calendar/v3"})

	encAccess, _ := h.svc.box.Encrypt("ya29.valid-access")
	encRefresh, _ := h.svc.box.Encrypt("1//valid-refresh")
	exp := fixedNow.Add(time.Hour)
	_, err := h.store.UpsertGoogleIntegration(context.Background(), &GoogleIntegration{
		UserID:                adminUser.ID,
		GoogleEmail:           "admin@example.com",
		EncryptedAccessToken:  encAccess,
		EncryptedRefreshToken: encRefresh,
		TokenExpiry:           &exp,
		SelectedCalendarID:    "shared@group.calendar.google.com",
		SelectedCalendarName:  "Family Shared",
		SyncCalendar:          true,
		ScrapeGmail:           true,
		GmailEnabled:          true,
	})
	if err != nil {
		t.Fatalf("seed google integration: %v", err)
	}

	// 1. Collaborator creates an event on their own calendar -> starts with approved_for_main=false & provenance populated.
	createPayload := `{"title":"Evening Babysitting","location":"Home","start_at":"2026-07-07T15:00:00Z","end_at":"2026-07-07T17:00:00Z"}`
	reqCreate := httptest.NewRequest(http.MethodPost, "/api/calendar/events", strings.NewReader(createPayload))
	reqCreate.AddCookie(collabCookie)
	recCreate := httptest.NewRecorder()
	h.mux.ServeHTTP(recCreate, reqCreate)
	if recCreate.Code != http.StatusCreated {
		t.Fatalf("collaborator create = %d body=%s", recCreate.Code, recCreate.Body.String())
	}
	var createResp struct {
		Event Event `json:"event"`
	}
	_ = json.Unmarshal(recCreate.Body.Bytes(), &createResp)
	ev := createResp.Event
	if ev.CalendarID != "cal_"+collabUser.ID {
		t.Fatalf("expected collaborator calendar cal_%s, got %q", collabUser.ID, ev.CalendarID)
	}
	if ev.ApprovedForMain {
		t.Fatal("new collaborator event must start with approved_for_main=false")
	}
	if ev.CreatedByName != "Sam Caregiver" || ev.CreatedByEmail != "caregiver@example.com" || ev.CreatedByUserID != collabUser.ID {
		t.Fatalf("expected creator provenance, got name=%q email=%q uid=%q", ev.CreatedByName, ev.CreatedByEmail, ev.CreatedByUserID)
	}
	if !strings.Contains(ev.SourceCalendarName, "Sam Caregiver") {
		t.Fatalf("expected source_calendar_name to reference collaborator, got %q", ev.SourceCalendarName)
	}
	if postCount != 0 {
		t.Fatalf("unapproved collaborator event must NOT push to Google Calendar, postCount=%d", postCount)
	}

	// 2. Collaborator CANNOT self-approve (403 Forbidden).
	reqSelf := httptest.NewRequest(http.MethodPost, "/api/calendar/events/"+ev.ID+"/approve-main", strings.NewReader(`{"approved":true}`))
	reqSelf.AddCookie(collabCookie)
	recSelf := httptest.NewRecorder()
	h.mux.ServeHTTP(recSelf, reqSelf)
	if recSelf.Code != http.StatusForbidden {
		t.Fatalf("collaborator self-approve = %d, want 403", recSelf.Code)
	}

	// 3. Before approval, Main free-slots on 2026-07-07 15:00-17:00Z (10:00-12:00 CDT) are OPEN.
	reqSlotsBefore := httptest.NewRequest(http.MethodGet, "/api/calendar/free-slots?start=2026-07-07T14:00:00Z&end=2026-07-07T18:00:00Z&duration=60&tz=America/Chicago", nil)
	reqSlotsBefore.AddCookie(adminCookie)
	recSlotsBefore := httptest.NewRecorder()
	h.mux.ServeHTTP(recSlotsBefore, reqSlotsBefore)
	if !strings.Contains(recSlotsBefore.Body.String(), `"start_at":"2026-07-07T15:00:00Z"`) {
		t.Fatalf("expected 15:00Z slot free before approval, body=%s", recSlotsBefore.Body.String())
	}

	// 4. Admin approves event for Main Shared Calendar -> sets approved_for_main=true, pushes via main_google_event_id.
	reqApprove := httptest.NewRequest(http.MethodPost, "/api/calendar/events/"+ev.ID+"/approve-main", strings.NewReader(`{"approved":true}`))
	reqApprove.AddCookie(adminCookie)
	recApprove := httptest.NewRecorder()
	h.mux.ServeHTTP(recApprove, reqApprove)
	if recApprove.Code != http.StatusOK {
		t.Fatalf("admin approve = %d body=%s", recApprove.Code, recApprove.Body.String())
	}
	var appResp struct {
		Event Event `json:"event"`
	}
	_ = json.Unmarshal(recApprove.Body.Bytes(), &appResp)
	if !appResp.Event.ApprovedForMain || appResp.Event.ApprovedByName != "Alex Admin" || appResp.Event.ApprovedAt == nil {
		t.Fatalf("expected approved metadata, got %+v", appResp.Event)
	}
	if appResp.Event.CalendarID != "cal_"+collabUser.ID || appResp.Event.CreatedByName != "Sam Caregiver" {
		t.Fatalf("approval must preserve original calendar_id & created_by_name, got %+v", appResp.Event)
	}
	if appResp.Event.MainGoogleEventID != "gcal_main_approved_1" || postCount != 1 {
		t.Fatalf("expected main_google_event_id pushed once, got id=%q postCount=%d", appResp.Event.MainGoogleEventID, postCount)
	}

	// Pulling from Google Calendar now must NOT create a duplicate local event!
	pulled, err := h.svc.SyncGoogleCalendar(context.Background())
	if err != nil {
		t.Fatalf("sync google after approve: %v", err)
	}
	if pulled != 0 {
		t.Fatalf("expected 0 pulled duplicates after ETag match, got %d", pulled)
	}
	allLocal, _ := h.store.ListEvents(context.Background(), EventFilter{})
	if len(allLocal) != 1 {
		t.Fatalf("expected exactly 1 local event (no duplicate), got %d", len(allLocal))
	}

	// 5. After approval, Main Shared Calendar query (calendar_id=main) includes it AND Main free-slots blocks 15:00-17:00Z!
	reqMainList := httptest.NewRequest(http.MethodGet, "/api/calendar/events?calendar_id=main&start=2026-07-07T00:00:00Z&end=2026-07-08T00:00:00Z", nil)
	reqMainList.AddCookie(adminCookie)
	recMainList := httptest.NewRecorder()
	h.mux.ServeHTTP(recMainList, reqMainList)
	if !strings.Contains(recMainList.Body.String(), ev.ID) {
		t.Fatalf("expected approved collaborator event in calendar_id=main response: %s", recMainList.Body.String())
	}

	reqSlotsAfter := httptest.NewRequest(http.MethodGet, "/api/calendar/free-slots?start=2026-07-07T14:00:00Z&end=2026-07-07T18:00:00Z&duration=60&tz=America/Chicago", nil)
	reqSlotsAfter.AddCookie(adminCookie)
	recSlotsAfter := httptest.NewRecorder()
	h.mux.ServeHTTP(recSlotsAfter, reqSlotsAfter)
	if strings.Contains(recSlotsAfter.Body.String(), `"start_at":"2026-07-07T15:00:00Z"`) ||
		strings.Contains(recSlotsAfter.Body.String(), `"start_at":"2026-07-07T16:00:00Z"`) {
		t.Fatalf("approved collaborator event must block Main free-slots 15:00-17:00Z, body=%s", recSlotsAfter.Body.String())
	}

	// 6. CRITICAL RULE: Collaborator edits that SAME event ID (PUT) -> approved_for_main MUST remain true
	//    (no re-approval required!) AND Google Calendar event updates IN-PLACE via PATCH!
	editPayload := `{"title":"Evening Babysitting (Updated Time)","start_at":"2026-07-07T15:30:00Z","end_at":"2026-07-07T17:30:00Z"}`
	reqEdit := httptest.NewRequest(http.MethodPut, "/api/calendar/events/"+ev.ID, strings.NewReader(editPayload))
	reqEdit.AddCookie(collabCookie)
	recEdit := httptest.NewRecorder()
	h.mux.ServeHTTP(recEdit, reqEdit)
	if recEdit.Code != http.StatusOK {
		t.Fatalf("collaborator PUT edit = %d body=%s", recEdit.Code, recEdit.Body.String())
	}
	var editResp struct {
		Event Event `json:"event"`
	}
	_ = json.Unmarshal(recEdit.Body.Bytes(), &editResp)
	if !editResp.Event.ApprovedForMain {
		t.Fatal("CRITICAL: collaborator editing same event ID must preserve approved_for_main=true without re-approval")
	}
	if editResp.Event.ApprovedByName != "Alex Admin" || editResp.Event.CreatedByName != "Sam Caregiver" {
		t.Fatalf("approval/creator provenance lost on edit: %+v", editResp.Event)
	}
	mu.Lock()
	gotPatch, gotPost := patchCount, postCount
	patchedSummary, _ := lastPatched["summary"].(string)
	mu.Unlock()
	if gotPatch != 1 || gotPost != 1 || patchedSummary != "Evening Babysitting (Updated Time)" {
		t.Fatalf("expected in-place Google PATCH on collaborator edit: patchCount=%d postCount=%d summary=%q", gotPatch, gotPost, patchedSummary)
	}

	// 7. Collaborator creates a BRAND-NEW event (new ID) -> starts with approved_for_main=false.
	reqCreate2 := httptest.NewRequest(http.MethodPost, "/api/calendar/events", strings.NewReader(`{"title":"New Unapproved Shift","start_at":"2026-07-08T15:00:00Z","end_at":"2026-07-08T16:00:00Z"}`))
	reqCreate2.AddCookie(collabCookie)
	recCreate2 := httptest.NewRecorder()
	h.mux.ServeHTTP(recCreate2, reqCreate2)
	var create2Resp struct {
		Event Event `json:"event"`
	}
	_ = json.Unmarshal(recCreate2.Body.Bytes(), &create2Resp)
	if create2Resp.Event.ApprovedForMain {
		t.Fatal("brand-new collaborator event must start with approved_for_main=false")
	}

	// 8. Admin removes first event from Main -> deletes linked Google Calendar copy, keeps collaborator event intact.
	reqUnapprove := httptest.NewRequest(http.MethodPost, "/api/calendar/events/"+ev.ID+"/approve-main", strings.NewReader(`{"approved":false}`))
	reqUnapprove.AddCookie(adminCookie)
	recUnapprove := httptest.NewRecorder()
	h.mux.ServeHTTP(recUnapprove, reqUnapprove)
	if recUnapprove.Code != http.StatusOK {
		t.Fatalf("unapprove = %d body=%s", recUnapprove.Code, recUnapprove.Body.String())
	}
	afterEv, err := h.store.GetEvent(context.Background(), ev.ID)
	if err != nil || afterEv.ApprovedForMain || afterEv.MainGoogleEventID != "" {
		t.Fatalf("expected unapproved collaborator event retained locally, got %+v err=%v", afterEv, err)
	}
	if deleteCount != 1 {
		t.Fatalf("expected linked Google Calendar event deleted on unapprove, deleteCount=%d", deleteCount)
	}
}

func TestPR8_MultiGoogleAccountsIndependentTogglesAndCollaborator403(t *testing.T) {
	h := newTestHarness(t)
	h.cfg.GoogleClientID = "test-cid"
	h.cfg.GoogleClientSecret = "test-csec"
	h.cfg.GeminiAPIKey = "test-gemini-key"
	fixedNow := time.Date(2026, 7, 6, 12, 0, 0, 0, time.UTC)
	h.svc.nowFn = func() time.Time { return fixedNow }

	_, adminCookie := h.createSessionCookie(t, "admin@example.com", "Alex Admin", "admin", RoleAdmin)
	_, collabCookie := h.createSessionCookie(t, "helper@example.com", "Helper", "member", RoleContributor)

	// Mock OAuth + Gmail + Gemini serving two distinct Google accounts (acct1 & acct2).
	var (
		mu          sync.Mutex
		nextEmail   = "parent1@example.com"
		nextAccess  = "ya29.acct1"
		nextRefresh = "1//refresh-acct1"
	)
	mockGoogle := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/token":
			_ = r.ParseForm()
			if r.FormValue("grant_type") == "refresh_token" && r.FormValue("refresh_token") == "1//expired-refresh" {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "invalid_grant"})
				return
			}
			mu.Lock()
			acc, ref := nextAccess, nextRefresh
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  acc,
				"refresh_token": ref,
				"expires_in":    3600,
			})
		case r.URL.Path == "/userinfo":
			mu.Lock()
			em := nextEmail
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"email": em})
		case r.URL.Path == "/gmail/v1/users/me/messages":
			authHdr := r.Header.Get("Authorization")
			if strings.Contains(authHdr, "ya29.acct1") {
				_ = json.NewEncoder(w).Encode(map[string]any{"messages": []map[string]any{{"id": "m_acct1"}}})
			} else {
				_ = json.NewEncoder(w).Encode(map[string]any{"messages": []map[string]any{{"id": "m_acct2"}}})
			}
		case strings.HasPrefix(r.URL.Path, "/gmail/v1/users/me/messages/"):
			msgID := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			body := base64.RawURLEncoding.EncodeToString([]byte("Event from " + msgID))
			_ = json.NewEncoder(w).Encode(map[string]any{
				"snippet": "Snippet for " + msgID,
				"payload": map[string]any{
					"headers": []map[string]any{{"name": "Subject", "value": "Schedule " + msgID}},
					"body":    map[string]any{"data": body},
				},
			})
		case strings.Contains(r.URL.Path, ":generateContent"):
			var reqBody map[string]any
			_ = json.NewDecoder(r.Body).Decode(&reqBody)
			rawReq, _ := json.Marshal(reqBody)
			title := "Dentist (Parent 1)"
			if strings.Contains(string(rawReq), "m_acct2") {
				title = "Piano Recital (Parent 2)"
			}
			extracted, _ := json.Marshal([]map[string]any{
				{
					"title":      title,
					"start_at":   "2026-07-09T15:00:00Z",
					"end_at":     "2026-07-09T16:00:00Z",
					"confidence": 0.92,
				},
			})
			_ = json.NewEncoder(w).Encode(map[string]any{
				"candidates": []map[string]any{
					{"content": map[string]any{"parts": []map[string]any{{"text": string(extracted)}}}},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockGoogle.Close()
	h.svc.SetEndpoints(ExternalEndpoints{
		GoogleAuthURL:     mockGoogle.URL + "/oauth",
		GoogleTokenURL:    mockGoogle.URL + "/token",
		GoogleUserInfoURL: mockGoogle.URL + "/userinfo",
		GmailAPIURL:       mockGoogle.URL + "/gmail/v1",
		GeminiAPIURL:      mockGoogle.URL + "/gemini",
	})

	connectAccount := func(email, access, refresh string) {
		mu.Lock()
		nextEmail, nextAccess, nextRefresh = email, access, refresh
		mu.Unlock()

		reqStart := httptest.NewRequest(http.MethodGet, "/api/integrations/google/start?return_to=/import?tab=gmail", nil)
		reqStart.AddCookie(adminCookie)
		recStart := httptest.NewRecorder()
		h.mux.ServeHTTP(recStart, reqStart)
		loc, _ := url.Parse(recStart.Header().Get("Location"))
		state := loc.Query().Get("state")
		var stateCookie *http.Cookie
		for _, c := range recStart.Result().Cookies() {
			if c.Name == "calendar_gint_state" {
				stateCookie = c
			}
		}
		reqCB := httptest.NewRequest(http.MethodGet, "/api/integrations/google/callback?code=c1&state="+url.QueryEscape(state), nil)
		reqCB.AddCookie(adminCookie)
		reqCB.AddCookie(stateCookie)
		recCB := httptest.NewRecorder()
		h.mux.ServeHTTP(recCB, reqCB)
		if recCB.Code != http.StatusSeeOther || !strings.Contains(recCB.Header().Get("Location"), "/import?tab=gmail&google=connected") {
			t.Fatalf("connect %s failed: status=%d loc=%s", email, recCB.Code, recCB.Header().Get("Location"))
		}
	}

	// Connect BOTH Google accounts under the same OAuth client!
	connectAccount("parent1@example.com", "ya29.acct1", "1//refresh-acct1")
	connectAccount("parent2@example.com", "ya29.acct2", "1//refresh-acct2")

	// Verify status returns 2 distinct accounts: acct1 has sync_calendar=true, acct2 has sync_calendar=false, both scrape_gmail=true.
	reqStatus := httptest.NewRequest(http.MethodGet, "/api/integrations/google/status", nil)
	reqStatus.AddCookie(adminCookie)
	recStatus := httptest.NewRecorder()
	h.mux.ServeHTTP(recStatus, reqStatus)
	var statusResp struct {
		Connected bool                `json:"connected"`
		Accounts  []GoogleIntegration `json:"accounts"`
	}
	_ = json.Unmarshal(recStatus.Body.Bytes(), &statusResp)
	if !statusResp.Connected || len(statusResp.Accounts) != 2 {
		t.Fatalf("expected 2 connected Google accounts, got %+v", statusResp)
	}
	var acct1, acct2 GoogleIntegration
	for _, a := range statusResp.Accounts {
		if a.GoogleEmail == "parent1@example.com" {
			acct1 = a
		} else {
			acct2 = a
		}
	}
	if !acct1.SyncCalendar || acct2.SyncCalendar {
		t.Fatalf("expected only first account sync_calendar=true initially: acct1=%v acct2=%v", acct1.SyncCalendar, acct2.SyncCalendar)
	}
	if acct1.ScrapeGmail || acct2.ScrapeGmail {
		t.Fatalf("PR #9 rule: scrape_gmail must default to false on connect: acct1=%v acct2=%v", acct1.ScrapeGmail, acct2.ScrapeGmail)
	}

	// Independently switch sync_calendar to acct2 and opt-in scrape_gmail on acct2 ONLY.
	reqPatch1 := httptest.NewRequest(http.MethodPatch, "/api/integrations/google/accounts/"+acct1.ID, strings.NewReader(`{"scrape_gmail":false}`))
	reqPatch1.AddCookie(adminCookie)
	recPatch1 := httptest.NewRecorder()
	h.mux.ServeHTTP(recPatch1, reqPatch1)
	if recPatch1.Code != http.StatusOK {
		t.Fatalf("patch acct1 = %d", recPatch1.Code)
	}
	reqPatch2 := httptest.NewRequest(http.MethodPatch, "/api/integrations/google/accounts/"+acct2.ID, strings.NewReader(`{"sync_calendar":true,"sync_mode":"bidirectional_sync","scrape_gmail":true,"calendar_id":"shared2@group.calendar.google.com","calendar_name":"Shared 2"}`))
	reqPatch2.AddCookie(adminCookie)
	recPatch2 := httptest.NewRecorder()
	h.mux.ServeHTTP(recPatch2, reqPatch2)
	if recPatch2.Code != http.StatusOK {
		t.Fatalf("patch acct2 = %d", recPatch2.Code)
	}

	g1, _ := h.store.GetGoogleIntegration(context.Background(), acct1.ID)
	g2, _ := h.store.GetGoogleIntegration(context.Background(), acct2.ID)
	if g1.SyncCalendar || g1.ScrapeGmail || !g2.SyncCalendar || !g2.ScrapeGmail {
		t.Fatalf("independent toggles mismatch: g1(sync=%v,gmail=%v) g2(sync=%v,gmail=%v)", g1.SyncCalendar, g1.ScrapeGmail, g2.SyncCalendar, g2.ScrapeGmail)
	}

	// Scan Gmail now -> should ONLY scan acct2 (since acct1 has scrape_gmail=false).
	added, err := h.svc.ScanGmailForScheduleItems(context.Background())
	if err != nil || added != 1 {
		t.Fatalf("gmail scan with acct1 disabled = %d err=%v", added, err)
	}
	items, _ := h.store.ListTriageItems(context.Background(), TriageStatusPending)
	if len(items) != 1 || items[0].Title != "Piano Recital (Parent 2)" {
		t.Fatalf("expected only Parent 2 triage item, got %+v", items)
	}

	// Re-enable scrape_gmail on acct1 with an expired token -> marks acct1 needs_reconnect=true cleanly!
	expired := fixedNow.Add(-time.Hour)
	encBadRef, _ := h.svc.box.Encrypt("1//expired-refresh")
	g1.ScrapeGmail = true
	g1.GmailEnabled = true
	g1.TokenExpiry = &expired
	g1.EncryptedRefreshToken = encBadRef
	_, _ = h.store.UpsertGoogleIntegration(context.Background(), g1)

	_, _ = h.svc.ScanGmailForScheduleItems(context.Background())
	g1After, _ := h.store.GetGoogleIntegration(context.Background(), acct1.ID)
	if !g1After.NeedsReconnect {
		t.Fatalf("expected acct1 needs_reconnect=true after invalid_grant refresh, got %+v", g1After)
	}

	// Collaborators strictly get 403 on ALL Gmail scraping, Google account, External Calendar, and approve-main endpoints!
	forbiddenChecks := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/calendar/triage", ""},
		{http.MethodPost, "/api/calendar/triage/scan", ""},
		{http.MethodGet, "/api/integrations/google/status", ""},
		{http.MethodGet, "/api/integrations/google/start", ""},
		{http.MethodGet, "/api/integrations/google/calendars", ""},
		{http.MethodPatch, "/api/integrations/google/accounts/" + acct1.ID, `{"scrape_gmail":false}`},
		{http.MethodDelete, "/api/integrations/google/accounts/" + acct1.ID, ""},
		{http.MethodGet, "/api/integrations/ics-feeds", ""},
		{http.MethodPost, "/api/integrations/ics-feeds", `{"name":"x","url":"https://example.com/a.ics"}`},
		{http.MethodPost, "/api/calendar/events/evt_any/approve-main", `{"approved":true}`},
	}
	for _, tc := range forbiddenChecks {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.AddCookie(collabCookie)
		rec := httptest.NewRecorder()
		h.mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("collaborator %s %s = %d, want 403", tc.method, tc.path, rec.Code)
		}
	}
}

func TestMigration0009Hygiene(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "db", "migrations", "0009_provenance_and_main_approval.sql"))
	if err != nil {
		t.Fatalf("read migration 0009: %v", err)
	}
	sql := string(raw)
	required := []string{
		"created_by_user_id",
		"created_by_name",
		"created_by_email",
		"approved_for_main",
		"approved_by_user_id",
		"approved_by_name",
		"approved_at",
		"main_google_event_id",
		"sync_calendar",
		"scrape_gmail",
		"needs_reconnect",
		"COMMENT ON COLUMN",
		"GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA calendar TO calendar_app, calendar_worker",
		"REVOKE ALL ON calendar.google_integrations FROM PUBLIC, calendar_explorer, calendar_readonly",
		"REVOKE ALL ON calendar.ics_feeds FROM PUBLIC, calendar_explorer, calendar_readonly",
	}
	for _, needle := range required {
		if !strings.Contains(sql, needle) {
			t.Fatalf("migration 0009 missing required clause: %q", needle)
		}
	}
}

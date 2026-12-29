package domain

import (
	"bytes"
	"context"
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

func TestPR9_SyncVsImportAndPerUserGoogleSubCalendar(t *testing.T) {
	h := newTestHarness(t)
	h.cfg.GoogleClientID = "test-cid"
	h.cfg.GoogleClientSecret = "test-csec"
	fixedNow := time.Date(2026, 8, 3, 12, 0, 0, 0, time.UTC) // Monday
	h.svc.nowFn = func() time.Time { return fixedNow }

	_, adminCookie := h.createSessionCookie(t, "admin@example.com", "Alex Admin", "admin", RoleAdmin)

	var (
		mu                   sync.Mutex
		createdSubCalendars  []map[string]any
		pushedByCalendarID   = map[string][]map[string]any{}
		icsWriteAttempted    bool
	)
	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/token":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "ya29.sync-access",
				"refresh_token": "1//sync-refresh",
				"expires_in":    3600,
			})
		case r.URL.Path == "/userinfo":
			_ = json.NewEncoder(w).Encode(map[string]any{"email": "shared-sync@example.com"})
		case r.Method == http.MethodPost && r.URL.Path == "/calendar/v3/calendars":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			createdSubCalendars = append(createdSubCalendars, body)
			mu.Unlock()
			summary, _ := body["summary"].(string)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":      "subcal_jordan_123@group.calendar.google.com",
				"summary": summary,
			})
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/calendar/v3/calendars/") && strings.HasSuffix(r.URL.Path, "/events"):
			trimmed := strings.TrimPrefix(r.URL.Path, "/calendar/v3/calendars/")
			calID, _ := url.PathUnescape(strings.TrimSuffix(trimmed, "/events"))
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			pushedByCalendarID[calID] = append(pushedByCalendarID[calID], body)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":   "gcal_mirror_evt_1",
				"etag": `"etag-mirror-1"`,
			})
		case r.Method == http.MethodDelete && strings.Contains(r.URL.Path, "/events/"):
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/work-m365.ics":
			if r.Method != http.MethodGet {
				mu.Lock()
				icsWriteAttempted = true
				mu.Unlock()
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			w.Header().Set("Content-Type", "text/calendar")
			_, _ = w.Write([]byte("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VEVENT\r\nUID:m365-jordan-1\r\nSUMMARY:Confidential Design Review\r\nDTSTART:20260804T150000Z\r\nDTEND:20260804T160000Z\r\nTRANSP:OPAQUE\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockServer.Close()

	h.svc.SetEndpoints(ExternalEndpoints{
		GoogleAuthURL:     mockServer.URL + "/oauth",
		GoogleTokenURL:    mockServer.URL + "/token",
		GoogleUserInfoURL: mockServer.URL + "/userinfo",
		GoogleCalendarURL: mockServer.URL + "/calendar/v3",
	})

	// 1. Connect primary Sync Google account via OAuth -> MUST default scrape_gmail=false and sync_mode=bidirectional_sync!
	reqStart := httptest.NewRequest(http.MethodGet, "/api/integrations/google/start?return_to=/import?tab=external", nil)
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
	if recCB.Code != http.StatusSeeOther {
		t.Fatalf("oauth callback status=%d", recCB.Code)
	}

	gSync, err := h.store.GetActiveGoogleIntegration(context.Background())
	if err != nil {
		t.Fatalf("get active google integration: %v", err)
	}
	if !gSync.SyncCalendar || gSync.SyncMode != SyncModeBidirectional {
		t.Fatalf("expected Sync Calendar bidirectional_sync, got sync=%v mode=%q", gSync.SyncCalendar, gSync.SyncMode)
	}
	if gSync.ScrapeGmail || gSync.GmailEnabled {
		t.Fatalf("Sync Calendar MUST NOT force Gmail scraping (scrape_gmail must default false), got scrape=%v gmail=%v", gSync.ScrapeGmail, gSync.GmailEnabled)
	}

	// 2. Create a Managed User with NO email (only Display Name + Color + Role).
	reqUser := httptest.NewRequest(http.MethodPost, "/api/calendar/collaborators", strings.NewReader(`{
		"display_name": "Jordan Kid",
		"color": "#16a34a",
		"domain_role": "contributor",
		"main_calendar_access": "availability_only",
		"mirror_to_google": true,
		"blocks_booking": true
	}`))
	reqUser.AddCookie(adminCookie)
	recUser := httptest.NewRecorder()
	h.mux.ServeHTTP(recUser, reqUser)
	if recUser.Code != http.StatusCreated {
		t.Fatalf("create managed user without email = %d body=%s", recUser.Code, recUser.Body.String())
	}
	var userResp struct {
		User     Profile  `json:"user"`
		Calendar Calendar `json:"calendar"`
	}
	_ = json.Unmarshal(recUser.Body.Bytes(), &userResp)
	if userResp.User.Email != "" || userResp.User.DisplayName != "Jordan Kid" {
		t.Fatalf("expected managed user with blank email, got %+v", userResp.User)
	}
	if userResp.Calendar.ID != "cal_"+userResp.User.UserID {
		t.Fatalf("expected personal calendar cal_%s, got %+v", userResp.User.UserID, userResp.Calendar)
	}

	// 3. Add a one-way M365 Import Calendar scoped directly to Jordan's personal calendar (privacy_mode=busy_only).
	feedBody, _ := json.Marshal(map[string]any{
		"name":               "Jordan Work M365",
		"label":              "Busy — Jordan Work",
		"url":                mockServer.URL + "/work-m365.ics",
		"target_calendar_id": userResp.Calendar.ID,
		"privacy_mode":       "busy_only",
		"mirror_to_google":   true,
		"blocks_booking":     true,
	})
	reqFeed := httptest.NewRequest(http.MethodPost, "/api/integrations/ics-feeds", bytes.NewReader(feedBody))
	reqFeed.AddCookie(adminCookie)
	recFeed := httptest.NewRecorder()
	h.mux.ServeHTTP(recFeed, reqFeed)
	if recFeed.Code != http.StatusCreated {
		t.Fatalf("create user-scoped import calendar = %d body=%s", recFeed.Code, recFeed.Body.String())
	}
	var feedResp struct {
		Feed ICSFeed `json:"feed"`
	}
	_ = json.Unmarshal(recFeed.Body.Bytes(), &feedResp)
	if feedResp.Feed.SyncMode != SyncModeOneWayImport || feedResp.Feed.TargetCalendarID != userResp.Calendar.ID {
		t.Fatalf("unexpected feed config: %+v", feedResp.Feed)
	}

	// 4. Sync the one-way Import Calendar -> auto-provisions Jordan's dedicated secondary Google sub-calendar
	//    and pushes ONLY to that secondary sub-calendar (NEVER to Main Shared Google Calendar)!
	mirrored, err := h.svc.SyncICSFeed(context.Background(), feedResp.Feed.ID)
	if err != nil || mirrored != 1 {
		t.Fatalf("sync user ICS feed = %d err=%v", mirrored, err)
	}
	mu.Lock()
	subCount := len(createdSubCalendars)
	subSummary := ""
	if subCount > 0 {
		subSummary, _ = createdSubCalendars[0]["summary"].(string)
	}
	mainPushes := len(pushedByCalendarID[gSync.SelectedCalendarID])
	subPushes := pushedByCalendarID["subcal_jordan_123@group.calendar.google.com"]
	wroteICS := icsWriteAttempted
	mu.Unlock()

	if wroteICS {
		t.Fatal("one-way Import Calendar must NEVER write back to source ICS")
	}
	if subCount != 1 || subSummary != "Jordan Kid (Calendar)" {
		t.Fatalf("expected auto-provisioned sub-calendar 'Jordan Kid (Calendar)', got count=%d summary=%q", subCount, subSummary)
	}
	if mainPushes != 0 {
		t.Fatalf("user-scoped import event must NOT push to Main Shared Google Calendar, mainPushes=%d", mainPushes)
	}
	if len(subPushes) != 1 || subPushes[0]["summary"] != "Busy — Jordan Work" {
		t.Fatalf("expected busy_only push into dedicated secondary Google sub-calendar, got %+v", subPushes)
	}

	// Verify calendar.calendars persisted google_mirror_calendar_id and calendar.events persisted google_mirror_event_id.
	updatedCal, _ := h.store.GetCalendar(context.Background(), userResp.Calendar.ID)
	if updatedCal.GoogleMirrorCalendarID != "subcal_jordan_123@group.calendar.google.com" {
		t.Fatalf("expected google_mirror_calendar_id saved on calendar, got %+v", updatedCal)
	}
	evs, _ := h.store.ListEvents(context.Background(), EventFilter{CalendarID: userResp.Calendar.ID})
	if len(evs) != 1 || evs[0].GoogleMirrorEventID != "gcal_mirror_evt_1" || evs[0].GoogleMirrorCalendarID != "subcal_jordan_123@group.calendar.google.com" {
		t.Fatalf("expected google_mirror_event_id saved on event, got %+v", evs)
	}

	// 5. Verify blocks_booking=true blocks Main free-slots on 2026-08-04 15:00-16:00Z, and toggling blocks_booking=false opens it!
	reqSlotsBlocked := httptest.NewRequest(http.MethodGet, "/api/calendar/free-slots?start=2026-08-04T14:00:00Z&end=2026-08-04T17:00:00Z&duration=60&tz=America/Chicago", nil)
	reqSlotsBlocked.AddCookie(adminCookie)
	recSlotsBlocked := httptest.NewRecorder()
	h.mux.ServeHTTP(recSlotsBlocked, reqSlotsBlocked)
	if strings.Contains(recSlotsBlocked.Body.String(), `"start_at":"2026-08-04T15:00:00Z"`) {
		t.Fatalf("blocking Import Calendar must block booking slot 15:00Z, body=%s", recSlotsBlocked.Body.String())
	}

	reqUnblock := httptest.NewRequest(http.MethodPatch, "/api/integrations/ics-feeds/"+feedResp.Feed.ID, strings.NewReader(`{"blocks_booking":false}`))
	reqUnblock.AddCookie(adminCookie)
	recUnblock := httptest.NewRecorder()
	h.mux.ServeHTTP(recUnblock, reqUnblock)
	if recUnblock.Code != http.StatusOK {
		t.Fatalf("patch feed blocks_booking=false = %d", recUnblock.Code)
	}

	reqSlotsOpen := httptest.NewRequest(http.MethodGet, "/api/calendar/free-slots?start=2026-08-04T14:00:00Z&end=2026-08-04T17:00:00Z&duration=60&tz=America/Chicago", nil)
	reqSlotsOpen.AddCookie(adminCookie)
	recSlotsOpen := httptest.NewRecorder()
	h.mux.ServeHTTP(recSlotsOpen, reqSlotsOpen)
	if !strings.Contains(recSlotsOpen.Body.String(), `"start_at":"2026-08-04T15:00:00Z"`) {
		t.Fatalf("expected 15:00Z slot open once blocks_booking=false, body=%s", recSlotsOpen.Body.String())
	}
}

func TestPR9_ManagedUserNoEmailThenLinkEmailAndSendInvite(t *testing.T) {
	h := newTestHarness(t)
	_, adminCookie := h.createSessionCookie(t, "admin@example.com", "Alex Admin", "admin", RoleAdmin)

	// 1. Create managed user with NO email.
	reqCreate := httptest.NewRequest(http.MethodPost, "/api/calendar/collaborators", strings.NewReader(`{
		"display_name": "Casey Helper",
		"color": "#0284c7",
		"domain_role": "contributor",
		"main_calendar_access": "titles_only"
	}`))
	reqCreate.AddCookie(adminCookie)
	recCreate := httptest.NewRecorder()
	h.mux.ServeHTTP(recCreate, reqCreate)
	if recCreate.Code != http.StatusCreated {
		t.Fatalf("create no-email user = %d body=%s", recCreate.Code, recCreate.Body.String())
	}
	var createResp struct {
		User Profile `json:"user"`
	}
	_ = json.Unmarshal(recCreate.Body.Bytes(), &createResp)
	uid := createResp.User.UserID
	if createResp.User.Email != "" {
		t.Fatalf("expected blank email, got %q", createResp.User.Email)
	}

	// 2. Sending invite before linking an email must return 400.
	reqInvEarly := httptest.NewRequest(http.MethodPost, "/api/calendar/collaborators/"+uid+"/send-invite", nil)
	reqInvEarly.AddCookie(adminCookie)
	recInvEarly := httptest.NewRecorder()
	h.mux.ServeHTTP(recInvEarly, reqInvEarly)
	if recInvEarly.Code != http.StatusBadRequest {
		t.Fatalf("send-invite without email = %d, want 400", recInvEarly.Code)
	}

	// 3. Link email + phone later via PATCH.
	reqLink := httptest.NewRequest(http.MethodPatch, "/api/calendar/collaborators/"+uid, strings.NewReader(`{
		"email": "casey@example.com",
		"phone": "+15550100"
	}`))
	reqLink.AddCookie(adminCookie)
	recLink := httptest.NewRecorder()
	h.mux.ServeHTTP(recLink, reqLink)
	if recLink.Code != http.StatusOK {
		t.Fatalf("link email = %d body=%s", recLink.Code, recLink.Body.String())
	}
	updated, err := h.store.GetProfileByUserID(context.Background(), uid)
	if err != nil || updated.Email != "casey@example.com" || updated.Phone != "+15550100" {
		t.Fatalf("expected linked email & phone, got %+v err=%v", updated, err)
	}

	// 4. Send login / invite link succeeds and allowlists email!
	reqInv := httptest.NewRequest(http.MethodPost, "/api/calendar/collaborators/"+uid+"/send-invite", nil)
	reqInv.AddCookie(adminCookie)
	recInv := httptest.NewRecorder()
	h.mux.ServeHTTP(recInv, reqInv)
	if recInv.Code != http.StatusOK {
		t.Fatalf("send-invite = %d body=%s", recInv.Code, recInv.Body.String())
	}
	if _, ok := h.cfg.AllowedEmails["casey@example.com"]; !ok {
		t.Fatal("linked email must be added to cfg.AllowedEmails")
	}
}

func TestPR9_AdminSwitchToUserActAsAndNonAdmin403(t *testing.T) {
	h := newTestHarness(t)
	_, adminCookie := h.createSessionCookie(t, "admin@example.com", "Alex Admin", "admin", RoleAdmin)
	_, memberCookie := h.createSessionCookie(t, "member@example.com", "Morgan Member", "member", RoleMember)
	_, collabCookie := h.createSessionCookie(t, "collab@example.com", "Sam Collab", "member", RoleContributor)

	// Create managed user (no email!) to act as.
	reqU := httptest.NewRequest(http.MethodPost, "/api/calendar/collaborators", strings.NewReader(`{"display_name":"Taylor Kid","color":"#f59e0b"}`))
	reqU.AddCookie(adminCookie)
	recU := httptest.NewRecorder()
	h.mux.ServeHTTP(recU, reqU)
	var uResp struct {
		User     Profile  `json:"user"`
		Calendar Calendar `json:"calendar"`
	}
	_ = json.Unmarshal(recU.Body.Bytes(), &uResp)
	targetUID := uResp.User.UserID
	targetCalID := uResp.Calendar.ID

	// 1. STRICT SECURITY: Non-admins (both member AND contributor) sending X-Act-As-User ALWAYS get 403 Forbidden!
	for _, tc := range []struct {
		who    string
		cookie *http.Cookie
		method string
		path   string
		body   string
	}{
		{"member", memberCookie, http.MethodGet, "/api/calendar/me", ""},
		{"member", memberCookie, http.MethodGet, "/api/calendar/events", ""},
		{"member", memberCookie, http.MethodPost, "/api/calendar/events", `{"title":"Hack","start_at":"2026-08-05T15:00:00Z","end_at":"2026-08-05T16:00:00Z"}`},
		{"collaborator", collabCookie, http.MethodGet, "/api/calendar/me", ""},
		{"collaborator", collabCookie, http.MethodGet, "/api/calendar/calendars", ""},
		{"collaborator", collabCookie, http.MethodPost, "/api/calendar/import/commit", `{"items":[{"title":"Hack","start_at":"2026-08-05T15:00:00Z","end_at":"2026-08-05T16:00:00Z"}]}`},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.AddCookie(tc.cookie)
		req.Header.Set("X-Act-As-User", targetUID)
		rec := httptest.NewRecorder()
		h.mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s sending X-Act-As-User on %s %s = %d, want 403", tc.who, tc.method, tc.path, rec.Code)
		}
	}

	// 2. Real Admin sending X-Act-As-User sees acting_as=true in /api/calendar/me.
	reqMe := httptest.NewRequest(http.MethodGet, "/api/calendar/me", nil)
	reqMe.AddCookie(adminCookie)
	reqMe.Header.Set("X-Act-As-User", targetUID)
	recMe := httptest.NewRecorder()
	h.mux.ServeHTTP(recMe, reqMe)
	if recMe.Code != http.StatusOK {
		t.Fatalf("admin act-as /api/calendar/me = %d body=%s", recMe.Code, recMe.Body.String())
	}
	var meResp struct {
		ActingAs      bool   `json:"acting_as"`
		RealIsAdmin   bool   `json:"real_is_admin"`
		OwnCalendarID string `json:"own_calendar_id"`
	}
	_ = json.Unmarshal(recMe.Body.Bytes(), &meResp)
	if !meResp.ActingAs || !meResp.RealIsAdmin || meResp.OwnCalendarID != targetCalID {
		t.Fatalf("unexpected act-as me response: %+v", meResp)
	}

	// 3. Admin creates an event while acting as Taylor Kid -> saves to Taylor's calendar with audit provenance "Alex Admin (for Taylor Kid)"!
	reqEv := httptest.NewRequest(http.MethodPost, "/api/calendar/events", strings.NewReader(`{
		"title": "Soccer Practice",
		"start_at": "2026-08-05T15:00:00Z",
		"end_at": "2026-08-05T16:30:00Z"
	}`))
	reqEv.AddCookie(adminCookie)
	reqEv.Header.Set("X-Act-As-User", targetUID)
	recEv := httptest.NewRecorder()
	h.mux.ServeHTTP(recEv, reqEv)
	if recEv.Code != http.StatusCreated {
		t.Fatalf("admin act-as create event = %d body=%s", recEv.Code, recEv.Body.String())
	}
	var evResp struct {
		Event Event `json:"event"`
	}
	_ = json.Unmarshal(recEv.Body.Bytes(), &evResp)
	if evResp.Event.CalendarID != targetCalID || evResp.Event.OwnerUserID != targetUID {
		t.Fatalf("expected event on Taylor's calendar %s, got cal=%s owner=%s", targetCalID, evResp.Event.CalendarID, evResp.Event.OwnerUserID)
	}
	if evResp.Event.CreatedByName != "Alex Admin (for Taylor Kid)" {
		t.Fatalf("expected audit provenance 'Alex Admin (for Taylor Kid)', got %q", evResp.Event.CreatedByName)
	}

	// 4. Admin commits AI screenshot import while acting as Taylor Kid -> scoped to Taylor's calendar with audit provenance!
	reqImp := httptest.NewRequest(http.MethodPost, "/api/calendar/import/commit", strings.NewReader(`{
		"items": [{"title":"Band Rehearsal","start_at":"2026-08-06T17:00:00Z","end_at":"2026-08-06T18:00:00Z"}]
	}`))
	reqImp.AddCookie(adminCookie)
	reqImp.Header.Set("X-Act-As-User", targetUID)
	recImp := httptest.NewRecorder()
	h.mux.ServeHTTP(recImp, reqImp)
	if recImp.Code != http.StatusCreated {
		t.Fatalf("admin act-as import commit = %d body=%s", recImp.Code, recImp.Body.String())
	}
	var impResp struct {
		CalendarID string  `json:"calendar_id"`
		Events     []Event `json:"events"`
	}
	_ = json.Unmarshal(recImp.Body.Bytes(), &impResp)
	if impResp.CalendarID != targetCalID || len(impResp.Events) != 1 || impResp.Events[0].CreatedByName != "Alex Admin (for Taylor Kid)" {
		t.Fatalf("unexpected act-as screenshot import result: %+v", impResp)
	}

	// 5. Admin adds an Import Calendar while acting as Taylor Kid -> automatically scopes to Taylor's calendar!
	reqFeed := httptest.NewRequest(http.MethodPost, "/api/integrations/ics-feeds", strings.NewReader(`{
		"name": "Taylor School ICS",
		"url": "https://example.com/taylor.ics"
	}`))
	reqFeed.AddCookie(adminCookie)
	reqFeed.Header.Set("X-Act-As-User", targetUID)
	recFeed := httptest.NewRecorder()
	h.mux.ServeHTTP(recFeed, reqFeed)
	if recFeed.Code != http.StatusCreated {
		t.Fatalf("admin act-as create ICS feed = %d body=%s", recFeed.Code, recFeed.Body.String())
	}
	var fResp struct {
		Feed ICSFeed `json:"feed"`
	}
	_ = json.Unmarshal(recFeed.Body.Bytes(), &fResp)
	if fResp.Feed.TargetCalendarID != targetCalID || fResp.Feed.OwnerProfileID != targetUID {
		t.Fatalf("expected ICS feed scoped to Taylor's calendar %s, got %+v", targetCalID, fResp.Feed)
	}
}

func TestMigration0010Hygiene(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "db", "migrations", "0010_sync_vs_import_managed_users.sql"))
	if err != nil {
		t.Fatalf("read migration 0010: %v", err)
	}
	sql := string(raw)
	required := []string{
		"ALTER COLUMN email DROP NOT NULL",
		"phone",
		"owner_profile_id",
		"calendar_kind",
		"sync_main",
		"user_personal",
		"import_feed",
		"google_mirror_calendar_id",
		"mirror_to_google",
		"blocks_booking",
		"sync_mode",
		"bidirectional_sync",
		"one_way_import",
		"google_mirror_event_id",
		"COMMENT ON COLUMN",
		"GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA calendar TO calendar_app, calendar_worker",
		"REVOKE ALL ON calendar.google_integrations FROM PUBLIC, calendar_explorer, calendar_readonly",
		"REVOKE ALL ON calendar.ics_feeds FROM PUBLIC, calendar_explorer, calendar_readonly",
	}
	for _, needle := range required {
		if !strings.Contains(sql, needle) {
			t.Fatalf("migration 0010 missing required clause: %q", needle)
		}
	}
}

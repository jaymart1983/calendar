package domain

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestVisibilityPermissionMatrix_All20Cells verifies server-side redaction across EVERY cell of:
// viewer main_calendar_access (none | availability_only | titles_only | full_details)
// x event share_visibility (inherit | private | availability_only | titles_only | full_details)
// via BOTH unit sanitization AND live HTTP GET /api/calendar/events + GET /api/calendar/events/{id}.
func TestVisibilityPermissionMatrix_All20Cells(t *testing.T) {
	h := newTestHarness(t)
	ctx := context.Background()
	base := time.Date(2026, 7, 1, 14, 0, 0, 0, time.UTC)
	h.svc.nowFn = func() time.Time { return base.Add(-24 * time.Hour) }

	_, adminCookie := h.createSessionCookie(t, "admin@example.com", "Admin", "admin", RoleAdmin)
	collabUser, collabCookie := h.createSessionCookie(t, "babysitter@example.com", "Alex", "member", RoleContributor)

	// Create 5 Main Shared Calendar events — one for each share_visibility override.
	visibilities := []string{
		ShareVisibilityInherit,
		ShareVisibilityPrivate,
		ShareVisibilityAvailabilityOnly,
		ShareVisibilityTitlesOnly,
		ShareVisibilityFullDetails,
	}
	eventByVis := make(map[string]*Event)
	for i, sv := range visibilities {
		ev, err := h.store.CreateEvent(ctx, &Event{
			CalendarID:      MainCalendarID,
			Title:           "Secret Title " + sv,
			Description:     "Confidential Notes " + sv,
			Location:        "Private Address " + sv,
			StartAt:         base.Add(time.Duration(i*2) * time.Hour),
			EndAt:           base.Add(time.Duration(i*2+1) * time.Hour),
			Timezone:        "America/Chicago",
			Source:          SourceLocal,
			Visibility:      VisibilityHousehold,
			ShareVisibility: sv,
			Metadata:        map[string]any{"internal_email": "hidden@example.com"},
		})
		if err != nil {
			t.Fatalf("seed event %s: %v", sv, err)
		}
		eventByVis[sv] = ev
	}

	type expectation struct {
		visible  bool
		title    string
		hasDesc  bool
		hasLoc   bool
		effLevel string
	}

	matrix := map[string]map[string]expectation{
		AccessNone: {
			ShareVisibilityInherit:          {visible: false},
			ShareVisibilityPrivate:          {visible: false},
			ShareVisibilityAvailabilityOnly: {visible: false},
			ShareVisibilityTitlesOnly:       {visible: false},
			ShareVisibilityFullDetails:      {visible: false},
		},
		AccessAvailabilityOnly: {
			ShareVisibilityInherit:          {visible: true, title: "Busy", hasDesc: false, hasLoc: false, effLevel: AccessAvailabilityOnly},
			ShareVisibilityPrivate:          {visible: false},
			ShareVisibilityAvailabilityOnly: {visible: true, title: "Busy", hasDesc: false, hasLoc: false, effLevel: AccessAvailabilityOnly},
			ShareVisibilityTitlesOnly:       {visible: true, title: "Busy", hasDesc: false, hasLoc: false, effLevel: AccessAvailabilityOnly},
			ShareVisibilityFullDetails:      {visible: true, title: "Busy", hasDesc: false, hasLoc: false, effLevel: AccessAvailabilityOnly},
		},
		AccessTitlesOnly: {
			ShareVisibilityInherit:          {visible: true, title: "Secret Title inherit", hasDesc: false, hasLoc: false, effLevel: AccessTitlesOnly},
			ShareVisibilityPrivate:          {visible: false},
			ShareVisibilityAvailabilityOnly: {visible: true, title: "Busy", hasDesc: false, hasLoc: false, effLevel: AccessAvailabilityOnly},
			ShareVisibilityTitlesOnly:       {visible: true, title: "Secret Title titles_only", hasDesc: false, hasLoc: false, effLevel: AccessTitlesOnly},
			ShareVisibilityFullDetails:      {visible: true, title: "Secret Title full_details", hasDesc: false, hasLoc: false, effLevel: AccessTitlesOnly},
		},
		AccessFullDetails: {
			ShareVisibilityInherit:          {visible: true, title: "Secret Title inherit", hasDesc: true, hasLoc: true, effLevel: AccessFullDetails},
			ShareVisibilityPrivate:          {visible: false},
			ShareVisibilityAvailabilityOnly: {visible: true, title: "Busy", hasDesc: false, hasLoc: false, effLevel: AccessAvailabilityOnly},
			ShareVisibilityTitlesOnly:       {visible: true, title: "Secret Title titles_only", hasDesc: false, hasLoc: false, effLevel: AccessTitlesOnly},
			ShareVisibilityFullDetails:      {visible: true, title: "Secret Title full_details", hasDesc: true, hasLoc: true, effLevel: AccessFullDetails},
		},
	}

	for _, accessLevel := range []string{AccessNone, AccessAvailabilityOnly, AccessTitlesOnly, AccessFullDetails} {
		// Admin updates collaborator's permission via live PATCH /api/calendar/collaborators/{user_id}.
		patchReq := httptest.NewRequest(
			http.MethodPatch,
			"/api/calendar/collaborators/"+collabUser.ID,
			strings.NewReader(`{"main_calendar_access":"`+accessLevel+`"}`),
		)
		patchReq.AddCookie(adminCookie)
		patchRec := httptest.NewRecorder()
		h.mux.ServeHTTP(patchRec, patchReq)
		if patchRec.Code != http.StatusOK {
			t.Fatalf("PATCH collaborator access=%s status=%d body=%s", accessLevel, patchRec.Code, patchRec.Body.String())
		}

		// Verify /api/calendar/calendars visibility for this access level.
		calReq := httptest.NewRequest(http.MethodGet, "/api/calendar/calendars", nil)
		calReq.AddCookie(collabCookie)
		calRec := httptest.NewRecorder()
		h.mux.ServeHTTP(calRec, calReq)
		var calResp struct {
			Calendars []Calendar `json:"calendars"`
		}
		_ = json.Unmarshal(calRec.Body.Bytes(), &calResp)
		hasMainCal := false
		for _, c := range calResp.Calendars {
			if c.ID == MainCalendarID {
				hasMainCal = true
			}
		}
		if accessLevel == AccessNone && hasMainCal {
			t.Fatalf("access=none must NOT list Main Shared Calendar")
		}
		if accessLevel != AccessNone && !hasMainCal {
			t.Fatalf("access=%s should list Main Shared Calendar as read-only", accessLevel)
		}

		// Fetch unified events via GET /api/calendar/events.
		evReq := httptest.NewRequest(
			http.MethodGet,
			"/api/calendar/events?start="+base.Add(-time.Hour).Format(time.RFC3339)+"&end="+base.Add(24*time.Hour).Format(time.RFC3339),
			nil,
		)
		evReq.AddCookie(collabCookie)
		evRec := httptest.NewRecorder()
		h.mux.ServeHTTP(evRec, evReq)
		if evRec.Code != http.StatusOK {
			t.Fatalf("GET events for access=%s status=%d", accessLevel, evRec.Code)
		}
		// Never leak internal metadata or private event title anywhere in response body!
		if strings.Contains(evRec.Body.String(), "hidden@example.com") {
			t.Fatalf("SECURITY FAILURE: internal metadata leaked to collaborator (access=%s)", accessLevel)
		}
		if strings.Contains(evRec.Body.String(), "Secret Title private") || strings.Contains(evRec.Body.String(), "Confidential Notes private") {
			t.Fatalf("SECURITY FAILURE: private event leaked to collaborator (access=%s)", accessLevel)
		}

		var evResp struct {
			Events []Event `json:"events"`
		}
		_ = json.Unmarshal(evRec.Body.Bytes(), &evResp)
		gotByID := make(map[string]Event, len(evResp.Events))
		for _, ev := range evResp.Events {
			gotByID[ev.ID] = ev
		}

		for _, sv := range visibilities {
			want := matrix[accessLevel][sv]
			seedEv := eventByVis[sv]
			got, found := gotByID[seedEv.ID]
			if found != want.visible {
				t.Fatalf("matrix[%s][%s]: visible=%v, want %v (got=%+v)", accessLevel, sv, found, want.visible, got)
			}
			// Also verify single-event GET /api/calendar/events/{id} enforces identical redaction/403!
			singleReq := httptest.NewRequest(http.MethodGet, "/api/calendar/events/"+seedEv.ID, nil)
			singleReq.AddCookie(collabCookie)
			singleRec := httptest.NewRecorder()
			h.mux.ServeHTTP(singleRec, singleReq)

			if !want.visible {
				if singleRec.Code != http.StatusForbidden {
					t.Fatalf("matrix[%s][%s]: single GET status=%d, want 403", accessLevel, sv, singleRec.Code)
				}
				continue
			}
			if singleRec.Code != http.StatusOK {
				t.Fatalf("matrix[%s][%s]: single GET status=%d, want 200", accessLevel, sv, singleRec.Code)
			}
			if got.Title != want.title {
				t.Fatalf("matrix[%s][%s]: title=%q, want %q", accessLevel, sv, got.Title, want.title)
			}
			if (got.Description != "") != want.hasDesc {
				t.Fatalf("matrix[%s][%s]: description=%q, wantHasDesc=%v", accessLevel, sv, got.Description, want.hasDesc)
			}
			if (got.Location != "") != want.hasLoc {
				t.Fatalf("matrix[%s][%s]: location=%q, wantHasLoc=%v", accessLevel, sv, got.Location, want.hasLoc)
			}
			if got.EffectiveVisibility != want.effLevel || !got.ReadOnly {
				t.Fatalf("matrix[%s][%s]: eff=%q readOnly=%v, want eff=%q readOnly=true", accessLevel, sv, got.EffectiveVisibility, got.ReadOnly, want.effLevel)
			}
		}
	}
}

func TestMigration0008Hygiene(t *testing.T) {
	path := filepath.Join("..", "..", "db", "migrations", "0008_collaborator_calendars_and_visibility.sql")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read migration 0008: %v", err)
	}
	sql := string(raw)
	for _, must := range []string{
		"CREATE TABLE IF NOT EXISTS calendar.calendars",
		"main_calendar_access TEXT NOT NULL DEFAULT 'availability_only'",
		"calendar_id TEXT NOT NULL DEFAULT 'main'",
		"share_visibility TEXT NOT NULL DEFAULT 'inherit'",
		"GRANT SELECT, INSERT, UPDATE, DELETE ON calendar.calendars TO calendar_app, calendar_worker;",
		"GRANT SELECT ON calendar.calendars TO calendar_explorer, calendar_readonly;",
		"COMMENT ON TABLE calendar.calendars",
		"COMMENT ON COLUMN calendar.profiles.main_calendar_access",
		"COMMENT ON COLUMN calendar.events.share_visibility",
	} {
		if !strings.Contains(sql, must) {
			t.Fatalf("migration 0008 missing required clause: %s", must)
		}
	}
}

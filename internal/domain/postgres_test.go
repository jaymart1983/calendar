package domain

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jaymart1983/homelab-ops/platform/pkg/db"
)

func TestPostgresStoreRoundTrip(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL unset; skipping live PostgreSQL 16 store test")
	}
	ctx := context.Background()
	pool, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	defer pool.Close()

	st := NewPostgresStore(pool)

	// Profile upsert & lookup
	prof, err := st.UpsertProfile(ctx, &Profile{
		UserID:      "pg_admin_1",
		Email:       "pg-admin@example.com",
		DisplayName: "PG Admin",
		DomainRole:  RoleAdmin,
		Timezone:    "America/Chicago",
		Active:      true,
	})
	if err != nil {
		t.Fatalf("upsert profile: %v", err)
	}
	gotProf, err := st.GetProfileByUserID(ctx, prof.UserID)
	if err != nil || gotProf.DomainRole != RoleAdmin {
		t.Fatalf("get profile: %+v err=%v", gotProf, err)
	}

	// Managed user profile with NO email initially, then link email + phone later (migration 0010)
	noEmailProf, err := st.UpsertProfile(ctx, &Profile{
		UserID:             "pg_managed_no_email_1",
		Email:              "",
		Phone:              "+15550199",
		DisplayName:        "Managed Kid",
		DomainRole:         RoleContributor,
		MainCalendarAccess: AccessAvailabilityOnly,
		Timezone:           "America/Chicago",
		Color:              "#16a34a",
		Active:             true,
	})
	if err != nil || noEmailProf.Email != "" || noEmailProf.Phone != "+15550199" {
		t.Fatalf("create no-email managed profile: %+v err=%v", noEmailProf, err)
	}
	noEmailProf.Email = "managed-kid@example.com"
	linkedProf, err := st.UpsertProfile(ctx, noEmailProf)
	if err != nil || linkedProf.Email != "managed-kid@example.com" {
		t.Fatalf("link email on managed profile: %+v err=%v", linkedProf, err)
	}

	// Collaborator calendar upsert with Google sub-calendar mirror metadata & event round-trip (migrations 0008-0010)
	collabCal, err := st.UpsertCalendar(ctx, &Calendar{
		ID:                       "cal_pg_collab_1",
		Name:                     "Alex's Calendar",
		Kind:                     CalendarKindCollaborator,
		OwnerUserID:              "pg_collab_1",
		OwnerProfileID:           "pg_collab_1",
		CalendarKind:             CalendarTypeUserPersonal,
		SyncMode:                 SyncModeOneWayImport,
		GoogleMirrorCalendarID:   "pg_subcal_1@group.calendar.google.com",
		GoogleMirrorCalendarName: "Alex (Calendar)",
		MirrorToGoogle:           true,
		BlocksBooking:            true,
		PrivacyMode:              PrivacyModeBusyOnly,
		Color:                    "#9333ea",
	})
	if err != nil || collabCal.Kind != CalendarKindCollaborator || collabCal.GoogleMirrorCalendarID != "pg_subcal_1@group.calendar.google.com" {
		t.Fatalf("upsert collaborator calendar: %+v err=%v", collabCal, err)
	}

	// Event CRUD on Main Shared Calendar with share_visibility + provenance (migrations 0008 & 0009)
	now := time.Now().UTC().Truncate(time.Second)
	ev, err := st.CreateEvent(ctx, &Event{
		CalendarID:      MainCalendarID,
		Title:           "PG Verified Event",
		StartAt:         now.Add(time.Hour),
		EndAt:           now.Add(2 * time.Hour),
		Timezone:        "America/Chicago",
		Source:          SourceLocal,
		Visibility:      VisibilityHousehold,
		ShareVisibility: ShareVisibilityTitlesOnly,
		OwnerUserID:     prof.UserID,
		CreatedBy:       prof.UserID,
		CreatedByUserID: prof.UserID,
		CreatedByName:   prof.DisplayName,
		CreatedByEmail:  prof.Email,
		Status:          EventStatusConfirmed,
	})
	if err != nil {
		t.Fatalf("create event: %v", err)
	}
	if ev.CalendarID != MainCalendarID || ev.ShareVisibility != ShareVisibilityTitlesOnly || ev.CreatedByName != "PG Admin" {
		t.Fatalf("unexpected calendar_id/share_visibility/provenance: %+v", ev)
	}

	// Collaborator event approved onto Main Shared Calendar + main_google_event_id persistence (migration 0009)
	collabEv, err := st.CreateEvent(ctx, &Event{
		CalendarID:      collabCal.ID,
		Title:           "Collaborator Approved Shift",
		StartAt:         now.Add(3 * time.Hour),
		EndAt:           now.Add(4 * time.Hour),
		Timezone:        "America/Chicago",
		Source:          SourceCollaborator,
		Visibility:      VisibilityContributorOnly,
		ShareVisibility: ShareVisibilityFullDetails,
		OwnerUserID:     "pg_collab_1",
		CreatedBy:       "pg_collab_1",
		CreatedByUserID: "pg_collab_1",
		CreatedByName:   "Alex Collab",
		CreatedByEmail:  "alex@example.com",
		ApprovedForMain: false,
		Status:          EventStatusConfirmed,
	})
	if err != nil {
		t.Fatalf("create collab event: %v", err)
	}
	approvedAt := now
	collabEv.ApprovedForMain = true
	collabEv.ApprovedByUserID = prof.UserID
	collabEv.ApprovedByName = prof.DisplayName
	collabEv.ApprovedAt = &approvedAt
	collabEv.MainGoogleEventID = "gcal_pg_approved_1"
	collabEv.ExternalCalendarID = "shared@example.com"
	collabEv.GoogleMirrorEventID = "gcal_pg_mirror_1"
	collabEv.GoogleMirrorCalendarID = "pg_subcal_1@group.calendar.google.com"
	updatedCollab, err := st.UpdateEvent(ctx, collabEv)
	if err != nil || !updatedCollab.ApprovedForMain || updatedCollab.MainGoogleEventID != "gcal_pg_approved_1" || updatedCollab.GoogleMirrorEventID != "gcal_pg_mirror_1" {
		t.Fatalf("update approved collab event: %+v err=%v", updatedCollab, err)
	}
	byMainG, err := st.GetEventByExternalID(ctx, "shared@example.com", "gcal_pg_approved_1")
	if err != nil || byMainG.ID != collabEv.ID {
		t.Fatalf("lookup by main_google_event_id: %+v err=%v", byMainG, err)
	}

	// IncludeApprovedMain returns BOTH main event and approved collaborator event
	listed, err := st.ListEvents(ctx, EventFilter{CalendarID: MainCalendarID, IncludeApprovedMain: true, Start: now, End: now.Add(5 * time.Hour)})
	if err != nil || len(listed) < 2 {
		t.Fatalf("list events with IncludeApprovedMain: len=%d err=%v", len(listed), err)
	}

	// Multi-account Google integrations under single admin user_id (migration 0009)
	g1, err := st.UpsertGoogleIntegration(ctx, &GoogleIntegration{
		UserID:       prof.UserID,
		GoogleEmail:  "pg-acct1@example.com",
		SyncCalendar: true,
		ScrapeGmail:  true,
		GmailEnabled: true,
	})
	if err != nil {
		t.Fatalf("upsert google acct1: %v", err)
	}
	g2, err := st.UpsertGoogleIntegration(ctx, &GoogleIntegration{
		UserID:         prof.UserID,
		GoogleEmail:    "pg-acct2@example.com",
		SyncCalendar:   false,
		ScrapeGmail:    true,
		GmailEnabled:   true,
		NeedsReconnect: true,
	})
	if err != nil {
		t.Fatalf("upsert google acct2: %v", err)
	}
	allG, err := st.ListGoogleIntegrations(ctx)
	if err != nil || len(allG) < 2 {
		t.Fatalf("list google accounts: len=%d err=%v", len(allG), err)
	}
	_ = st.DeleteGoogleIntegration(ctx, g1.ID)
	_ = st.DeleteGoogleIntegration(ctx, g2.ID)
	if err := st.DeleteEvent(ctx, collabEv.ID); err != nil {
		t.Fatalf("delete collab event: %v", err)
	}
	if err := st.DeleteEvent(ctx, ev.ID); err != nil {
		t.Fatalf("delete event: %v", err)
	}
}

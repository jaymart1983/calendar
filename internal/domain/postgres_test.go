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

	// Collaborator calendar upsert & event round-trip (migration 0008)
	collabCal, err := st.UpsertCalendar(ctx, &Calendar{
		ID:          "cal_pg_collab_1",
		Name:        "Alex's Calendar",
		Kind:        CalendarKindCollaborator,
		OwnerUserID: "pg_collab_1",
		Color:       "#9333ea",
	})
	if err != nil || collabCal.Kind != CalendarKindCollaborator {
		t.Fatalf("upsert collaborator calendar: %+v err=%v", collabCal, err)
	}

	// Event CRUD on Main Shared Calendar with share_visibility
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
		Status:          EventStatusConfirmed,
	})
	if err != nil {
		t.Fatalf("create event: %v", err)
	}
	if ev.CalendarID != MainCalendarID || ev.ShareVisibility != ShareVisibilityTitlesOnly {
		t.Fatalf("unexpected calendar_id/share_visibility: %+v", ev)
	}
	listed, err := st.ListEvents(ctx, EventFilter{CalendarID: MainCalendarID, Start: now, End: now.Add(4 * time.Hour)})
	if err != nil || len(listed) == 0 {
		t.Fatalf("list events: len=%d err=%v", len(listed), err)
	}
	if err := st.DeleteEvent(ctx, ev.ID); err != nil {
		t.Fatalf("delete event: %v", err)
	}
}

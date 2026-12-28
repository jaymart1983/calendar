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

	// Event CRUD
	now := time.Now().UTC().Truncate(time.Second)
	ev, err := st.CreateEvent(ctx, &Event{
		Title:       "PG Verified Event",
		StartAt:     now.Add(time.Hour),
		EndAt:       now.Add(2 * time.Hour),
		Timezone:    "America/Chicago",
		Source:      SourceLocal,
		Visibility:  VisibilityHousehold,
		OwnerUserID: prof.UserID,
		CreatedBy:   prof.UserID,
		Status:      EventStatusConfirmed,
	})
	if err != nil {
		t.Fatalf("create event: %v", err)
	}
	listed, err := st.ListEvents(ctx, EventFilter{Start: now, End: now.Add(4 * time.Hour)})
	if err != nil || len(listed) == 0 {
		t.Fatalf("list events: len=%d err=%v", len(listed), err)
	}
	if err := st.DeleteEvent(ctx, ev.ID); err != nil {
		t.Fatalf("delete event: %v", err)
	}
}

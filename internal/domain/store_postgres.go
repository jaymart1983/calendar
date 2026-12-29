package domain

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgresStore implements Store backed by PostgreSQL 16 (calendar schema).
type PostgresStore struct {
	pool *pgxpool.Pool
}

// NewPostgresStore creates a Postgres-backed domain Store.
func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool}
}

func (s *PostgresStore) UpsertProfile(ctx context.Context, p *Profile) (*Profile, error) {
	email := strings.ToLower(strings.TrimSpace(p.Email))
	displayName := strings.TrimSpace(p.DisplayName)
	uid := strings.TrimSpace(p.UserID)
	if email == "" && displayName == "" && uid == "" {
		return nil, ErrInvalidInput
	}
	if uid == "" && email != "" {
		// Look up existing profile by non-empty email if user_id wasn't supplied.
		_ = s.pool.QueryRow(ctx, `SELECT user_id FROM calendar.profiles WHERE LOWER(email) = $1 LIMIT 1`, email).Scan(&uid)
	}
	if uid == "" {
		uid = newID("usr")
	}
	role := p.DomainRole
	if role == "" {
		role = RoleMember
	}
	tz := p.Timezone
	if tz == "" {
		tz = "America/Chicago"
	}
	color := p.Color
	if color == "" {
		color = "#2563eb"
	}
	access := p.MainCalendarAccess
	if !IsValidMainCalendarAccess(access) {
		access = AccessAvailabilityOnly
	}
	var out Profile
	err := s.pool.QueryRow(ctx, `
		INSERT INTO calendar.profiles (user_id, email, phone, display_name, domain_role, main_calendar_access, timezone, color, invited_by, active)
		VALUES ($1, NULLIF($2, ''), $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (user_id) DO UPDATE SET
			email = CASE WHEN EXCLUDED.email IS NOT NULL THEN EXCLUDED.email ELSE calendar.profiles.email END,
			phone = CASE WHEN EXCLUDED.phone <> '' THEN EXCLUDED.phone ELSE calendar.profiles.phone END,
			display_name = CASE WHEN EXCLUDED.display_name <> '' THEN EXCLUDED.display_name ELSE calendar.profiles.display_name END,
			domain_role = EXCLUDED.domain_role,
			main_calendar_access = EXCLUDED.main_calendar_access,
			timezone = EXCLUDED.timezone,
			color = EXCLUDED.color,
			active = EXCLUDED.active,
			updated_at = NOW()
		RETURNING user_id, COALESCE(email, ''), phone, display_name, domain_role, main_calendar_access, timezone, color, invited_by, active, created_at, updated_at
	`, uid, email, strings.TrimSpace(p.Phone), p.DisplayName, role, access, tz, color, p.InvitedBy, p.Active).Scan(
		&out.UserID, &out.Email, &out.Phone, &out.DisplayName, &out.DomainRole, &out.MainCalendarAccess,
		&out.Timezone, &out.Color, &out.InvitedBy, &out.Active, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *PostgresStore) GetProfileByUserID(ctx context.Context, userID string) (*Profile, error) {
	var out Profile
	err := s.pool.QueryRow(ctx, `
		SELECT user_id, COALESCE(email, ''), phone, display_name, domain_role, main_calendar_access, timezone, color, invited_by, active, created_at, updated_at
		FROM calendar.profiles WHERE user_id = $1
	`, userID).Scan(
		&out.UserID, &out.Email, &out.Phone, &out.DisplayName, &out.DomainRole, &out.MainCalendarAccess,
		&out.Timezone, &out.Color, &out.InvitedBy, &out.Active, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *PostgresStore) GetProfileByEmail(ctx context.Context, email string) (*Profile, error) {
	want := strings.ToLower(strings.TrimSpace(email))
	if want == "" {
		return nil, ErrNotFound
	}
	var out Profile
	err := s.pool.QueryRow(ctx, `
		SELECT user_id, COALESCE(email, ''), phone, display_name, domain_role, main_calendar_access, timezone, color, invited_by, active, created_at, updated_at
		FROM calendar.profiles WHERE LOWER(email) = $1
	`, want).Scan(
		&out.UserID, &out.Email, &out.Phone, &out.DisplayName, &out.DomainRole, &out.MainCalendarAccess,
		&out.Timezone, &out.Color, &out.InvitedBy, &out.Active, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *PostgresStore) ListProfiles(ctx context.Context, domainRole string) ([]Profile, error) {
	var (
		rows pgx.Rows
		err  error
	)
	if domainRole != "" {
		rows, err = s.pool.Query(ctx, `
			SELECT user_id, COALESCE(email, ''), phone, display_name, domain_role, main_calendar_access, timezone, color, invited_by, active, created_at, updated_at
			FROM calendar.profiles WHERE domain_role = $1 ORDER BY LOWER(display_name) ASC, COALESCE(email, '') ASC
		`, domainRole)
	} else {
		rows, err = s.pool.Query(ctx, `
			SELECT user_id, COALESCE(email, ''), phone, display_name, domain_role, main_calendar_access, timezone, color, invited_by, active, created_at, updated_at
			FROM calendar.profiles ORDER BY LOWER(display_name) ASC, COALESCE(email, '') ASC
		`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Profile
	for rows.Next() {
		var p Profile
		if err := rows.Scan(&p.UserID, &p.Email, &p.Phone, &p.DisplayName, &p.DomainRole, &p.MainCalendarAccess, &p.Timezone, &p.Color, &p.InvitedBy, &p.Active, &p.CreatedAt, &p.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *PostgresStore) UpsertCalendar(ctx context.Context, c *Calendar) (*Calendar, error) {
	ownerUID := strings.TrimSpace(c.OwnerUserID)
	ownerPID := strings.TrimSpace(c.OwnerProfileID)
	if ownerPID == "" {
		ownerPID = ownerUID
	}
	if ownerUID == "" {
		ownerUID = ownerPID
	}
	id := strings.TrimSpace(c.ID)
	if id == "" {
		if c.Kind == CalendarKindMain {
			id = MainCalendarID
		} else if ownerUID != "" {
			id = "cal_" + ownerUID
		} else {
			id = newID("cal")
		}
	}
	calKind := strings.TrimSpace(c.CalendarKind)
	if calKind == "" {
		if c.Kind == CalendarKindMain {
			calKind = CalendarTypeSyncMain
		} else {
			calKind = CalendarTypeUserPersonal
		}
	}
	syncMode := strings.TrimSpace(c.SyncMode)
	if syncMode == "" {
		if c.Kind == CalendarKindMain {
			syncMode = SyncModeBidirectional
		} else {
			syncMode = SyncModeOneWayImport
		}
	}
	privMode := strings.TrimSpace(c.PrivacyMode)
	if privMode == "" {
		privMode = PrivacyModeFullTitle
	}
	color := c.Color
	if color == "" {
		color = "#9333ea"
	}
	var out Calendar
	err := s.pool.QueryRow(ctx, `
		INSERT INTO calendar.calendars (
			id, name, kind, owner_user_id, owner_profile_id, calendar_kind, sync_mode,
			google_mirror_calendar_id, google_mirror_calendar_name, mirror_to_google, blocks_booking, privacy_mode, color
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
		ON CONFLICT (id) DO UPDATE SET
			name = EXCLUDED.name,
			color = EXCLUDED.color,
			owner_user_id = CASE WHEN EXCLUDED.owner_user_id <> '' THEN EXCLUDED.owner_user_id ELSE calendar.calendars.owner_user_id END,
			owner_profile_id = CASE WHEN EXCLUDED.owner_profile_id <> '' THEN EXCLUDED.owner_profile_id ELSE calendar.calendars.owner_profile_id END,
			calendar_kind = EXCLUDED.calendar_kind,
			sync_mode = EXCLUDED.sync_mode,
			google_mirror_calendar_id = CASE WHEN EXCLUDED.google_mirror_calendar_id <> '' THEN EXCLUDED.google_mirror_calendar_id ELSE calendar.calendars.google_mirror_calendar_id END,
			google_mirror_calendar_name = CASE WHEN EXCLUDED.google_mirror_calendar_name <> '' THEN EXCLUDED.google_mirror_calendar_name ELSE calendar.calendars.google_mirror_calendar_name END,
			mirror_to_google = EXCLUDED.mirror_to_google,
			blocks_booking = EXCLUDED.blocks_booking,
			privacy_mode = EXCLUDED.privacy_mode,
			updated_at = NOW()
		RETURNING id, name, kind, owner_user_id, owner_profile_id, calendar_kind, sync_mode,
		          google_mirror_calendar_id, google_mirror_calendar_name, mirror_to_google, blocks_booking, privacy_mode,
		          color, created_at, updated_at
	`, id, c.Name, c.Kind, ownerUID, ownerPID, calKind, syncMode,
		c.GoogleMirrorCalendarID, c.GoogleMirrorCalendarName, c.MirrorToGoogle, c.BlocksBooking, privMode, color,
	).Scan(
		&out.ID, &out.Name, &out.Kind, &out.OwnerUserID, &out.OwnerProfileID, &out.CalendarKind, &out.SyncMode,
		&out.GoogleMirrorCalendarID, &out.GoogleMirrorCalendarName, &out.MirrorToGoogle, &out.BlocksBooking, &out.PrivacyMode,
		&out.Color, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *PostgresStore) GetCalendar(ctx context.Context, id string) (*Calendar, error) {
	var out Calendar
	err := s.pool.QueryRow(ctx, `
		SELECT id, name, kind, owner_user_id, owner_profile_id, calendar_kind, sync_mode,
		       google_mirror_calendar_id, google_mirror_calendar_name, mirror_to_google, blocks_booking, privacy_mode,
		       color, created_at, updated_at
		FROM calendar.calendars WHERE id = $1
	`, id).Scan(
		&out.ID, &out.Name, &out.Kind, &out.OwnerUserID, &out.OwnerProfileID, &out.CalendarKind, &out.SyncMode,
		&out.GoogleMirrorCalendarID, &out.GoogleMirrorCalendarName, &out.MirrorToGoogle, &out.BlocksBooking, &out.PrivacyMode,
		&out.Color, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *PostgresStore) GetCalendarByOwner(ctx context.Context, ownerUserID string) (*Calendar, error) {
	var out Calendar
	err := s.pool.QueryRow(ctx, `
		SELECT id, name, kind, owner_user_id, owner_profile_id, calendar_kind, sync_mode,
		       google_mirror_calendar_id, google_mirror_calendar_name, mirror_to_google, blocks_booking, privacy_mode,
		       color, created_at, updated_at
		FROM calendar.calendars WHERE kind = 'collaborator' AND (owner_user_id = $1 OR owner_profile_id = $1) LIMIT 1
	`, ownerUserID).Scan(
		&out.ID, &out.Name, &out.Kind, &out.OwnerUserID, &out.OwnerProfileID, &out.CalendarKind, &out.SyncMode,
		&out.GoogleMirrorCalendarID, &out.GoogleMirrorCalendarName, &out.MirrorToGoogle, &out.BlocksBooking, &out.PrivacyMode,
		&out.Color, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *PostgresStore) ListCalendars(ctx context.Context) ([]Calendar, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, name, kind, owner_user_id, owner_profile_id, calendar_kind, sync_mode,
		       google_mirror_calendar_id, google_mirror_calendar_name, mirror_to_google, blocks_booking, privacy_mode,
		       color, created_at, updated_at
		FROM calendar.calendars
		ORDER BY CASE WHEN kind = 'main' THEN 0 ELSE 1 END, name ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Calendar
	for rows.Next() {
		var c Calendar
		if err := rows.Scan(
			&c.ID, &c.Name, &c.Kind, &c.OwnerUserID, &c.OwnerProfileID, &c.CalendarKind, &c.SyncMode,
			&c.GoogleMirrorCalendarID, &c.GoogleMirrorCalendarName, &c.MirrorToGoogle, &c.BlocksBooking, &c.PrivacyMode,
			&c.Color, &c.CreatedAt, &c.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *PostgresStore) CreateEvent(ctx context.Context, ev *Event) (*Event, error) {
	id := ev.ID
	if id == "" {
		id = newID("evt")
	}
	calID := ev.CalendarID
	if calID == "" {
		calID = MainCalendarID
	}
	metaBytes, _ := json.Marshal(ev.Metadata)
	if len(metaBytes) == 0 || string(metaBytes) == "null" {
		metaBytes = []byte("{}")
	}
	source := ev.Source
	if source == "" {
		source = SourceLocal
	}
	vis := ev.Visibility
	if vis == "" {
		vis = VisibilityHousehold
	}
	shareVis := ev.ShareVisibility
	if !IsValidShareVisibility(shareVis) {
		shareVis = ShareVisibilityInherit
	}
	status := ev.Status
	if status == "" {
		status = EventStatusConfirmed
	}
	tz := ev.Timezone
	if tz == "" {
		tz = "America/Chicago"
	}
	createdByUserID := ev.CreatedByUserID
	if createdByUserID == "" {
		createdByUserID = ev.CreatedBy
	}
	createdBy := ev.CreatedBy
	if createdBy == "" {
		createdBy = createdByUserID
	}
	var out Event
	var rawMeta []byte
	err := s.pool.QueryRow(ctx, `
		INSERT INTO calendar.events (
			id, calendar_id, title, description, location, start_at, end_at, all_day, timezone, rrule,
			source, visibility, share_visibility, external_id, external_etag, external_calendar_id, ics_feed_id,
			owner_user_id, created_by, created_by_user_id, created_by_name, created_by_email,
			approved_for_main, approved_by_user_id, approved_by_name, approved_at, main_google_event_id,
			google_mirror_event_id, google_mirror_calendar_id,
			status, metadata
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27,$28,$29,$30,$31)
		RETURNING id, calendar_id, title, description, location, start_at, end_at, all_day, timezone, rrule,
		          source, visibility, share_visibility, external_id, external_etag, external_calendar_id, ics_feed_id,
		          owner_user_id, created_by, created_by_user_id, created_by_name, created_by_email,
		          approved_for_main, approved_by_user_id, approved_by_name, approved_at, main_google_event_id,
		          google_mirror_event_id, google_mirror_calendar_id,
		          status, metadata, created_at, updated_at
	`, id, calID, ev.Title, ev.Description, ev.Location, ev.StartAt.UTC(), ev.EndAt.UTC(), ev.AllDay, tz, ev.RRule,
		source, vis, shareVis, ev.ExternalID, ev.ExternalETag, ev.ExternalCalendarID, ev.ICSFeedID,
		ev.OwnerUserID, createdBy, createdByUserID, ev.CreatedByName, ev.CreatedByEmail,
		ev.ApprovedForMain, ev.ApprovedByUserID, ev.ApprovedByName, ev.ApprovedAt, ev.MainGoogleEventID,
		ev.GoogleMirrorEventID, ev.GoogleMirrorCalendarID,
		status, metaBytes,
	).Scan(
		&out.ID, &out.CalendarID, &out.Title, &out.Description, &out.Location, &out.StartAt, &out.EndAt, &out.AllDay, &out.Timezone, &out.RRule,
		&out.Source, &out.Visibility, &out.ShareVisibility, &out.ExternalID, &out.ExternalETag, &out.ExternalCalendarID, &out.ICSFeedID,
		&out.OwnerUserID, &out.CreatedBy, &out.CreatedByUserID, &out.CreatedByName, &out.CreatedByEmail,
		&out.ApprovedForMain, &out.ApprovedByUserID, &out.ApprovedByName, &out.ApprovedAt, &out.MainGoogleEventID,
		&out.GoogleMirrorEventID, &out.GoogleMirrorCalendarID,
		&out.Status, &rawMeta, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(rawMeta, &out.Metadata)
	return &out, nil
}

func (s *PostgresStore) UpdateEvent(ctx context.Context, ev *Event) (*Event, error) {
	metaBytes, _ := json.Marshal(ev.Metadata)
	if len(metaBytes) == 0 || string(metaBytes) == "null" {
		metaBytes = []byte("{}")
	}
	calID := ev.CalendarID
	if calID == "" {
		calID = MainCalendarID
	}
	shareVis := ev.ShareVisibility
	if !IsValidShareVisibility(shareVis) {
		shareVis = ShareVisibilityInherit
	}
	var out Event
	var rawMeta []byte
	err := s.pool.QueryRow(ctx, `
		UPDATE calendar.events SET
			calendar_id=$2, title=$3, description=$4, location=$5, start_at=$6, end_at=$7, all_day=$8, timezone=$9, rrule=$10,
			source=$11, visibility=$12, share_visibility=$13, external_id=$14, external_etag=$15, external_calendar_id=$16, ics_feed_id=$17,
			approved_for_main=$18, approved_by_user_id=$19, approved_by_name=$20, approved_at=$21, main_google_event_id=$22,
			google_mirror_event_id=$23, google_mirror_calendar_id=$24,
			status=$25, metadata=$26, updated_at=NOW()
		WHERE id=$1
		RETURNING id, calendar_id, title, description, location, start_at, end_at, all_day, timezone, rrule,
		          source, visibility, share_visibility, external_id, external_etag, external_calendar_id, ics_feed_id,
		          owner_user_id, created_by, created_by_user_id, created_by_name, created_by_email,
		          approved_for_main, approved_by_user_id, approved_by_name, approved_at, main_google_event_id,
		          google_mirror_event_id, google_mirror_calendar_id,
		          status, metadata, created_at, updated_at
	`, ev.ID, calID, ev.Title, ev.Description, ev.Location, ev.StartAt.UTC(), ev.EndAt.UTC(), ev.AllDay, ev.Timezone, ev.RRule,
		ev.Source, ev.Visibility, shareVis, ev.ExternalID, ev.ExternalETag, ev.ExternalCalendarID, ev.ICSFeedID,
		ev.ApprovedForMain, ev.ApprovedByUserID, ev.ApprovedByName, ev.ApprovedAt, ev.MainGoogleEventID,
		ev.GoogleMirrorEventID, ev.GoogleMirrorCalendarID,
		ev.Status, metaBytes,
	).Scan(
		&out.ID, &out.CalendarID, &out.Title, &out.Description, &out.Location, &out.StartAt, &out.EndAt, &out.AllDay, &out.Timezone, &out.RRule,
		&out.Source, &out.Visibility, &out.ShareVisibility, &out.ExternalID, &out.ExternalETag, &out.ExternalCalendarID, &out.ICSFeedID,
		&out.OwnerUserID, &out.CreatedBy, &out.CreatedByUserID, &out.CreatedByName, &out.CreatedByEmail,
		&out.ApprovedForMain, &out.ApprovedByUserID, &out.ApprovedByName, &out.ApprovedAt, &out.MainGoogleEventID,
		&out.GoogleMirrorEventID, &out.GoogleMirrorCalendarID,
		&out.Status, &rawMeta, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(rawMeta, &out.Metadata)
	return &out, nil
}

func (s *PostgresStore) GetEvent(ctx context.Context, id string) (*Event, error) {
	var out Event
	var rawMeta []byte
	err := s.pool.QueryRow(ctx, `
		SELECT id, calendar_id, title, description, location, start_at, end_at, all_day, timezone, rrule,
		       source, visibility, share_visibility, external_id, external_etag, external_calendar_id, ics_feed_id,
		       owner_user_id, created_by, created_by_user_id, created_by_name, created_by_email,
		       approved_for_main, approved_by_user_id, approved_by_name, approved_at, main_google_event_id,
		       google_mirror_event_id, google_mirror_calendar_id,
		       status, metadata, created_at, updated_at
		FROM calendar.events WHERE id=$1
	`, id).Scan(
		&out.ID, &out.CalendarID, &out.Title, &out.Description, &out.Location, &out.StartAt, &out.EndAt, &out.AllDay, &out.Timezone, &out.RRule,
		&out.Source, &out.Visibility, &out.ShareVisibility, &out.ExternalID, &out.ExternalETag, &out.ExternalCalendarID, &out.ICSFeedID,
		&out.OwnerUserID, &out.CreatedBy, &out.CreatedByUserID, &out.CreatedByName, &out.CreatedByEmail,
		&out.ApprovedForMain, &out.ApprovedByUserID, &out.ApprovedByName, &out.ApprovedAt, &out.MainGoogleEventID,
		&out.GoogleMirrorEventID, &out.GoogleMirrorCalendarID,
		&out.Status, &rawMeta, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(rawMeta, &out.Metadata)
	return &out, nil
}

func (s *PostgresStore) GetEventByExternalID(ctx context.Context, calendarID, externalID string) (*Event, error) {
	var out Event
	var rawMeta []byte
	err := s.pool.QueryRow(ctx, `
		SELECT id, calendar_id, title, description, location, start_at, end_at, all_day, timezone, rrule,
		       source, visibility, share_visibility, external_id, external_etag, external_calendar_id, ics_feed_id,
		       owner_user_id, created_by, created_by_user_id, created_by_name, created_by_email,
		       approved_for_main, approved_by_user_id, approved_by_name, approved_at, main_google_event_id,
		       google_mirror_event_id, google_mirror_calendar_id,
		       status, metadata, created_at, updated_at
		FROM calendar.events
		WHERE (external_id = $1 OR main_google_event_id = $1) AND ($2 = '' OR external_calendar_id = $2)
		LIMIT 1
	`, externalID, calendarID).Scan(
		&out.ID, &out.CalendarID, &out.Title, &out.Description, &out.Location, &out.StartAt, &out.EndAt, &out.AllDay, &out.Timezone, &out.RRule,
		&out.Source, &out.Visibility, &out.ShareVisibility, &out.ExternalID, &out.ExternalETag, &out.ExternalCalendarID, &out.ICSFeedID,
		&out.OwnerUserID, &out.CreatedBy, &out.CreatedByUserID, &out.CreatedByName, &out.CreatedByEmail,
		&out.ApprovedForMain, &out.ApprovedByUserID, &out.ApprovedByName, &out.ApprovedAt, &out.MainGoogleEventID,
		&out.GoogleMirrorEventID, &out.GoogleMirrorCalendarID,
		&out.Status, &rawMeta, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(rawMeta, &out.Metadata)
	return &out, nil
}

func (s *PostgresStore) ListEvents(ctx context.Context, filter EventFilter) ([]Event, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, calendar_id, title, description, location, start_at, end_at, all_day, timezone, rrule,
		       source, visibility, share_visibility, external_id, external_etag, external_calendar_id, ics_feed_id,
		       owner_user_id, created_by, created_by_user_id, created_by_name, created_by_email,
		       approved_for_main, approved_by_user_id, approved_by_name, approved_at, main_google_event_id,
		       google_mirror_event_id, google_mirror_calendar_id,
		       status, metadata, created_at, updated_at
		FROM calendar.events
		WHERE ($1::bool OR status <> 'cancelled')
		  AND ($2 = '' OR calendar_id = $2 OR ($7::bool AND $2 = 'main' AND approved_for_main = TRUE))
		  AND ($3 = '' OR source = $3)
		  AND ($4 = '' OR ics_feed_id = $4)
		  AND (rrule <> '' OR (($5::timestamptz IS NULL OR end_at >= $5) AND ($6::timestamptz IS NULL OR start_at < $6)))
		ORDER BY start_at ASC
	`, filter.IncludeCancelled, filter.CalendarID, filter.Source, filter.ICSFeedID, nullTime(filter.Start), nullTime(filter.End), filter.IncludeApprovedMain)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var ev Event
		var rawMeta []byte
		if err := rows.Scan(
			&ev.ID, &ev.CalendarID, &ev.Title, &ev.Description, &ev.Location, &ev.StartAt, &ev.EndAt, &ev.AllDay, &ev.Timezone, &ev.RRule,
			&ev.Source, &ev.Visibility, &ev.ShareVisibility, &ev.ExternalID, &ev.ExternalETag, &ev.ExternalCalendarID, &ev.ICSFeedID,
			&ev.OwnerUserID, &ev.CreatedBy, &ev.CreatedByUserID, &ev.CreatedByName, &ev.CreatedByEmail,
			&ev.ApprovedForMain, &ev.ApprovedByUserID, &ev.ApprovedByName, &ev.ApprovedAt, &ev.MainGoogleEventID,
			&ev.GoogleMirrorEventID, &ev.GoogleMirrorCalendarID,
			&ev.Status, &rawMeta, &ev.CreatedAt, &ev.UpdatedAt,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(rawMeta, &ev.Metadata)
		out = append(out, ev)
	}
	return out, rows.Err()
}

func (s *PostgresStore) DeleteEvent(ctx context.Context, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM calendar.events WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) DeleteEventsByICSFeed(ctx context.Context, feedID string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM calendar.events WHERE ics_feed_id=$1`, feedID)
	return err
}

func (s *PostgresStore) UpsertGoogleIntegration(ctx context.Context, g *GoogleIntegration) (*GoogleIntegration, error) {
	email := strings.ToLower(strings.TrimSpace(g.GoogleEmail))
	id := strings.TrimSpace(g.ID)
	if id == "" && email != "" {
		// Look up existing row by LOWER(google_email) so reconnects update the same row cleanly.
		_ = s.pool.QueryRow(ctx, `SELECT id FROM calendar.google_integrations WHERE LOWER(google_email) = $1 LIMIT 1`, email).Scan(&id)
	}
	if id == "" {
		id = newID("gint")
	}
	scrapeGmail := g.ScrapeGmail
	gmailEnabled := g.GmailEnabled
	if scrapeGmail != gmailEnabled {
		if !scrapeGmail && gmailEnabled && g.ID == "" {
			scrapeGmail = true
		} else {
			gmailEnabled = scrapeGmail
		}
	}
	syncMode := strings.TrimSpace(g.SyncMode)
	if syncMode == "" {
		syncMode = SyncModeBidirectional
	}
	targetCal := strings.TrimSpace(g.TargetCalendarID)
	if targetCal == "" {
		targetCal = MainCalendarID
	}
	var out GoogleIntegration
	err := s.pool.QueryRow(ctx, `
		INSERT INTO calendar.google_integrations (
			id, user_id, google_email, encrypted_refresh_token, encrypted_access_token, token_expiry,
			selected_calendar_id, selected_calendar_name, sync_token,
			sync_mode, target_calendar_id,
			sync_calendar, scrape_gmail, gmail_enabled, needs_reconnect,
			gmail_last_checked_at, last_sync_at, last_error
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18)
		ON CONFLICT (id) DO UPDATE SET
			user_id = EXCLUDED.user_id,
			google_email = CASE WHEN EXCLUDED.google_email <> '' THEN EXCLUDED.google_email ELSE calendar.google_integrations.google_email END,
			encrypted_refresh_token = CASE WHEN EXCLUDED.encrypted_refresh_token <> '' THEN EXCLUDED.encrypted_refresh_token ELSE calendar.google_integrations.encrypted_refresh_token END,
			encrypted_access_token = EXCLUDED.encrypted_access_token,
			token_expiry = EXCLUDED.token_expiry,
			selected_calendar_id = EXCLUDED.selected_calendar_id,
			selected_calendar_name = EXCLUDED.selected_calendar_name,
			sync_token = EXCLUDED.sync_token,
			sync_mode = EXCLUDED.sync_mode,
			target_calendar_id = EXCLUDED.target_calendar_id,
			sync_calendar = EXCLUDED.sync_calendar,
			scrape_gmail = EXCLUDED.scrape_gmail,
			gmail_enabled = EXCLUDED.gmail_enabled,
			needs_reconnect = EXCLUDED.needs_reconnect,
			gmail_last_checked_at = EXCLUDED.gmail_last_checked_at,
			last_sync_at = EXCLUDED.last_sync_at,
			last_error = EXCLUDED.last_error,
			updated_at = NOW()
		RETURNING id, user_id, google_email, encrypted_refresh_token, encrypted_access_token, token_expiry,
		          selected_calendar_id, selected_calendar_name, sync_token,
		          sync_mode, target_calendar_id,
		          sync_calendar, scrape_gmail, gmail_enabled, needs_reconnect,
		          gmail_last_checked_at, last_sync_at, last_error, created_at, updated_at
	`, id, g.UserID, email, g.EncryptedRefreshToken, g.EncryptedAccessToken, g.TokenExpiry,
		g.SelectedCalendarID, g.SelectedCalendarName, g.SyncToken,
		syncMode, targetCal,
		g.SyncCalendar, scrapeGmail, gmailEnabled, g.NeedsReconnect,
		g.GmailLastCheckedAt, g.LastSyncAt, g.LastError,
	).Scan(
		&out.ID, &out.UserID, &out.GoogleEmail, &out.EncryptedRefreshToken, &out.EncryptedAccessToken, &out.TokenExpiry,
		&out.SelectedCalendarID, &out.SelectedCalendarName, &out.SyncToken,
		&out.SyncMode, &out.TargetCalendarID,
		&out.SyncCalendar, &out.ScrapeGmail, &out.GmailEnabled, &out.NeedsReconnect,
		&out.GmailLastCheckedAt, &out.LastSyncAt, &out.LastError, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *PostgresStore) GetGoogleIntegration(ctx context.Context, id string) (*GoogleIntegration, error) {
	var out GoogleIntegration
	err := s.pool.QueryRow(ctx, `
		SELECT id, user_id, google_email, encrypted_refresh_token, encrypted_access_token, token_expiry,
		       selected_calendar_id, selected_calendar_name, sync_token,
		       sync_mode, target_calendar_id,
		       sync_calendar, scrape_gmail, gmail_enabled, needs_reconnect,
		       gmail_last_checked_at, last_sync_at, last_error, created_at, updated_at
		FROM calendar.google_integrations WHERE id = $1
	`, id).Scan(
		&out.ID, &out.UserID, &out.GoogleEmail, &out.EncryptedRefreshToken, &out.EncryptedAccessToken, &out.TokenExpiry,
		&out.SelectedCalendarID, &out.SelectedCalendarName, &out.SyncToken,
		&out.SyncMode, &out.TargetCalendarID,
		&out.SyncCalendar, &out.ScrapeGmail, &out.GmailEnabled, &out.NeedsReconnect,
		&out.GmailLastCheckedAt, &out.LastSyncAt, &out.LastError, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *PostgresStore) ListGoogleIntegrations(ctx context.Context) ([]GoogleIntegration, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, user_id, google_email, encrypted_refresh_token, encrypted_access_token, token_expiry,
		       selected_calendar_id, selected_calendar_name, sync_token,
		       sync_mode, target_calendar_id,
		       sync_calendar, scrape_gmail, gmail_enabled, needs_reconnect,
		       gmail_last_checked_at, last_sync_at, last_error, created_at, updated_at
		FROM calendar.google_integrations
		ORDER BY sync_calendar DESC, created_at ASC, google_email ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []GoogleIntegration
	for rows.Next() {
		var g GoogleIntegration
		if err := rows.Scan(
			&g.ID, &g.UserID, &g.GoogleEmail, &g.EncryptedRefreshToken, &g.EncryptedAccessToken, &g.TokenExpiry,
			&g.SelectedCalendarID, &g.SelectedCalendarName, &g.SyncToken,
			&g.SyncMode, &g.TargetCalendarID,
			&g.SyncCalendar, &g.ScrapeGmail, &g.GmailEnabled, &g.NeedsReconnect,
			&g.GmailLastCheckedAt, &g.LastSyncAt, &g.LastError, &g.CreatedAt, &g.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *PostgresStore) GetActiveGoogleIntegration(ctx context.Context) (*GoogleIntegration, error) {
	var out GoogleIntegration
	err := s.pool.QueryRow(ctx, `
		SELECT id, user_id, google_email, encrypted_refresh_token, encrypted_access_token, token_expiry,
		       selected_calendar_id, selected_calendar_name, sync_token,
		       sync_mode, target_calendar_id,
		       sync_calendar, scrape_gmail, gmail_enabled, needs_reconnect,
		       gmail_last_checked_at, last_sync_at, last_error, created_at, updated_at
		FROM calendar.google_integrations
		ORDER BY (sync_calendar AND sync_mode = 'bidirectional_sync') DESC, sync_calendar DESC, updated_at DESC
		LIMIT 1
	`).Scan(
		&out.ID, &out.UserID, &out.GoogleEmail, &out.EncryptedRefreshToken, &out.EncryptedAccessToken, &out.TokenExpiry,
		&out.SelectedCalendarID, &out.SelectedCalendarName, &out.SyncToken,
		&out.SyncMode, &out.TargetCalendarID,
		&out.SyncCalendar, &out.ScrapeGmail, &out.GmailEnabled, &out.NeedsReconnect,
		&out.GmailLastCheckedAt, &out.LastSyncAt, &out.LastError, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *PostgresStore) DeleteGoogleIntegration(ctx context.Context, idOrUserID string) error {
	if idOrUserID == "" {
		_, err := s.pool.Exec(ctx, `DELETE FROM calendar.google_integrations`)
		return err
	}
	_, err := s.pool.Exec(ctx, `DELETE FROM calendar.google_integrations WHERE id=$1 OR user_id=$1 OR LOWER(google_email)=LOWER($1)`, idOrUserID)
	return err
}

func (s *PostgresStore) UpsertTriageItem(ctx context.Context, item *TriageItem) (*TriageItem, error) {
	id := item.ID
	if id == "" {
		id = newID("trg")
	}
	status := item.Status
	if status == "" {
		status = TriageStatusPending
	}
	var out TriageItem
	err := s.pool.QueryRow(ctx, `
		INSERT INTO calendar.ai_triage_items (
			id, source, source_ref, source_subject, source_snippet, title, description, location,
			start_at, end_at, all_day, timezone, confidence, conflict_warning, status, approved_event_id, created_by
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17)
		ON CONFLICT (source, source_ref) WHERE source_ref <> '' DO UPDATE SET
			updated_at = calendar.ai_triage_items.updated_at
		RETURNING id, source, source_ref, source_subject, source_snippet, title, description, location,
		          start_at, end_at, all_day, timezone, confidence, conflict_warning, status, approved_event_id,
		          created_by, created_at, updated_at
	`, id, item.Source, item.SourceRef, item.SourceSubject, item.SourceSnippet, item.Title, item.Description, item.Location,
		item.StartAt.UTC(), item.EndAt.UTC(), item.AllDay, item.Timezone, item.Confidence, item.ConflictWarning,
		status, item.ApprovedEventID, item.CreatedBy,
	).Scan(
		&out.ID, &out.Source, &out.SourceRef, &out.SourceSubject, &out.SourceSnippet, &out.Title, &out.Description, &out.Location,
		&out.StartAt, &out.EndAt, &out.AllDay, &out.Timezone, &out.Confidence, &out.ConflictWarning,
		&out.Status, &out.ApprovedEventID, &out.CreatedBy, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *PostgresStore) GetTriageItem(ctx context.Context, id string) (*TriageItem, error) {
	var out TriageItem
	err := s.pool.QueryRow(ctx, `
		SELECT id, source, source_ref, source_subject, source_snippet, title, description, location,
		       start_at, end_at, all_day, timezone, confidence, conflict_warning, status, approved_event_id,
		       created_by, created_at, updated_at
		FROM calendar.ai_triage_items WHERE id=$1
	`, id).Scan(
		&out.ID, &out.Source, &out.SourceRef, &out.SourceSubject, &out.SourceSnippet, &out.Title, &out.Description, &out.Location,
		&out.StartAt, &out.EndAt, &out.AllDay, &out.Timezone, &out.Confidence, &out.ConflictWarning,
		&out.Status, &out.ApprovedEventID, &out.CreatedBy, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *PostgresStore) ListTriageItems(ctx context.Context, status string) ([]TriageItem, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, source, source_ref, source_subject, source_snippet, title, description, location,
		       start_at, end_at, all_day, timezone, confidence, conflict_warning, status, approved_event_id,
		       created_by, created_at, updated_at
		FROM calendar.ai_triage_items
		WHERE ($1 = '' OR status = $1)
		ORDER BY start_at ASC
	`, status)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TriageItem
	for rows.Next() {
		var it TriageItem
		if err := rows.Scan(
			&it.ID, &it.Source, &it.SourceRef, &it.SourceSubject, &it.SourceSnippet, &it.Title, &it.Description, &it.Location,
			&it.StartAt, &it.EndAt, &it.AllDay, &it.Timezone, &it.Confidence, &it.ConflictWarning,
			&it.Status, &it.ApprovedEventID, &it.CreatedBy, &it.CreatedAt, &it.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func (s *PostgresStore) UpdateTriageStatus(ctx context.Context, id, status, approvedEventID string) (*TriageItem, error) {
	var out TriageItem
	err := s.pool.QueryRow(ctx, `
		UPDATE calendar.ai_triage_items
		SET status=$2, approved_event_id=CASE WHEN $3 <> '' THEN $3 ELSE approved_event_id END, updated_at=NOW()
		WHERE id=$1
		RETURNING id, source, source_ref, source_subject, source_snippet, title, description, location,
		          start_at, end_at, all_day, timezone, confidence, conflict_warning, status, approved_event_id,
		          created_by, created_at, updated_at
	`, id, status, approvedEventID).Scan(
		&out.ID, &out.Source, &out.SourceRef, &out.SourceSubject, &out.SourceSnippet, &out.Title, &out.Description, &out.Location,
		&out.StartAt, &out.EndAt, &out.AllDay, &out.Timezone, &out.Confidence, &out.ConflictWarning,
		&out.Status, &out.ApprovedEventID, &out.CreatedBy, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *PostgresStore) CreateICSFeed(ctx context.Context, feed *ICSFeed) (*ICSFeed, error) {
	id := feed.ID
	if id == "" {
		id = newID("ics")
	}
	targetCal := strings.TrimSpace(feed.TargetCalendarID)
	if targetCal == "" {
		targetCal = MainCalendarID
	}
	syncMode := strings.TrimSpace(feed.SyncMode)
	if syncMode == "" {
		syncMode = SyncModeOneWayImport
	}
	var out ICSFeed
	err := s.pool.QueryRow(ctx, `
		INSERT INTO calendar.ics_feeds (
			id, name, label, encrypted_url, owner_profile_id, target_calendar_id, sync_mode,
			privacy_mode, push_to_google, mirror_to_google, blocks_booking, enabled, created_by
		)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)
		RETURNING id, name, label, encrypted_url, owner_profile_id, target_calendar_id, sync_mode,
		          privacy_mode, push_to_google, mirror_to_google, blocks_booking, enabled,
		          last_fetched_at, last_etag, last_error, created_by, created_at, updated_at
	`, id, feed.Name, feed.Label, feed.EncryptedURL, feed.OwnerProfileID, targetCal, syncMode,
		feed.PrivacyMode, feed.PushToGoogle, feed.MirrorToGoogle, feed.BlocksBooking, feed.Enabled, feed.CreatedBy).Scan(
		&out.ID, &out.Name, &out.Label, &out.EncryptedURL, &out.OwnerProfileID, &out.TargetCalendarID, &out.SyncMode,
		&out.PrivacyMode, &out.PushToGoogle, &out.MirrorToGoogle, &out.BlocksBooking, &out.Enabled,
		&out.LastFetchedAt, &out.LastETag, &out.LastError, &out.CreatedBy, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *PostgresStore) UpdateICSFeed(ctx context.Context, feed *ICSFeed) (*ICSFeed, error) {
	targetCal := strings.TrimSpace(feed.TargetCalendarID)
	if targetCal == "" {
		targetCal = MainCalendarID
	}
	syncMode := strings.TrimSpace(feed.SyncMode)
	if syncMode == "" {
		syncMode = SyncModeOneWayImport
	}
	var out ICSFeed
	err := s.pool.QueryRow(ctx, `
		UPDATE calendar.ics_feeds SET
			name=$2, label=$3, encrypted_url=$4, owner_profile_id=$5, target_calendar_id=$6, sync_mode=$7,
			privacy_mode=$8, push_to_google=$9, mirror_to_google=$10, blocks_booking=$11, enabled=$12,
			last_fetched_at=$13, last_etag=$14, last_error=$15, updated_at=NOW()
		WHERE id=$1
		RETURNING id, name, label, encrypted_url, owner_profile_id, target_calendar_id, sync_mode,
		          privacy_mode, push_to_google, mirror_to_google, blocks_booking, enabled,
		          last_fetched_at, last_etag, last_error, created_by, created_at, updated_at
	`, feed.ID, feed.Name, feed.Label, feed.EncryptedURL, feed.OwnerProfileID, targetCal, syncMode,
		feed.PrivacyMode, feed.PushToGoogle, feed.MirrorToGoogle, feed.BlocksBooking, feed.Enabled,
		feed.LastFetchedAt, feed.LastETag, feed.LastError).Scan(
		&out.ID, &out.Name, &out.Label, &out.EncryptedURL, &out.OwnerProfileID, &out.TargetCalendarID, &out.SyncMode,
		&out.PrivacyMode, &out.PushToGoogle, &out.MirrorToGoogle, &out.BlocksBooking, &out.Enabled,
		&out.LastFetchedAt, &out.LastETag, &out.LastError, &out.CreatedBy, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *PostgresStore) GetICSFeed(ctx context.Context, id string) (*ICSFeed, error) {
	var out ICSFeed
	err := s.pool.QueryRow(ctx, `
		SELECT id, name, label, encrypted_url, owner_profile_id, target_calendar_id, sync_mode,
		       privacy_mode, push_to_google, mirror_to_google, blocks_booking, enabled,
		       last_fetched_at, last_etag, last_error, created_by, created_at, updated_at
		FROM calendar.ics_feeds WHERE id=$1
	`, id).Scan(
		&out.ID, &out.Name, &out.Label, &out.EncryptedURL, &out.OwnerProfileID, &out.TargetCalendarID, &out.SyncMode,
		&out.PrivacyMode, &out.PushToGoogle, &out.MirrorToGoogle, &out.BlocksBooking, &out.Enabled,
		&out.LastFetchedAt, &out.LastETag, &out.LastError, &out.CreatedBy, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *PostgresStore) ListICSFeeds(ctx context.Context) ([]ICSFeed, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, name, label, encrypted_url, owner_profile_id, target_calendar_id, sync_mode,
		       privacy_mode, push_to_google, mirror_to_google, blocks_booking, enabled,
		       last_fetched_at, last_etag, last_error, created_by, created_at, updated_at
		FROM calendar.ics_feeds ORDER BY created_at ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ICSFeed
	for rows.Next() {
		var f ICSFeed
		if err := rows.Scan(
			&f.ID, &f.Name, &f.Label, &f.EncryptedURL, &f.OwnerProfileID, &f.TargetCalendarID, &f.SyncMode,
			&f.PrivacyMode, &f.PushToGoogle, &f.MirrorToGoogle, &f.BlocksBooking, &f.Enabled,
			&f.LastFetchedAt, &f.LastETag, &f.LastError, &f.CreatedBy, &f.CreatedAt, &f.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *PostgresStore) DeleteICSFeed(ctx context.Context, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM calendar.ics_feeds WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) CreateBookingLink(ctx context.Context, link *BookingLink) (*BookingLink, error) {
	id := link.ID
	if id == "" {
		id = newID("blk")
	}
	availBytes, _ := json.Marshal(link.Availability)
	var out BookingLink
	var rawAvail []byte
	err := s.pool.QueryRow(ctx, `
		INSERT INTO calendar.booking_links (
			id, slug, title, description, owner_user_id, duration_minutes, buffer_minutes,
			horizon_days, timezone, availability_json, requires_approval, active
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
		RETURNING id, slug, title, description, owner_user_id, duration_minutes, buffer_minutes,
		          horizon_days, timezone, availability_json, requires_approval, active, created_at, updated_at
	`, id, strings.ToLower(strings.TrimSpace(link.Slug)), link.Title, link.Description, link.OwnerUserID,
		link.DurationMinutes, link.BufferMinutes, link.HorizonDays, link.Timezone, availBytes, link.RequiresApproval, link.Active,
	).Scan(
		&out.ID, &out.Slug, &out.Title, &out.Description, &out.OwnerUserID, &out.DurationMinutes, &out.BufferMinutes,
		&out.HorizonDays, &out.Timezone, &rawAvail, &out.RequiresApproval, &out.Active, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		if strings.Contains(err.Error(), "duplicate key") {
			return nil, ErrConflict
		}
		return nil, err
	}
	_ = json.Unmarshal(rawAvail, &out.Availability)
	return &out, nil
}

func (s *PostgresStore) UpdateBookingLink(ctx context.Context, link *BookingLink) (*BookingLink, error) {
	availBytes, _ := json.Marshal(link.Availability)
	var out BookingLink
	var rawAvail []byte
	err := s.pool.QueryRow(ctx, `
		UPDATE calendar.booking_links SET
			slug=$2, title=$3, description=$4, duration_minutes=$5, buffer_minutes=$6,
			horizon_days=$7, timezone=$8, availability_json=$9, requires_approval=$10, active=$11, updated_at=NOW()
		WHERE id=$1
		RETURNING id, slug, title, description, owner_user_id, duration_minutes, buffer_minutes,
		          horizon_days, timezone, availability_json, requires_approval, active, created_at, updated_at
	`, link.ID, strings.ToLower(strings.TrimSpace(link.Slug)), link.Title, link.Description,
		link.DurationMinutes, link.BufferMinutes, link.HorizonDays, link.Timezone, availBytes, link.RequiresApproval, link.Active,
	).Scan(
		&out.ID, &out.Slug, &out.Title, &out.Description, &out.OwnerUserID, &out.DurationMinutes, &out.BufferMinutes,
		&out.HorizonDays, &out.Timezone, &rawAvail, &out.RequiresApproval, &out.Active, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		if strings.Contains(err.Error(), "duplicate key") {
			return nil, ErrConflict
		}
		return nil, err
	}
	_ = json.Unmarshal(rawAvail, &out.Availability)
	return &out, nil
}

func (s *PostgresStore) GetBookingLink(ctx context.Context, id string) (*BookingLink, error) {
	var out BookingLink
	var rawAvail []byte
	err := s.pool.QueryRow(ctx, `
		SELECT id, slug, title, description, owner_user_id, duration_minutes, buffer_minutes,
		       horizon_days, timezone, availability_json, requires_approval, active, created_at, updated_at
		FROM calendar.booking_links WHERE id=$1
	`, id).Scan(
		&out.ID, &out.Slug, &out.Title, &out.Description, &out.OwnerUserID, &out.DurationMinutes, &out.BufferMinutes,
		&out.HorizonDays, &out.Timezone, &rawAvail, &out.RequiresApproval, &out.Active, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(rawAvail, &out.Availability)
	return &out, nil
}

func (s *PostgresStore) GetBookingLinkBySlug(ctx context.Context, slug string) (*BookingLink, error) {
	var out BookingLink
	var rawAvail []byte
	err := s.pool.QueryRow(ctx, `
		SELECT id, slug, title, description, owner_user_id, duration_minutes, buffer_minutes,
		       horizon_days, timezone, availability_json, requires_approval, active, created_at, updated_at
		FROM calendar.booking_links WHERE slug=$1
	`, strings.ToLower(strings.TrimSpace(slug))).Scan(
		&out.ID, &out.Slug, &out.Title, &out.Description, &out.OwnerUserID, &out.DurationMinutes, &out.BufferMinutes,
		&out.HorizonDays, &out.Timezone, &rawAvail, &out.RequiresApproval, &out.Active, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(rawAvail, &out.Availability)
	return &out, nil
}

func (s *PostgresStore) ListBookingLinks(ctx context.Context, activeOnly bool) ([]BookingLink, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, slug, title, description, owner_user_id, duration_minutes, buffer_minutes,
		       horizon_days, timezone, availability_json, requires_approval, active, created_at, updated_at
		FROM calendar.booking_links
		WHERE ($1::bool = FALSE OR active = TRUE)
		ORDER BY slug ASC
	`, activeOnly)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BookingLink
	for rows.Next() {
		var l BookingLink
		var rawAvail []byte
		if err := rows.Scan(
			&l.ID, &l.Slug, &l.Title, &l.Description, &l.OwnerUserID, &l.DurationMinutes, &l.BufferMinutes,
			&l.HorizonDays, &l.Timezone, &rawAvail, &l.RequiresApproval, &l.Active, &l.CreatedAt, &l.UpdatedAt,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(rawAvail, &l.Availability)
		out = append(out, l)
	}
	return out, rows.Err()
}

func (s *PostgresStore) DeleteBookingLink(ctx context.Context, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM calendar.booking_links WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) CreateBooking(ctx context.Context, b *Booking) (*Booking, error) {
	id := b.ID
	if id == "" {
		id = newID("bkg")
	}
	var out Booking
	err := s.pool.QueryRow(ctx, `
		INSERT INTO calendar.bookings (id, booking_link_id, event_id, guest_name, guest_email, guest_notes, start_at, end_at, status)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
		RETURNING id, booking_link_id, event_id, guest_name, guest_email, guest_notes, start_at, end_at, status, created_at
	`, id, b.BookingLinkID, b.EventID, b.GuestName, b.GuestEmail, b.GuestNotes, b.StartAt.UTC(), b.EndAt.UTC(), b.Status).Scan(
		&out.ID, &out.BookingLinkID, &out.EventID, &out.GuestName, &out.GuestEmail, &out.GuestNotes, &out.StartAt, &out.EndAt, &out.Status, &out.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *PostgresStore) GetBooking(ctx context.Context, id string) (*Booking, error) {
	var out Booking
	err := s.pool.QueryRow(ctx, `
		SELECT id, booking_link_id, event_id, guest_name, guest_email, guest_notes, start_at, end_at, status, created_at
		FROM calendar.bookings WHERE id=$1
	`, id).Scan(
		&out.ID, &out.BookingLinkID, &out.EventID, &out.GuestName, &out.GuestEmail, &out.GuestNotes, &out.StartAt, &out.EndAt, &out.Status, &out.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *PostgresStore) ListBookings(ctx context.Context, bookingLinkID string) ([]Booking, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, booking_link_id, event_id, guest_name, guest_email, guest_notes, start_at, end_at, status, created_at
		FROM calendar.bookings
		WHERE ($1 = '' OR booking_link_id = $1)
		ORDER BY start_at ASC
	`, bookingLinkID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Booking
	for rows.Next() {
		var b Booking
		if err := rows.Scan(
			&b.ID, &b.BookingLinkID, &b.EventID, &b.GuestName, &b.GuestEmail, &b.GuestNotes, &b.StartAt, &b.EndAt, &b.Status, &b.CreatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *PostgresStore) CreateContributorAvailability(ctx context.Context, a *ContributorAvailability) (*ContributorAvailability, error) {
	id := a.ID
	if id == "" {
		id = newID("cav")
	}
	var out ContributorAvailability
	err := s.pool.QueryRow(ctx, `
		INSERT INTO calendar.contributor_availability (id, contributor_user_id, title, kind, start_at, end_at, rrule, source, notes)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
		RETURNING id, contributor_user_id, title, kind, start_at, end_at, rrule, source, notes, created_at, updated_at
	`, id, a.ContributorUserID, a.Title, a.Kind, a.StartAt.UTC(), a.EndAt.UTC(), a.RRule, a.Source, a.Notes).Scan(
		&out.ID, &out.ContributorUserID, &out.Title, &out.Kind, &out.StartAt, &out.EndAt, &out.RRule, &out.Source, &out.Notes, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *PostgresStore) UpdateContributorAvailability(ctx context.Context, a *ContributorAvailability) (*ContributorAvailability, error) {
	var out ContributorAvailability
	err := s.pool.QueryRow(ctx, `
		UPDATE calendar.contributor_availability SET
			title=$2, kind=$3, start_at=$4, end_at=$5, rrule=$6, notes=$7, updated_at=NOW()
		WHERE id=$1
		RETURNING id, contributor_user_id, title, kind, start_at, end_at, rrule, source, notes, created_at, updated_at
	`, a.ID, a.Title, a.Kind, a.StartAt.UTC(), a.EndAt.UTC(), a.RRule, a.Notes).Scan(
		&out.ID, &out.ContributorUserID, &out.Title, &out.Kind, &out.StartAt, &out.EndAt, &out.RRule, &out.Source, &out.Notes, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *PostgresStore) GetContributorAvailability(ctx context.Context, id string) (*ContributorAvailability, error) {
	var out ContributorAvailability
	err := s.pool.QueryRow(ctx, `
		SELECT id, contributor_user_id, title, kind, start_at, end_at, rrule, source, notes, created_at, updated_at
		FROM calendar.contributor_availability WHERE id=$1
	`, id).Scan(
		&out.ID, &out.ContributorUserID, &out.Title, &out.Kind, &out.StartAt, &out.EndAt, &out.RRule, &out.Source, &out.Notes, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *PostgresStore) ListContributorAvailability(ctx context.Context, contributorUserID string, start, end time.Time) ([]ContributorAvailability, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT a.id, a.contributor_user_id, COALESCE(p.display_name, ''), a.title, a.kind,
		       a.start_at, a.end_at, a.rrule, a.source, a.notes, a.created_at, a.updated_at
		FROM calendar.contributor_availability a
		LEFT JOIN calendar.profiles p ON p.user_id = a.contributor_user_id
		WHERE ($1 = '' OR a.contributor_user_id = $1)
		  AND (a.rrule <> '' OR (($2::timestamptz IS NULL OR a.end_at >= $2) AND ($3::timestamptz IS NULL OR a.start_at < $3)))
		ORDER BY a.start_at ASC
	`, contributorUserID, nullTime(start), nullTime(end))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ContributorAvailability
	for rows.Next() {
		var a ContributorAvailability
		if err := rows.Scan(
			&a.ID, &a.ContributorUserID, &a.ContributorName, &a.Title, &a.Kind,
			&a.StartAt, &a.EndAt, &a.RRule, &a.Source, &a.Notes, &a.CreatedAt, &a.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *PostgresStore) DeleteContributorAvailability(ctx context.Context, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM calendar.contributor_availability WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) CreateShiftRequest(ctx context.Context, sr *ShiftRequest) (*ShiftRequest, error) {
	id := sr.ID
	if id == "" {
		id = newID("shf")
	}
	status := sr.Status
	if status == "" {
		status = ShiftStatusPending
	}
	var out ShiftRequest
	err := s.pool.QueryRow(ctx, `
		INSERT INTO calendar.shift_requests (id, contributor_user_id, requested_by, title, notes, location, start_at, end_at, status, event_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
		RETURNING id, contributor_user_id, requested_by, title, notes, location, start_at, end_at, status, event_id, responded_at, created_at, updated_at
	`, id, sr.ContributorUserID, sr.RequestedBy, sr.Title, sr.Notes, sr.Location, sr.StartAt.UTC(), sr.EndAt.UTC(), status, sr.EventID).Scan(
		&out.ID, &out.ContributorUserID, &out.RequestedBy, &out.Title, &out.Notes, &out.Location,
		&out.StartAt, &out.EndAt, &out.Status, &out.EventID, &out.RespondedAt, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *PostgresStore) UpdateShiftRequest(ctx context.Context, sr *ShiftRequest) (*ShiftRequest, error) {
	var out ShiftRequest
	err := s.pool.QueryRow(ctx, `
		UPDATE calendar.shift_requests SET
			title=$2, notes=$3, location=$4, start_at=$5, end_at=$6, status=$7, event_id=$8, responded_at=$9, updated_at=NOW()
		WHERE id=$1
		RETURNING id, contributor_user_id, requested_by, title, notes, location, start_at, end_at, status, event_id, responded_at, created_at, updated_at
	`, sr.ID, sr.Title, sr.Notes, sr.Location, sr.StartAt.UTC(), sr.EndAt.UTC(), sr.Status, sr.EventID, sr.RespondedAt).Scan(
		&out.ID, &out.ContributorUserID, &out.RequestedBy, &out.Title, &out.Notes, &out.Location,
		&out.StartAt, &out.EndAt, &out.Status, &out.EventID, &out.RespondedAt, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *PostgresStore) GetShiftRequest(ctx context.Context, id string) (*ShiftRequest, error) {
	var out ShiftRequest
	err := s.pool.QueryRow(ctx, `
		SELECT id, contributor_user_id, requested_by, title, notes, location, start_at, end_at, status, event_id, responded_at, created_at, updated_at
		FROM calendar.shift_requests WHERE id=$1
	`, id).Scan(
		&out.ID, &out.ContributorUserID, &out.RequestedBy, &out.Title, &out.Notes, &out.Location,
		&out.StartAt, &out.EndAt, &out.Status, &out.EventID, &out.RespondedAt, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *PostgresStore) ListShiftRequests(ctx context.Context, contributorUserID string) ([]ShiftRequest, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT s.id, s.contributor_user_id, COALESCE(p.display_name, ''), s.requested_by, s.title, s.notes, s.location,
		       s.start_at, s.end_at, s.status, s.event_id, s.responded_at, s.created_at, s.updated_at
		FROM calendar.shift_requests s
		LEFT JOIN calendar.profiles p ON p.user_id = s.contributor_user_id
		WHERE ($1 = '' OR s.contributor_user_id = $1)
		ORDER BY s.start_at ASC
	`, contributorUserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ShiftRequest
	for rows.Next() {
		var sr ShiftRequest
		if err := rows.Scan(
			&sr.ID, &sr.ContributorUserID, &sr.ContributorName, &sr.RequestedBy, &sr.Title, &sr.Notes, &sr.Location,
			&sr.StartAt, &sr.EndAt, &sr.Status, &sr.EventID, &sr.RespondedAt, &sr.CreatedAt, &sr.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, sr)
	}
	return out, rows.Err()
}

func (s *PostgresStore) DeleteShiftRequest(ctx context.Context, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM calendar.shift_requests WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func nullTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	u := t.UTC()
	return &u
}

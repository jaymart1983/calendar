-- migrate:up
-- Calendar domain schema: unified household calendar, Google Calendar/Gmail integration,
-- M365 ICS busy mirroring, public booking links, and scoped contributor scheduling.
-- Strictly enforces 5-role least privilege; auth and encrypted secret tables are revoked
-- from calendar_readonly and calendar_explorer.

CREATE SCHEMA IF NOT EXISTS calendar AUTHORIZATION calendar_owner;

REVOKE ALL ON SCHEMA calendar FROM PUBLIC;
GRANT USAGE ON SCHEMA calendar TO calendar_app, calendar_worker, calendar_explorer, calendar_readonly;

-- 1. Domain profiles (extends auth.users with calendar domain roles & preferences)
CREATE TABLE IF NOT EXISTS calendar.profiles (
    user_id      TEXT PRIMARY KEY,
    email        TEXT NOT NULL UNIQUE,
    display_name TEXT NOT NULL DEFAULT '',
    domain_role  TEXT NOT NULL DEFAULT 'member'
                 CHECK (domain_role IN ('admin', 'member', 'contributor')),
    timezone     TEXT NOT NULL DEFAULT 'America/Chicago',
    color        TEXT NOT NULL DEFAULT '#2563eb',
    invited_by   TEXT NOT NULL DEFAULT '',
    active       BOOLEAN NOT NULL DEFAULT TRUE,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE calendar.profiles IS 'Domain-level user profiles and role scoping (admin, member, contributor) separate from auth.users.';
COMMENT ON COLUMN calendar.profiles.domain_role IS 'Calendar domain role: admin, member (household), or contributor (strictly scoped babysitter/helper).';
COMMENT ON COLUMN calendar.profiles.timezone IS 'Preferred IANA timezone identifier for displaying events and parsing AI imports.';

-- 2. Unified calendar events
CREATE TABLE IF NOT EXISTS calendar.events (
    id                   TEXT PRIMARY KEY,
    title                TEXT NOT NULL,
    description          TEXT NOT NULL DEFAULT '',
    location             TEXT NOT NULL DEFAULT '',
    start_at             TIMESTAMPTZ NOT NULL,
    end_at               TIMESTAMPTZ NOT NULL,
    all_day              BOOLEAN NOT NULL DEFAULT FALSE,
    timezone             TEXT NOT NULL DEFAULT 'America/Chicago',
    rrule                TEXT NOT NULL DEFAULT '',
    source               TEXT NOT NULL DEFAULT 'local'
                         CHECK (source IN ('local', 'google', 'm365_busy', 'babysitter', 'booking', 'ai_email', 'ai_screenshot')),
    visibility           TEXT NOT NULL DEFAULT 'household'
                         CHECK (visibility IN ('household', 'busy_only', 'contributor_only')),
    external_id          TEXT NOT NULL DEFAULT '',
    external_etag        TEXT NOT NULL DEFAULT '',
    external_calendar_id TEXT NOT NULL DEFAULT '',
    ics_feed_id          TEXT NOT NULL DEFAULT '',
    owner_user_id        TEXT NOT NULL DEFAULT '',
    created_by           TEXT NOT NULL DEFAULT '',
    status               TEXT NOT NULL DEFAULT 'confirmed'
                         CHECK (status IN ('confirmed', 'tentative', 'cancelled')),
    metadata             JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CHECK (end_at >= start_at)
);

CREATE INDEX IF NOT EXISTS idx_calendar_events_range ON calendar.events (start_at, end_at) WHERE status <> 'cancelled';
CREATE INDEX IF NOT EXISTS idx_calendar_events_source ON calendar.events (source);
CREATE INDEX IF NOT EXISTS idx_calendar_events_external ON calendar.events (external_calendar_id, external_id) WHERE external_id <> '';
CREATE INDEX IF NOT EXISTS idx_calendar_events_ics_feed ON calendar.events (ics_feed_id) WHERE ics_feed_id <> '';

COMMENT ON TABLE calendar.events IS 'Unified household calendar events across local, Google sync, M365 busy feeds, bookings, babysitter shifts, and AI imports.';
COMMENT ON COLUMN calendar.events.source IS 'Origin of the event: local, google, m365_busy, babysitter, booking, ai_email, or ai_screenshot.';
COMMENT ON COLUMN calendar.events.rrule IS 'Optional RFC 5545 recurrence rule (e.g., FREQ=WEEKLY;BYDAY=MO,WE,FR).';
COMMENT ON COLUMN calendar.events.external_id IS 'External provider event ID used for bidirectional sync and loop prevention.';

-- 3. Admin Google Calendar + Gmail incremental OAuth integration (contains encrypted tokens)
CREATE TABLE IF NOT EXISTS calendar.google_integrations (
    id                      TEXT PRIMARY KEY,
    user_id                 TEXT NOT NULL UNIQUE,
    google_email            TEXT NOT NULL DEFAULT '',
    encrypted_refresh_token TEXT NOT NULL DEFAULT '',
    encrypted_access_token  TEXT NOT NULL DEFAULT '',
    token_expiry            TIMESTAMPTZ,
    selected_calendar_id    TEXT NOT NULL DEFAULT '',
    selected_calendar_name  TEXT NOT NULL DEFAULT '',
    sync_token              TEXT NOT NULL DEFAULT '',
    gmail_enabled           BOOLEAN NOT NULL DEFAULT TRUE,
    gmail_last_checked_at   TIMESTAMPTZ,
    last_sync_at            TIMESTAMPTZ,
    last_error              TEXT NOT NULL DEFAULT '',
    created_at              TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at              TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE calendar.google_integrations IS 'Admin Google Calendar and Gmail OAuth tokens encrypted at rest with AES-256-GCM.';
COMMENT ON COLUMN calendar.google_integrations.encrypted_refresh_token IS 'AES-256-GCM ciphertext of Google OAuth refresh token.';
COMMENT ON COLUMN calendar.google_integrations.selected_calendar_id IS 'Shared Google Calendar ID selected by household admin for bidirectional sync.';

-- 4. AI Triage Inbox items (extracted from Gmail schedule monitor or screenshots)
CREATE TABLE IF NOT EXISTS calendar.ai_triage_items (
    id                TEXT PRIMARY KEY,
    source            TEXT NOT NULL DEFAULT 'gmail'
                      CHECK (source IN ('gmail', 'screenshot')),
    source_ref        TEXT NOT NULL DEFAULT '',
    source_subject    TEXT NOT NULL DEFAULT '',
    source_snippet    TEXT NOT NULL DEFAULT '',
    title             TEXT NOT NULL,
    description       TEXT NOT NULL DEFAULT '',
    location          TEXT NOT NULL DEFAULT '',
    start_at          TIMESTAMPTZ NOT NULL,
    end_at            TIMESTAMPTZ NOT NULL,
    all_day           BOOLEAN NOT NULL DEFAULT FALSE,
    timezone          TEXT NOT NULL DEFAULT 'America/Chicago',
    confidence        DOUBLE PRECISION NOT NULL DEFAULT 0.0,
    conflict_warning  TEXT NOT NULL DEFAULT '',
    status            TEXT NOT NULL DEFAULT 'pending'
                      CHECK (status IN ('pending', 'approved', 'dismissed')),
    approved_event_id TEXT NOT NULL DEFAULT '',
    created_by        TEXT NOT NULL DEFAULT '',
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_calendar_triage_status ON calendar.ai_triage_items (status, start_at);
CREATE UNIQUE INDEX IF NOT EXISTS idx_calendar_triage_source_ref ON calendar.ai_triage_items (source, source_ref) WHERE source_ref <> '';

COMMENT ON TABLE calendar.ai_triage_items IS 'Candidate calendar events extracted by Gemini from Gmail messages or screenshots awaiting household approval.';
COMMENT ON COLUMN calendar.ai_triage_items.confidence IS 'Model confidence score between 0.0 and 1.0.';
COMMENT ON COLUMN calendar.ai_triage_items.conflict_warning IS 'Summary of overlapping household events detected at extraction time.';

-- 5. M365 / external published ICS feeds (contains encrypted secret ICS URLs)
CREATE TABLE IF NOT EXISTS calendar.ics_feeds (
    id              TEXT PRIMARY KEY,
    name            TEXT NOT NULL,
    label           TEXT NOT NULL DEFAULT 'Busy — Work',
    encrypted_url   TEXT NOT NULL,
    privacy_mode    TEXT NOT NULL DEFAULT 'busy_only'
                    CHECK (privacy_mode IN ('busy_only', 'full_title')),
    push_to_google  BOOLEAN NOT NULL DEFAULT TRUE,
    enabled         BOOLEAN NOT NULL DEFAULT TRUE,
    last_fetched_at TIMESTAMPTZ,
    last_etag       TEXT NOT NULL DEFAULT '',
    last_error      TEXT NOT NULL DEFAULT '',
    created_by      TEXT NOT NULL DEFAULT '',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE calendar.ics_feeds IS 'Published external ICS feeds (e.g. Microsoft 365) mirrored as busy blocks; URLs encrypted with AES-256-GCM.';
COMMENT ON COLUMN calendar.ics_feeds.privacy_mode IS 'busy_only masks event titles using label; full_title mirrors upstream summaries.';

-- 6. Public booking links (/book/[slug])
CREATE TABLE IF NOT EXISTS calendar.booking_links (
    id                TEXT PRIMARY KEY,
    slug              TEXT NOT NULL UNIQUE,
    title             TEXT NOT NULL,
    description       TEXT NOT NULL DEFAULT '',
    owner_user_id     TEXT NOT NULL,
    duration_minutes  INTEGER NOT NULL DEFAULT 30
                      CHECK (duration_minutes IN (15, 30, 45, 60, 90)),
    buffer_minutes    INTEGER NOT NULL DEFAULT 15
                      CHECK (buffer_minutes >= 0 AND buffer_minutes <= 120),
    horizon_days      INTEGER NOT NULL DEFAULT 14
                      CHECK (horizon_days >= 1 AND horizon_days <= 90),
    timezone          TEXT NOT NULL DEFAULT 'America/Chicago',
    availability_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    requires_approval BOOLEAN NOT NULL DEFAULT FALSE,
    active            BOOLEAN NOT NULL DEFAULT TRUE,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE calendar.booking_links IS 'Configurable public scheduling links exposed at /book/[slug] with live availability calculation.';
COMMENT ON COLUMN calendar.booking_links.availability_json IS 'Weekly working windows map by weekday (0=Sun..6=Sat) with start/end HH:MM slots.';

-- 7. Guest bookings submitted via /book/[slug]
CREATE TABLE IF NOT EXISTS calendar.bookings (
    id              TEXT PRIMARY KEY,
    booking_link_id TEXT NOT NULL REFERENCES calendar.booking_links(id) ON DELETE CASCADE,
    event_id        TEXT NOT NULL DEFAULT '',
    guest_name      TEXT NOT NULL,
    guest_email     TEXT NOT NULL,
    guest_notes     TEXT NOT NULL DEFAULT '',
    start_at        TIMESTAMPTZ NOT NULL,
    end_at          TIMESTAMPTZ NOT NULL,
    status          TEXT NOT NULL DEFAULT 'confirmed'
                    CHECK (status IN ('confirmed', 'pending', 'cancelled')),
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_calendar_bookings_link ON calendar.bookings (booking_link_id, start_at);

COMMENT ON TABLE calendar.bookings IS 'Guest appointments booked through public /book/[slug] scheduling links.';

-- 8. Scoped contributor availability blocks (babysitter school/class/free schedules)
CREATE TABLE IF NOT EXISTS calendar.contributor_availability (
    id                  TEXT PRIMARY KEY,
    contributor_user_id TEXT NOT NULL,
    title               TEXT NOT NULL DEFAULT 'Available',
    kind                TEXT NOT NULL DEFAULT 'available'
                        CHECK (kind IN ('available', 'unavailable', 'class')),
    start_at            TIMESTAMPTZ NOT NULL,
    end_at              TIMESTAMPTZ NOT NULL,
    rrule               TEXT NOT NULL DEFAULT '',
    source              TEXT NOT NULL DEFAULT 'manual'
                        CHECK (source IN ('manual', 'ai_screenshot')),
    notes               TEXT NOT NULL DEFAULT '',
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CHECK (end_at >= start_at)
);

CREATE INDEX IF NOT EXISTS idx_calendar_contrib_avail_user ON calendar.contributor_availability (contributor_user_id, start_at);

COMMENT ON TABLE calendar.contributor_availability IS 'Availability and school schedule blocks managed by scoped contributors (babysitters).';

-- 9. Babysitting / contributor shift requests
CREATE TABLE IF NOT EXISTS calendar.shift_requests (
    id                  TEXT PRIMARY KEY,
    contributor_user_id TEXT NOT NULL,
    requested_by        TEXT NOT NULL,
    title               TEXT NOT NULL,
    notes               TEXT NOT NULL DEFAULT '',
    location            TEXT NOT NULL DEFAULT '',
    start_at            TIMESTAMPTZ NOT NULL,
    end_at              TIMESTAMPTZ NOT NULL,
    status              TEXT NOT NULL DEFAULT 'pending'
                        CHECK (status IN ('pending', 'accepted', 'declined', 'cancelled')),
    event_id            TEXT NOT NULL DEFAULT '',
    responded_at        TIMESTAMPTZ,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CHECK (end_at >= start_at)
);

CREATE INDEX IF NOT EXISTS idx_calendar_shift_requests_contrib ON calendar.shift_requests (contributor_user_id, start_at);

COMMENT ON TABLE calendar.shift_requests IS 'Babysitting shift requests assigned by household members to specific contributors.';

-- Least-privilege 5-role grants
GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA calendar TO calendar_app, calendar_worker;

-- Readonly and explorer roles get SELECT on non-secret calendar tables ONLY
GRANT SELECT ON
    calendar.profiles,
    calendar.events,
    calendar.ai_triage_items,
    calendar.booking_links,
    calendar.bookings,
    calendar.contributor_availability,
    calendar.shift_requests
TO calendar_explorer, calendar_readonly;

-- Strictly revoke secret-bearing tables from readonly, explorer, and PUBLIC
REVOKE ALL ON calendar.google_integrations FROM PUBLIC, calendar_explorer, calendar_readonly;
REVOKE ALL ON calendar.ics_feeds FROM PUBLIC, calendar_explorer, calendar_readonly;

-- migrate:down
DROP SCHEMA IF EXISTS calendar CASCADE;

-- migrate:up
-- Additive migration: separate per-user Collaborator Calendars and granular visibility permissions
-- (per-collaborator Main Shared Calendar access level + per-event share_visibility override).
-- Safe for existing rows; preserves 5-role least privilege and revocations on secret tables.

-- 1. First-class calendars table (Main Shared Calendar + per-collaborator calendars)
CREATE TABLE IF NOT EXISTS calendar.calendars (
    id            TEXT PRIMARY KEY,
    name          TEXT NOT NULL,
    kind          TEXT NOT NULL CHECK (kind IN ('main', 'collaborator')),
    owner_user_id TEXT NOT NULL DEFAULT '',
    color         TEXT NOT NULL DEFAULT '#2563eb',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_calendar_calendars_collab_owner
    ON calendar.calendars (owner_user_id)
    WHERE kind = 'collaborator' AND owner_user_id <> '';

COMMENT ON TABLE calendar.calendars IS 'First-class calendars separating the Main Shared Calendar from individual collaborator calendars.';
COMMENT ON COLUMN calendar.calendars.kind IS 'Calendar type: main (household shared calendar) or collaborator (personal calendar owned by a single collaborator).';
COMMENT ON COLUMN calendar.calendars.owner_user_id IS 'Owning collaborator user_id for kind=collaborator calendars; empty for main.';

-- Ensure canonical Main Shared Calendar always exists.
INSERT INTO calendar.calendars (id, name, kind, owner_user_id, color)
VALUES ('main', 'Main Shared Calendar', 'main', '', '#2563eb')
ON CONFLICT (id) DO NOTHING;

-- 2. Per-collaborator Main Shared Calendar access level on calendar.profiles (default: availability_only)
ALTER TABLE calendar.profiles
    ADD COLUMN IF NOT EXISTS main_calendar_access TEXT NOT NULL DEFAULT 'availability_only'
    CHECK (main_calendar_access IN ('none', 'availability_only', 'titles_only', 'full_details'));

COMMENT ON COLUMN calendar.profiles.main_calendar_access IS 'Granular access level for a collaborator viewing the Main Shared Calendar: none, availability_only (default), titles_only, or full_details.';

-- Provision personal calendars for any existing contributor/collaborator profiles.
INSERT INTO calendar.calendars (id, name, kind, owner_user_id, color)
SELECT
    'cal_' || p.user_id,
    CASE WHEN p.display_name <> '' THEN p.display_name || '''s Calendar' ELSE 'Collaborator Calendar' END,
    'collaborator',
    p.user_id,
    CASE WHEN p.color <> '' THEN p.color ELSE '#9333ea' END
FROM calendar.profiles p
WHERE p.domain_role = 'contributor'
ON CONFLICT DO NOTHING;

-- 3. Associate every event with a first-class calendar_id and add per-event share_visibility override
ALTER TABLE calendar.events
    ADD COLUMN IF NOT EXISTS calendar_id TEXT NOT NULL DEFAULT 'main'
    REFERENCES calendar.calendars(id) ON DELETE CASCADE;

ALTER TABLE calendar.events
    ADD COLUMN IF NOT EXISTS share_visibility TEXT NOT NULL DEFAULT 'inherit'
    CHECK (share_visibility IN ('inherit', 'private', 'availability_only', 'titles_only', 'full_details'));

-- Extend calendar.events.source check constraint to include 'collaborator' while retaining existing sources.
ALTER TABLE calendar.events DROP CONSTRAINT IF EXISTS events_source_check;
ALTER TABLE calendar.events
    ADD CONSTRAINT events_source_check
    CHECK (source IN ('local', 'google', 'm365_busy', 'babysitter', 'booking', 'ai_email', 'ai_screenshot', 'collaborator'));

CREATE INDEX IF NOT EXISTS idx_calendar_events_calendar_range
    ON calendar.events (calendar_id, start_at, end_at)
    WHERE status <> 'cancelled';

COMMENT ON COLUMN calendar.events.calendar_id IS 'Owning calendar ID (main for Main Shared Calendar, or cal_<user_id> for a collaborator personal calendar).';
COMMENT ON COLUMN calendar.events.share_visibility IS 'Per-event visibility override for collaborators viewing Main Shared Calendar: inherit (default), private, availability_only, titles_only, or full_details.';

-- 4. Least-privilege 5-role grants on new table
GRANT SELECT, INSERT, UPDATE, DELETE ON calendar.calendars TO calendar_app, calendar_worker;
GRANT SELECT ON calendar.calendars TO calendar_explorer, calendar_readonly;

-- Re-assert secret-table revocations
REVOKE ALL ON calendar.google_integrations FROM PUBLIC, calendar_explorer, calendar_readonly;
REVOKE ALL ON calendar.ics_feeds FROM PUBLIC, calendar_explorer, calendar_readonly;

-- migrate:down
DROP INDEX IF EXISTS idx_calendar_events_calendar_range;
ALTER TABLE calendar.events
    DROP COLUMN IF EXISTS share_visibility,
    DROP COLUMN IF EXISTS calendar_id;
ALTER TABLE calendar.profiles
    DROP COLUMN IF EXISTS main_calendar_access;
DROP TABLE IF EXISTS calendar.calendars;

-- migrate:up
-- Additive migration: event provenance (created_by_user_id/name/email), persistent admin approval
-- of collaborator events onto Main Shared Calendar (approved_for_main + main_google_event_id),
-- and multi-account Google integrations with independent sync_calendar / scrape_gmail toggles.
-- Safe for existing rows; preserves 5-role least privilege and secret-table revocations.

-- 1. Event provenance and Main Shared Calendar approval columns on calendar.events
ALTER TABLE calendar.events
    ADD COLUMN IF NOT EXISTS created_by_user_id TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS created_by_name TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS created_by_email TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS approved_for_main BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS approved_by_user_id TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS approved_by_name TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS approved_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS main_google_event_id TEXT NOT NULL DEFAULT '';

-- Backfill created_by_user_id from existing created_by / owner_user_id
UPDATE calendar.events
SET created_by_user_id = CASE
    WHEN created_by <> '' THEN created_by
    ELSE owner_user_id
END
WHERE created_by_user_id = '' AND (created_by <> '' OR owner_user_id <> '');

-- Backfill created_by_name and created_by_email from calendar.profiles where matching user_id exists
UPDATE calendar.events e
SET
    created_by_name = CASE
        WHEN e.created_by_name <> '' THEN e.created_by_name
        WHEN p.display_name <> '' THEN p.display_name
        ELSE p.email
    END,
    created_by_email = CASE
        WHEN e.created_by_email <> '' THEN e.created_by_email
        ELSE p.email
    END
FROM calendar.profiles p
WHERE p.user_id = e.created_by_user_id
  AND (e.created_by_name = '' OR e.created_by_email = '');

-- Backfill public booking guest provenance from event metadata when available
UPDATE calendar.events
SET
    created_by_name = COALESCE(NULLIF(created_by_name, ''), NULLIF(metadata->>'guest_name', ''), 'Guest'),
    created_by_email = COALESCE(NULLIF(created_by_email, ''), NULLIF(metadata->>'guest_email', ''), SUBSTRING(created_by FROM 7))
WHERE source = 'booking' AND created_by LIKE 'guest:%' AND (created_by_name = '' OR created_by_email = '');

CREATE INDEX IF NOT EXISTS idx_calendar_events_approved_main
    ON calendar.events (approved_for_main, start_at, end_at)
    WHERE approved_for_main = TRUE AND status <> 'cancelled';

CREATE INDEX IF NOT EXISTS idx_calendar_events_main_google_id
    ON calendar.events (main_google_event_id)
    WHERE main_google_event_id <> '';

COMMENT ON COLUMN calendar.events.created_by_user_id IS 'Originating user ID (or guest:<email> for public bookings) who added the event.';
COMMENT ON COLUMN calendar.events.created_by_name IS 'Human-readable display name of the person who added the event.';
COMMENT ON COLUMN calendar.events.created_by_email IS 'Email address of the person who added the event.';
COMMENT ON COLUMN calendar.events.approved_for_main IS 'True when a household admin has approved a collaborator calendar event to appear on Main Shared Calendar; persists across same-ID edits.';
COMMENT ON COLUMN calendar.events.approved_by_user_id IS 'Household admin user_id who approved the event for Main Shared Calendar.';
COMMENT ON COLUMN calendar.events.approved_by_name IS 'Display name of the household admin who approved the event for Main Shared Calendar.';
COMMENT ON COLUMN calendar.events.approved_at IS 'Timestamp when the event was approved for Main Shared Calendar.';
COMMENT ON COLUMN calendar.events.main_google_event_id IS 'Google Calendar event ID when an approved collaborator event is synced to the linked Shared Google Calendar.';

-- 2. Upgrade calendar.google_integrations to support multiple connected Google accounts
--    with independent sync_calendar and scrape_gmail toggles plus reconnect detection.
ALTER TABLE calendar.google_integrations
    DROP CONSTRAINT IF EXISTS google_integrations_user_id_key;

ALTER TABLE calendar.google_integrations
    ADD COLUMN IF NOT EXISTS sync_calendar BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS scrape_gmail BOOLEAN NOT NULL DEFAULT TRUE,
    ADD COLUMN IF NOT EXISTS needs_reconnect BOOLEAN NOT NULL DEFAULT FALSE;

-- Preserve behavior for any previously connected single Google integration
UPDATE calendar.google_integrations
SET
    sync_calendar = (selected_calendar_id <> ''),
    scrape_gmail = gmail_enabled
WHERE sync_calendar = FALSE AND selected_calendar_id <> '';

CREATE UNIQUE INDEX IF NOT EXISTS idx_calendar_google_integrations_email
    ON calendar.google_integrations (LOWER(google_email))
    WHERE google_email <> '';

COMMENT ON COLUMN calendar.google_integrations.sync_calendar IS 'Whether this connected Google account performs bidirectional Shared Google Calendar sync.';
COMMENT ON COLUMN calendar.google_integrations.scrape_gmail IS 'Whether this connected Google account is scanned by Gemini for Gmail schedule auto-detection.';
COMMENT ON COLUMN calendar.google_integrations.needs_reconnect IS 'True when the OAuth refresh token is missing, revoked, or expired and requires 1-click admin reconnect.';

-- 3. Re-assert least-privilege 5-role grants and secret-table revocations
GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA calendar TO calendar_app, calendar_worker;
GRANT SELECT ON calendar.events, calendar.calendars, calendar.profiles TO calendar_explorer, calendar_readonly;
REVOKE ALL ON calendar.google_integrations FROM PUBLIC, calendar_explorer, calendar_readonly;
REVOKE ALL ON calendar.ics_feeds FROM PUBLIC, calendar_explorer, calendar_readonly;

-- migrate:down
DROP INDEX IF EXISTS idx_calendar_google_integrations_email;
ALTER TABLE calendar.google_integrations
    DROP COLUMN IF EXISTS needs_reconnect,
    DROP COLUMN IF EXISTS scrape_gmail,
    DROP COLUMN IF EXISTS sync_calendar;

DROP INDEX IF EXISTS idx_calendar_events_main_google_id;
DROP INDEX IF EXISTS idx_calendar_events_approved_main;
ALTER TABLE calendar.events
    DROP COLUMN IF EXISTS main_google_event_id,
    DROP COLUMN IF EXISTS approved_at,
    DROP COLUMN IF EXISTS approved_by_name,
    DROP COLUMN IF EXISTS approved_by_user_id,
    DROP COLUMN IF EXISTS approved_for_main,
    DROP COLUMN IF EXISTS created_by_email,
    DROP COLUMN IF EXISTS created_by_name,
    DROP COLUMN IF EXISTS created_by_user_id;

-- migrate:up
-- Additive migration: Sync vs. Import Calendars, per-user Google sub-calendar mirroring,
-- managed user profiles with optional email & phone, and booking availability controls.
-- Safe for existing rows; preserves 5-role least privilege and revocations on auth/secret tables.

-- 1. Managed user profiles: make email optional (nullable with partial unique index) and add phone
ALTER TABLE calendar.profiles
    ALTER COLUMN email DROP NOT NULL;

ALTER TABLE calendar.profiles
    DROP CONSTRAINT IF EXISTS profiles_email_key;

UPDATE calendar.profiles
SET email = NULL
WHERE email = '';

CREATE UNIQUE INDEX IF NOT EXISTS idx_calendar_profiles_email_nonempty
    ON calendar.profiles (LOWER(email))
    WHERE email IS NOT NULL AND email <> '';

ALTER TABLE calendar.profiles
    ADD COLUMN IF NOT EXISTS phone TEXT NOT NULL DEFAULT '';

COMMENT ON COLUMN calendar.profiles.email IS 'Optional email address for managed user profiles; may be NULL initially and linked later to send login/invite link.';
COMMENT ON COLUMN calendar.profiles.phone IS 'Optional phone number for managed user profiles.';

-- 2. First-class Sync vs. Import calendar metadata & per-user Google sub-calendar mirroring
ALTER TABLE calendar.calendars
    ADD COLUMN IF NOT EXISTS owner_profile_id TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS calendar_kind TEXT NOT NULL DEFAULT 'sync_main'
        CHECK (calendar_kind IN ('sync_main', 'user_personal', 'import_feed')),
    ADD COLUMN IF NOT EXISTS sync_mode TEXT NOT NULL DEFAULT 'bidirectional_sync'
        CHECK (sync_mode IN ('bidirectional_sync', 'one_way_import')),
    ADD COLUMN IF NOT EXISTS google_mirror_calendar_id TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS google_mirror_calendar_name TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS mirror_to_google BOOLEAN NOT NULL DEFAULT TRUE,
    ADD COLUMN IF NOT EXISTS blocks_booking BOOLEAN NOT NULL DEFAULT TRUE,
    ADD COLUMN IF NOT EXISTS privacy_mode TEXT NOT NULL DEFAULT 'full_title'
        CHECK (privacy_mode IN ('busy_only', 'full_title'));

-- Backfill existing calendars cleanly
UPDATE calendar.calendars
SET
    owner_profile_id = CASE WHEN owner_profile_id = '' THEN owner_user_id ELSE owner_profile_id END,
    calendar_kind = CASE WHEN kind = 'main' THEN 'sync_main' ELSE 'user_personal' END,
    sync_mode = CASE WHEN kind = 'main' THEN 'bidirectional_sync' ELSE 'one_way_import' END;

COMMENT ON COLUMN calendar.calendars.owner_profile_id IS 'Managed profile user_id owning this calendar (empty for Main Shared Calendar).';
COMMENT ON COLUMN calendar.calendars.calendar_kind IS 'Calendar classification: sync_main (bidirectional shared), user_personal (per-user calendar), or import_feed (one-way external import).';
COMMENT ON COLUMN calendar.calendars.sync_mode IS 'Sync direction: bidirectional_sync (Sync Calendar) or one_way_import (Import Calendar).';
COMMENT ON COLUMN calendar.calendars.google_mirror_calendar_id IS 'Secondary Google Calendar ID inside the Sync Google Account where this user calendar mirrors events.';
COMMENT ON COLUMN calendar.calendars.google_mirror_calendar_name IS 'Display name of the secondary Google sub-calendar (e.g. "<User Name> (Calendar)").';
COMMENT ON COLUMN calendar.calendars.mirror_to_google IS 'Whether events on this calendar automatically mirror to its dedicated secondary Google sub-calendar.';
COMMENT ON COLUMN calendar.calendars.blocks_booking IS 'Whether events on this calendar block public booking availability slots.';
COMMENT ON COLUMN calendar.calendars.privacy_mode IS 'Privacy mode when mirroring to Google sub-calendar: full_title or busy_only.';

-- 3. Secondary Google sub-calendar mirror tracking on calendar.events
ALTER TABLE calendar.events
    ADD COLUMN IF NOT EXISTS google_mirror_event_id TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS google_mirror_calendar_id TEXT NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_calendar_events_google_mirror
    ON calendar.events (google_mirror_calendar_id, google_mirror_event_id)
    WHERE google_mirror_event_id <> '';

COMMENT ON COLUMN calendar.events.google_mirror_event_id IS 'Event ID inside the user''s dedicated secondary Google sub-calendar (separate from Main Shared Google Calendar).';
COMMENT ON COLUMN calendar.events.google_mirror_calendar_id IS 'Secondary Google sub-calendar ID where google_mirror_event_id resides.';

-- 4. Google integrations: Sync vs. One-Way Import mode + scrape_gmail defaults FALSE
ALTER TABLE calendar.google_integrations
    ALTER COLUMN scrape_gmail SET DEFAULT FALSE,
    ALTER COLUMN gmail_enabled SET DEFAULT FALSE;

ALTER TABLE calendar.google_integrations
    ADD COLUMN IF NOT EXISTS sync_mode TEXT NOT NULL DEFAULT 'bidirectional_sync'
        CHECK (sync_mode IN ('bidirectional_sync', 'one_way_import')),
    ADD COLUMN IF NOT EXISTS target_calendar_id TEXT NOT NULL DEFAULT 'main';

COMMENT ON COLUMN calendar.google_integrations.sync_mode IS 'bidirectional_sync for primary Sync Calendar accounts, or one_way_import for read-only imported Google calendars.';
COMMENT ON COLUMN calendar.google_integrations.target_calendar_id IS 'Target local calendar_id for one_way_import Google calendars (defaults to main).';

-- 5. External ICS Import Feeds: scope to any user's calendar + mirror/booking controls
ALTER TABLE calendar.ics_feeds
    ADD COLUMN IF NOT EXISTS owner_profile_id TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS target_calendar_id TEXT NOT NULL DEFAULT 'main',
    ADD COLUMN IF NOT EXISTS sync_mode TEXT NOT NULL DEFAULT 'one_way_import'
        CHECK (sync_mode IN ('bidirectional_sync', 'one_way_import')),
    ADD COLUMN IF NOT EXISTS mirror_to_google BOOLEAN NOT NULL DEFAULT TRUE,
    ADD COLUMN IF NOT EXISTS blocks_booking BOOLEAN NOT NULL DEFAULT TRUE;

UPDATE calendar.ics_feeds
SET mirror_to_google = push_to_google;

COMMENT ON COLUMN calendar.ics_feeds.owner_profile_id IS 'Optional managed user profile ID this import feed belongs to.';
COMMENT ON COLUMN calendar.ics_feeds.target_calendar_id IS 'Local calendar_id receiving one-way imported events (main or cal_<user_id>).';
COMMENT ON COLUMN calendar.ics_feeds.sync_mode IS 'Always one_way_import for published ICS feeds (never writes back to source).';
COMMENT ON COLUMN calendar.ics_feeds.mirror_to_google IS 'Whether imported events mirror into the target calendar''s Google Calendar / sub-calendar.';
COMMENT ON COLUMN calendar.ics_feeds.blocks_booking IS 'Whether imported events block public booking availability slots.';

-- 6. Re-assert least-privilege 5-role grants and revocations on auth/secret tables
GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA calendar TO calendar_app, calendar_worker;
GRANT SELECT ON calendar.profiles, calendar.calendars, calendar.events TO calendar_explorer, calendar_readonly;
REVOKE ALL ON calendar.google_integrations FROM PUBLIC, calendar_explorer, calendar_readonly;
REVOKE ALL ON calendar.ics_feeds FROM PUBLIC, calendar_explorer, calendar_readonly;

-- migrate:down
ALTER TABLE calendar.ics_feeds
    DROP COLUMN IF EXISTS blocks_booking,
    DROP COLUMN IF EXISTS mirror_to_google,
    DROP COLUMN IF EXISTS sync_mode,
    DROP COLUMN IF EXISTS target_calendar_id,
    DROP COLUMN IF EXISTS owner_profile_id;

ALTER TABLE calendar.google_integrations
    DROP COLUMN IF EXISTS target_calendar_id,
    DROP COLUMN IF EXISTS sync_mode;

DROP INDEX IF EXISTS idx_calendar_events_google_mirror;
ALTER TABLE calendar.events
    DROP COLUMN IF EXISTS google_mirror_calendar_id,
    DROP COLUMN IF EXISTS google_mirror_event_id;

ALTER TABLE calendar.calendars
    DROP COLUMN IF EXISTS privacy_mode,
    DROP COLUMN IF EXISTS blocks_booking,
    DROP COLUMN IF EXISTS mirror_to_google,
    DROP COLUMN IF EXISTS google_mirror_calendar_name,
    DROP COLUMN IF EXISTS google_mirror_calendar_id,
    DROP COLUMN IF EXISTS sync_mode,
    DROP COLUMN IF EXISTS calendar_kind,
    DROP COLUMN IF EXISTS owner_profile_id;

DROP INDEX IF EXISTS idx_calendar_profiles_email_nonempty;
ALTER TABLE calendar.profiles
    DROP COLUMN IF EXISTS phone;

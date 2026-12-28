-- migrate:up
CREATE EXTENSION IF NOT EXISTS pgcrypto;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'calendar_owner') THEN
        CREATE ROLE calendar_owner NOLOGIN;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'calendar_app') THEN
        CREATE ROLE calendar_app NOLOGIN;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'calendar_worker') THEN
        CREATE ROLE calendar_worker NOLOGIN;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'calendar_explorer') THEN
        CREATE ROLE calendar_explorer NOLOGIN;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'calendar_readonly') THEN
        CREATE ROLE calendar_readonly NOLOGIN;
    END IF;
END
$$;

CREATE SCHEMA IF NOT EXISTS auth AUTHORIZATION calendar_owner;
CREATE SCHEMA IF NOT EXISTS platform AUTHORIZATION calendar_owner;
CREATE SCHEMA IF NOT EXISTS core AUTHORIZATION calendar_owner;

REVOKE ALL ON SCHEMA auth FROM PUBLIC, calendar_explorer, calendar_readonly;
GRANT USAGE ON SCHEMA auth TO calendar_app;

REVOKE ALL ON SCHEMA platform FROM PUBLIC;
GRANT USAGE ON SCHEMA platform TO calendar_app, calendar_worker;

REVOKE ALL ON SCHEMA core FROM PUBLIC;
GRANT USAGE ON SCHEMA core TO calendar_app, calendar_worker, calendar_explorer, calendar_readonly;

-- migrate:down
DROP SCHEMA IF EXISTS core;
DROP SCHEMA IF EXISTS platform;
DROP SCHEMA IF EXISTS auth;

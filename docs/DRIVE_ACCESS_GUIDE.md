# Calendar — Access & Operations Guide

*(Upload/update this document in the app's Google Drive folder for easy review — NEVER paste actual secret values here.)*

## 1. Live URLs & Deployment Target
- **Active Deployment Target:** *(Unraid / Cloudflare Containers / Cloud Run / Local Docker-Podman)*
- **Production UI:** `https://calendar.<domain>`
- **Preview UI:** `https://calendar-preview.<domain>`
- **MCP Endpoint:** `https://calendar.<domain>/mcp`
- **MCP Logo / App Logo:** `https://calendar.<domain>/mcp-icon.png` · `https://calendar.<domain>/logo.svg`
- **Health Check:** `https://calendar.<domain>/healthz`
- **Local Dev (Docker/Podman):** `http://127.0.0.1:8080` (`./ops/local-up.sh` or `./ops/local-up.ps1`)

## 2. UI Routes & Access
| Route | Purpose |
|---|---|
| `/` | Main Calendar workspace |
| `/assistant` | AI Threads & Confirm/Deny action approvals |
| `/settings` | Theme picker, Connected AI & MCP Clients, Personal Access Tokens |

## 3. Google Cloud OAuth Checklist (Shared Homelab OIDC Client)
- Shared Client Env: `HOMELAB_GOOGLE_CLIENT_ID` / `HOMELAB_GOOGLE_CLIENT_SECRET` (loaded from host-local shared OAuth env file)
- Authorized Redirect URI (Prod): `https://calendar.<domain>/auth/google/callback`
- Authorized Redirect URI (Preview): `https://calendar-preview.<domain>/auth/google/callback`

## 4. Edge / Cloudflare Checklist
- **Unraid Tunnel:** `calendar.<domain>` → `http://app:8080`; cache bypass on `/mcp`, `/auth/*`, `/authorize`, `/token`, `/register`, `/.well-known/*`, `/api/*`; Cloudflare Access **OFF** on `/mcp` & `/.well-known/*`.
- **Cloudflare Containers:** Deployed from `ops/cloudflare/` via `wrangler deploy` (`instance_type: lite`, `sleepAfter: 10m`, external Postgres + R2 `MEDIA_BACKEND=s3`).

## 5. Required Environment Variables (Names Only — Never Paste Values)
- `CALENDAR_APP_URL` (`APP_PUBLIC_ORIGIN`)
- `CALENDAR_SESSION_SECRET` (`APP_SESSION_KEY`)
- `HOMELAB_GOOGLE_CLIENT_ID` / `HOMELAB_GOOGLE_CLIENT_SECRET` *(shared Homelab Google OIDC client)*
- `CALENDAR_AUTH_ALLOWED_EMAILS` / `CALENDAR_AUTH_ADMIN_EMAILS`
- `DATABASE_URL` (local Postgres on Unraid/Docker-Podman, or Neon/Supabase/RDS for cloud)
- `CALENDAR_CLOUDFLARE_TUNNEL_TOKEN` *(Unraid only)*
- `HOMELAB_OPS_READ_TOKEN` *(GitHub Actions & Docker BuildKit secret for private Go module resolution)*
- `CALENDAR_GEMINI_API_KEY` (`GEMINI_API_KEY`, optional — AI Threads fall back to Echo when unset)
- `MEDIA_BACKEND` (`local` on Unraid/Docker-Podman; `s3` + `S3_ENDPOINT`/`S3_BUCKET`/`S3_ACCESS_KEY_ID`/`S3_SECRET_ACCESS_KEY` for R2/S3 in cloud)
- `JOB_CRON_SECRET` & `JOBS_DISABLE_INTERNAL_SCHEDULER=1` *(scale-to-zero cloud cron triggers)*

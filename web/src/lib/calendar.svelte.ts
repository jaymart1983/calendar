import { apiFetch, type MeResponse } from '@mwap/ui';

export type DomainRole = 'admin' | 'member' | 'contributor';
export type MainCalendarAccess = 'none' | 'availability_only' | 'titles_only' | 'full_details';
export type ShareVisibility = 'inherit' | 'private' | 'availability_only' | 'titles_only' | 'full_details';

export type EventSource =
  | 'local'
  | 'google'
  | 'm365_busy'
  | 'babysitter'
  | 'booking'
  | 'ai_email'
  | 'ai_screenshot'
  | 'collaborator';

export interface CalendarInfo {
  id: string;
  name: string;
  kind: 'main' | 'collaborator';
  owner_user_id?: string;
  color: string;
  writable?: boolean;
  access_level?: MainCalendarAccess;
}

export interface CalendarProfile {
  user_id: string;
  email: string;
  display_name: string;
  domain_role: DomainRole;
  main_calendar_access: MainCalendarAccess;
  timezone: string;
  color: string;
  active: boolean;
}

export interface CalendarMeResponse {
  profile: CalendarProfile;
  is_household: boolean;
  is_admin: boolean;
  is_collaborator: boolean;
  is_contributor: boolean;
  own_calendar_id: string;
  main_calendar_access: MainCalendarAccess;
  pending_triage: number;
}

export interface CalendarEvent {
  id: string;
  calendar_id: string;
  occurrence_id?: string;
  title: string;
  description?: string;
  location?: string;
  start_at: string;
  end_at: string;
  all_day: boolean;
  timezone: string;
  rrule?: string;
  source: EventSource;
  visibility: string;
  share_visibility?: ShareVisibility;
  status: string;
  created_by_user_id?: string;
  created_by_name?: string;
  created_by_email?: string;
  approved_for_main?: boolean;
  approved_by_user_id?: string;
  approved_by_name?: string;
  approved_at?: string;
  source_calendar_name?: string;
  on_main_calendar?: boolean;
  has_conflict?: boolean;
  conflict_ids?: string[];
  read_only?: boolean;
  redacted?: boolean;
  effective_visibility?: MainCalendarAccess;
}

export interface GoogleAccountInfo {
  id: string;
  user_id: string;
  google_email: string;
  selected_calendar_id: string;
  selected_calendar_name: string;
  sync_calendar: boolean;
  scrape_gmail: boolean;
  gmail_enabled: boolean;
  needs_reconnect: boolean;
  last_sync_at?: string;
  gmail_last_checked_at?: string;
  last_error?: string;
}

export const SOURCE_LABELS: Record<EventSource, string> = {
  local: 'Main Calendar',
  google: 'Google',
  m365_busy: 'Work Busy',
  babysitter: 'Collaborator',
  booking: 'Booking',
  ai_email: 'AI Email',
  ai_screenshot: 'AI Import',
  collaborator: 'Collaborator'
};

export const ACCESS_LABELS: Record<MainCalendarAccess, string> = {
  none: 'No Access (Own Calendar Only)',
  availability_only: 'Availability Only (Free/Busy)',
  titles_only: 'Titles & Availability Only',
  full_details: 'Full Event Details'
};

export const SHARE_VISIBILITY_LABELS: Record<ShareVisibility, string> = {
  inherit: 'Default (Inherit collaborator permission)',
  private: 'Private (Household only — hidden from collaborators)',
  availability_only: 'Availability Only (Show as Busy to collaborators)',
  titles_only: 'Titles Only (Hide location & notes from collaborators)',
  full_details: 'Full Details (Allow full details if collaborator has access)'
};

class CalendarStore {
  loaded = $state(false);
  me = $state<MeResponse | null>(null);
  calMe = $state<CalendarMeResponse | null>(null);

  get authenticated(): boolean {
    return Boolean(this.me?.authenticated);
  }

  get isHousehold(): boolean {
    return Boolean(this.calMe?.is_household);
  }

  get isAdmin(): boolean {
    return Boolean(this.calMe?.is_admin);
  }

  get isCollaborator(): boolean {
    return Boolean(this.calMe?.is_collaborator || this.calMe?.is_contributor);
  }

  get isContributor(): boolean {
    return this.isCollaborator;
  }

  get ownCalendarId(): string {
    return this.calMe?.own_calendar_id || 'main';
  }

  get timezone(): string {
    return (
      this.me?.user?.profile?.timezone ||
      this.calMe?.profile?.timezone ||
      (typeof Intl !== 'undefined' ? Intl.DateTimeFormat().resolvedOptions().timeZone : 'America/Chicago') ||
      'America/Chicago'
    );
  }

  async refresh(): Promise<void> {
    try {
      const m = await apiFetch<MeResponse>('/api/me');
      this.me = m;
      if (m.authenticated) {
        try {
          this.calMe = await apiFetch<CalendarMeResponse>('/api/calendar/me');
        } catch {
          this.calMe = null;
        }
      } else {
        this.calMe = null;
      }
    } catch {
      this.me = { authenticated: false, app_slug: 'calendar', app_name: 'Calendar', dev_login: false };
      this.calMe = null;
    } finally {
      this.loaded = true;
    }
  }
}

export const calendarStore = new CalendarStore();

export function formatTimeShort(iso: string, tz: string): string {
  try {
    return new Intl.DateTimeFormat(undefined, {
      hour: 'numeric',
      minute: '2-digit',
      timeZone: tz
    }).format(new Date(iso));
  } catch {
    return new Date(iso).toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' });
  }
}

export function formatDateHeading(d: Date, tz: string): string {
  try {
    return new Intl.DateTimeFormat(undefined, {
      weekday: 'short',
      month: 'short',
      day: 'numeric',
      year: 'numeric',
      timeZone: tz
    }).format(d);
  } catch {
    return d.toDateString();
  }
}

export function toLocalDateInput(d: Date): string {
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

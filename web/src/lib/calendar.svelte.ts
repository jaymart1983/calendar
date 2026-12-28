import { apiFetch, type MeResponse } from '@mwap/ui';

export type DomainRole = 'admin' | 'member' | 'contributor';
export type EventSource =
  | 'local'
  | 'google'
  | 'm365_busy'
  | 'babysitter'
  | 'booking'
  | 'ai_email'
  | 'ai_screenshot';

export interface CalendarProfile {
  user_id: string;
  email: string;
  display_name: string;
  domain_role: DomainRole;
  timezone: string;
  color: string;
  active: boolean;
}

export interface CalendarMeResponse {
  profile: CalendarProfile;
  is_household: boolean;
  is_admin: boolean;
  is_contributor: boolean;
  pending_triage: number;
  pending_shifts: number;
}

export interface CalendarEvent {
  id: string;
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
  status: string;
  has_conflict?: boolean;
  conflict_ids?: string[];
}

export const SOURCE_LABELS: Record<EventSource, string> = {
  local: 'Household',
  google: 'Google',
  m365_busy: 'Work Busy',
  babysitter: 'Babysitter',
  booking: 'Booking',
  ai_email: 'AI Email',
  ai_screenshot: 'AI Import'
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

  get isContributor(): boolean {
    return Boolean(this.calMe?.is_contributor);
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

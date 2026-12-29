package domain

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// Store persists Calendar domain entities in PostgreSQL or in-memory (tests/local).
type Store interface {
	// Profiles & role scoping
	UpsertProfile(ctx context.Context, p *Profile) (*Profile, error)
	GetProfileByUserID(ctx context.Context, userID string) (*Profile, error)
	GetProfileByEmail(ctx context.Context, email string) (*Profile, error)
	ListProfiles(ctx context.Context, domainRole string) ([]Profile, error)

	// First-class calendars (Main Shared Calendar + per-collaborator personal calendars)
	UpsertCalendar(ctx context.Context, c *Calendar) (*Calendar, error)
	GetCalendar(ctx context.Context, id string) (*Calendar, error)
	GetCalendarByOwner(ctx context.Context, ownerUserID string) (*Calendar, error)
	ListCalendars(ctx context.Context) ([]Calendar, error)

	// Unified events
	CreateEvent(ctx context.Context, ev *Event) (*Event, error)
	UpdateEvent(ctx context.Context, ev *Event) (*Event, error)
	GetEvent(ctx context.Context, id string) (*Event, error)
	GetEventByExternalID(ctx context.Context, calendarID, externalID string) (*Event, error)
	ListEvents(ctx context.Context, filter EventFilter) ([]Event, error)
	DeleteEvent(ctx context.Context, id string) error
	DeleteEventsByICSFeed(ctx context.Context, feedID string) error

	// Admin Google integration (supports multiple connected Google accounts)
	UpsertGoogleIntegration(ctx context.Context, g *GoogleIntegration) (*GoogleIntegration, error)
	GetGoogleIntegration(ctx context.Context, id string) (*GoogleIntegration, error)
	ListGoogleIntegrations(ctx context.Context) ([]GoogleIntegration, error)
	GetActiveGoogleIntegration(ctx context.Context) (*GoogleIntegration, error)
	DeleteGoogleIntegration(ctx context.Context, idOrUserID string) error

	// AI Triage Inbox
	UpsertTriageItem(ctx context.Context, item *TriageItem) (*TriageItem, error)
	GetTriageItem(ctx context.Context, id string) (*TriageItem, error)
	ListTriageItems(ctx context.Context, status string) ([]TriageItem, error)
	UpdateTriageStatus(ctx context.Context, id, status, approvedEventID string) (*TriageItem, error)

	// M365 / External ICS feeds
	CreateICSFeed(ctx context.Context, feed *ICSFeed) (*ICSFeed, error)
	UpdateICSFeed(ctx context.Context, feed *ICSFeed) (*ICSFeed, error)
	GetICSFeed(ctx context.Context, id string) (*ICSFeed, error)
	ListICSFeeds(ctx context.Context) ([]ICSFeed, error)
	DeleteICSFeed(ctx context.Context, id string) error

	// Public booking links & bookings
	CreateBookingLink(ctx context.Context, link *BookingLink) (*BookingLink, error)
	UpdateBookingLink(ctx context.Context, link *BookingLink) (*BookingLink, error)
	GetBookingLink(ctx context.Context, id string) (*BookingLink, error)
	GetBookingLinkBySlug(ctx context.Context, slug string) (*BookingLink, error)
	ListBookingLinks(ctx context.Context, activeOnly bool) ([]BookingLink, error)
	DeleteBookingLink(ctx context.Context, id string) error

	CreateBooking(ctx context.Context, b *Booking) (*Booking, error)
	GetBooking(ctx context.Context, id string) (*Booking, error)
	ListBookings(ctx context.Context, bookingLinkID string) ([]Booking, error)

	// Scoped contributor availability & shift requests
	CreateContributorAvailability(ctx context.Context, a *ContributorAvailability) (*ContributorAvailability, error)
	UpdateContributorAvailability(ctx context.Context, a *ContributorAvailability) (*ContributorAvailability, error)
	GetContributorAvailability(ctx context.Context, id string) (*ContributorAvailability, error)
	ListContributorAvailability(ctx context.Context, contributorUserID string, start, end time.Time) ([]ContributorAvailability, error)
	DeleteContributorAvailability(ctx context.Context, id string) error

	CreateShiftRequest(ctx context.Context, s *ShiftRequest) (*ShiftRequest, error)
	UpdateShiftRequest(ctx context.Context, s *ShiftRequest) (*ShiftRequest, error)
	GetShiftRequest(ctx context.Context, id string) (*ShiftRequest, error)
	ListShiftRequests(ctx context.Context, contributorUserID string) ([]ShiftRequest, error)
	DeleteShiftRequest(ctx context.Context, id string) error
}

func newID(prefix string) string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%s_%s", prefix, hex.EncodeToString(b))
}

// MemoryStore is a concurrency-safe in-memory implementation of Store for tests and zero-DB dev.
type MemoryStore struct {
	mu           sync.RWMutex
	calendars    map[string]*Calendar
	profiles     map[string]*Profile
	events       map[string]*Event
	google       map[string]*GoogleIntegration
	triage       map[string]*TriageItem
	icsFeeds     map[string]*ICSFeed
	bookingLinks map[string]*BookingLink
	bookings     map[string]*Booking
	contribAvail map[string]*ContributorAvailability
	shifts       map[string]*ShiftRequest
}

// NewMemoryStore creates an empty MemoryStore pre-seeded with the Main Shared Calendar.
func NewMemoryStore() *MemoryStore {
	now := time.Now().UTC()
	return &MemoryStore{
		calendars: map[string]*Calendar{
			MainCalendarID: {
				ID:             MainCalendarID,
				Name:           "Main Shared Calendar",
				Kind:           CalendarKindMain,
				CalendarKind:   CalendarTypeSyncMain,
				SyncMode:       SyncModeBidirectional,
				MirrorToGoogle: true,
				BlocksBooking:  true,
				PrivacyMode:    PrivacyModeFullTitle,
				Color:          "#2563eb",
				CreatedAt:      now,
				UpdatedAt:      now,
			},
		},
		profiles:     make(map[string]*Profile),
		events:       make(map[string]*Event),
		google:       make(map[string]*GoogleIntegration),
		triage:       make(map[string]*TriageItem),
		icsFeeds:     make(map[string]*ICSFeed),
		bookingLinks: make(map[string]*BookingLink),
		bookings:     make(map[string]*Booking),
		contribAvail: make(map[string]*ContributorAvailability),
		shifts:       make(map[string]*ShiftRequest),
	}
}

func cloneMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func cloneAvailMap(in map[string]DayWindow) map[string]DayWindow {
	if in == nil {
		return nil
	}
	out := make(map[string]DayWindow, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func (m *MemoryStore) UpsertProfile(_ context.Context, p *Profile) (*Profile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	email := strings.ToLower(strings.TrimSpace(p.Email))
	displayName := strings.TrimSpace(p.DisplayName)
	if email == "" && displayName == "" && strings.TrimSpace(p.UserID) == "" {
		return nil, ErrInvalidInput
	}
	var existing *Profile
	if p.UserID != "" {
		existing = m.profiles[p.UserID]
	}
	if existing == nil && email != "" {
		for _, cur := range m.profiles {
			if cur.Email != "" && cur.Email == email {
				existing = cur
				break
			}
		}
	}
	// Enforce unique non-empty email across distinct profiles.
	if email != "" {
		for _, cur := range m.profiles {
			if cur.Email == email && (existing == nil || cur.UserID != existing.UserID) {
				return nil, ErrConflict
			}
		}
	}
	cp := *p
	cp.Email = email
	cp.Phone = strings.TrimSpace(cp.Phone)
	if cp.Timezone == "" {
		cp.Timezone = "America/Chicago"
	}
	if cp.Color == "" {
		cp.Color = "#2563eb"
	}
	if cp.DomainRole == "" {
		cp.DomainRole = RoleMember
	}
	if !IsValidMainCalendarAccess(cp.MainCalendarAccess) {
		if existing != nil && IsValidMainCalendarAccess(existing.MainCalendarAccess) {
			cp.MainCalendarAccess = existing.MainCalendarAccess
		} else {
			cp.MainCalendarAccess = AccessAvailabilityOnly
		}
	}
	if existing != nil {
		if existing.UserID != cp.UserID && cp.UserID != "" {
			delete(m.profiles, existing.UserID)
		} else if cp.UserID == "" {
			cp.UserID = existing.UserID
		}
		cp.CreatedAt = existing.CreatedAt
		if cp.InvitedBy == "" {
			cp.InvitedBy = existing.InvitedBy
		}
		if cp.Phone == "" && existing.Phone != "" && p.Phone == "" {
			cp.Phone = existing.Phone
		}
	} else {
		if cp.UserID == "" {
			cp.UserID = newID("usr")
		}
		cp.CreatedAt = now
	}
	cp.UpdatedAt = now
	m.profiles[cp.UserID] = &cp
	out := cp
	return &out, nil
}

func (m *MemoryStore) GetProfileByUserID(_ context.Context, userID string) (*Profile, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.profiles[userID]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *p
	return &cp, nil
}

func (m *MemoryStore) GetProfileByEmail(_ context.Context, email string) (*Profile, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	want := strings.ToLower(strings.TrimSpace(email))
	if want == "" {
		return nil, ErrNotFound
	}
	for _, p := range m.profiles {
		if p.Email != "" && p.Email == want {
			cp := *p
			return &cp, nil
		}
	}
	return nil, ErrNotFound
}

func (m *MemoryStore) ListProfiles(_ context.Context, domainRole string) ([]Profile, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Profile, 0, len(m.profiles))
	for _, p := range m.profiles {
		if domainRole != "" && p.DomainRole != domainRole {
			continue
		}
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].DisplayName != out[j].DisplayName {
			return strings.ToLower(out[i].DisplayName) < strings.ToLower(out[j].DisplayName)
		}
		return out[i].Email < out[j].Email
	})
	return out, nil
}

func (m *MemoryStore) UpsertCalendar(_ context.Context, c *Calendar) (*Calendar, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	cp := *c
	if cp.OwnerProfileID == "" && cp.OwnerUserID != "" {
		cp.OwnerProfileID = cp.OwnerUserID
	}
	if cp.OwnerUserID == "" && cp.OwnerProfileID != "" {
		cp.OwnerUserID = cp.OwnerProfileID
	}
	if cp.ID == "" {
		if cp.Kind == CalendarKindMain {
			cp.ID = MainCalendarID
		} else if cp.OwnerUserID != "" {
			cp.ID = "cal_" + cp.OwnerUserID
		} else {
			cp.ID = newID("cal")
		}
	}
	if cp.CalendarKind == "" {
		if cp.Kind == CalendarKindMain {
			cp.CalendarKind = CalendarTypeSyncMain
		} else {
			cp.CalendarKind = CalendarTypeUserPersonal
		}
	}
	if cp.SyncMode == "" {
		if cp.Kind == CalendarKindMain {
			cp.SyncMode = SyncModeBidirectional
		} else {
			cp.SyncMode = SyncModeOneWayImport
		}
	}
	if cp.PrivacyMode == "" {
		cp.PrivacyMode = PrivacyModeFullTitle
	}
	if cp.Color == "" {
		cp.Color = "#9333ea"
	}
	if existing, ok := m.calendars[cp.ID]; ok {
		cp.CreatedAt = existing.CreatedAt
		if cp.GoogleMirrorCalendarID == "" && existing.GoogleMirrorCalendarID != "" && c.GoogleMirrorCalendarID == "" {
			cp.GoogleMirrorCalendarID = existing.GoogleMirrorCalendarID
			cp.GoogleMirrorCalendarName = existing.GoogleMirrorCalendarName
		}
	} else {
		cp.CreatedAt = now
	}
	cp.UpdatedAt = now
	m.calendars[cp.ID] = &cp
	out := cp
	return &out, nil
}

func (m *MemoryStore) GetCalendar(_ context.Context, id string) (*Calendar, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.calendars[id]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *c
	return &cp, nil
}

func (m *MemoryStore) GetCalendarByOwner(_ context.Context, ownerUserID string) (*Calendar, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, c := range m.calendars {
		if c.Kind == CalendarKindCollaborator && c.OwnerUserID == ownerUserID {
			cp := *c
			return &cp, nil
		}
	}
	return nil, ErrNotFound
}

func (m *MemoryStore) ListCalendars(_ context.Context) ([]Calendar, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Calendar, 0, len(m.calendars))
	for _, c := range m.calendars {
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind == CalendarKindMain
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func (m *MemoryStore) CreateEvent(_ context.Context, ev *Event) (*Event, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	cp := *ev
	if cp.ID == "" {
		cp.ID = newID("evt")
	}
	if cp.CalendarID == "" {
		cp.CalendarID = MainCalendarID
	}
	if cp.Source == "" {
		cp.Source = SourceLocal
	}
	if cp.Visibility == "" {
		cp.Visibility = VisibilityHousehold
	}
	if !IsValidShareVisibility(cp.ShareVisibility) {
		cp.ShareVisibility = ShareVisibilityInherit
	}
	if cp.Status == "" {
		cp.Status = EventStatusConfirmed
	}
	if cp.Timezone == "" {
		cp.Timezone = "America/Chicago"
	}
	if cp.CreatedByUserID == "" && cp.CreatedBy != "" {
		cp.CreatedByUserID = cp.CreatedBy
	}
	if cp.CreatedBy == "" && cp.CreatedByUserID != "" {
		cp.CreatedBy = cp.CreatedByUserID
	}
	cp.StartAt = cp.StartAt.UTC()
	cp.EndAt = cp.EndAt.UTC()
	cp.Metadata = cloneMap(ev.Metadata)
	cp.CreatedAt = now
	cp.UpdatedAt = now
	m.events[cp.ID] = &cp
	out := cp
	out.Metadata = cloneMap(cp.Metadata)
	return &out, nil
}

func (m *MemoryStore) UpdateEvent(_ context.Context, ev *Event) (*Event, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	existing, ok := m.events[ev.ID]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *ev
	if cp.CalendarID == "" {
		cp.CalendarID = existing.CalendarID
		if cp.CalendarID == "" {
			cp.CalendarID = MainCalendarID
		}
	}
	if !IsValidShareVisibility(cp.ShareVisibility) {
		cp.ShareVisibility = existing.ShareVisibility
		if cp.ShareVisibility == "" {
			cp.ShareVisibility = ShareVisibilityInherit
		}
	}
	// Preserve original creator provenance if caller didn't populate it.
	if cp.CreatedBy == "" {
		cp.CreatedBy = existing.CreatedBy
	}
	if cp.CreatedByUserID == "" {
		cp.CreatedByUserID = existing.CreatedByUserID
	}
	if cp.CreatedByName == "" {
		cp.CreatedByName = existing.CreatedByName
	}
	if cp.CreatedByEmail == "" {
		cp.CreatedByEmail = existing.CreatedByEmail
	}
	cp.StartAt = cp.StartAt.UTC()
	cp.EndAt = cp.EndAt.UTC()
	cp.Metadata = cloneMap(ev.Metadata)
	cp.CreatedAt = existing.CreatedAt
	cp.UpdatedAt = time.Now().UTC()
	m.events[cp.ID] = &cp
	out := cp
	out.Metadata = cloneMap(cp.Metadata)
	return &out, nil
}

func (m *MemoryStore) GetEvent(_ context.Context, id string) (*Event, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ev, ok := m.events[id]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *ev
	cp.Metadata = cloneMap(ev.Metadata)
	return &cp, nil
}

func (m *MemoryStore) GetEventByExternalID(_ context.Context, calendarID, externalID string) (*Event, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, ev := range m.events {
		matchExt := ev.ExternalID != "" && ev.ExternalID == externalID
		matchMainG := ev.MainGoogleEventID != "" && ev.MainGoogleEventID == externalID
		if (matchExt || matchMainG) && (calendarID == "" || ev.ExternalCalendarID == calendarID) {
			cp := *ev
			cp.Metadata = cloneMap(ev.Metadata)
			return &cp, nil
		}
	}
	return nil, ErrNotFound
}

func (m *MemoryStore) ListEvents(_ context.Context, filter EventFilter) ([]Event, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Event, 0, len(m.events))
	for _, ev := range m.events {
		if !filter.IncludeCancelled && ev.Status == EventStatusCancelled {
			continue
		}
		if filter.CalendarID != "" {
			calID := ev.CalendarID
			if calID == "" {
				calID = MainCalendarID
			}
			matched := calID == filter.CalendarID
			if !matched && filter.IncludeApprovedMain && filter.CalendarID == MainCalendarID && ev.ApprovedForMain {
				matched = true
			}
			if !matched {
				continue
			}
		}
		if filter.Source != "" && ev.Source != filter.Source {
			continue
		}
		if filter.ICSFeedID != "" && ev.ICSFeedID != filter.ICSFeedID {
			continue
		}
		// Keep recurring events so ExpandEventsInRange can expand occurrences into [Start, End).
		if ev.RRule == "" {
			if !filter.End.IsZero() && !ev.StartAt.Before(filter.End) {
				continue
			}
			if !filter.Start.IsZero() && ev.EndAt.Before(filter.Start) {
				continue
			}
		}
		cp := *ev
		cp.Metadata = cloneMap(ev.Metadata)
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartAt.Before(out[j].StartAt) })
	return out, nil
}

func (m *MemoryStore) DeleteEvent(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.events[id]; !ok {
		return ErrNotFound
	}
	delete(m.events, id)
	return nil
}

func (m *MemoryStore) DeleteEventsByICSFeed(_ context.Context, feedID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, ev := range m.events {
		if ev.ICSFeedID == feedID {
			delete(m.events, id)
		}
	}
	return nil
}

func (m *MemoryStore) UpsertGoogleIntegration(_ context.Context, g *GoogleIntegration) (*GoogleIntegration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	cp := *g
	cp.GoogleEmail = strings.ToLower(strings.TrimSpace(cp.GoogleEmail))

	var existing *GoogleIntegration
	if cp.ID != "" {
		existing = m.google[cp.ID]
	}
	if existing == nil && cp.GoogleEmail != "" {
		for _, cur := range m.google {
			if strings.EqualFold(cur.GoogleEmail, cp.GoogleEmail) {
				existing = cur
				break
			}
		}
	}
	if existing == nil && cp.GoogleEmail == "" && cp.UserID != "" {
		for _, cur := range m.google {
			if cur.UserID == cp.UserID {
				existing = cur
				break
			}
		}
	}

	if existing != nil {
		cp.ID = existing.ID
		cp.CreatedAt = existing.CreatedAt
		if cp.EncryptedRefreshToken == "" {
			cp.EncryptedRefreshToken = existing.EncryptedRefreshToken
		}
	} else {
		if cp.ID == "" {
			cp.ID = newID("gint")
		}
		cp.CreatedAt = now
	}
	if cp.SyncMode == "" {
		cp.SyncMode = SyncModeBidirectional
	}
	if cp.TargetCalendarID == "" {
		cp.TargetCalendarID = MainCalendarID
	}
	// Keep legacy GmailEnabled mirrored with ScrapeGmail.
	if cp.GmailEnabled != cp.ScrapeGmail {
		if !cp.ScrapeGmail && cp.GmailEnabled && existing == nil {
			cp.ScrapeGmail = true
		} else {
			cp.GmailEnabled = cp.ScrapeGmail
		}
	}
	cp.UpdatedAt = now
	m.google[cp.ID] = &cp
	out := cp
	return &out, nil
}

func (m *MemoryStore) GetGoogleIntegration(_ context.Context, id string) (*GoogleIntegration, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if g, ok := m.google[id]; ok {
		cp := *g
		return &cp, nil
	}
	return nil, ErrNotFound
}

func (m *MemoryStore) ListGoogleIntegrations(_ context.Context) ([]GoogleIntegration, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]GoogleIntegration, 0, len(m.google))
	for _, g := range m.google {
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].SyncCalendar != out[j].SyncCalendar {
			return out[i].SyncCalendar
		}
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].GoogleEmail < out[j].GoogleEmail
	})
	return out, nil
}

func (m *MemoryStore) GetActiveGoogleIntegration(_ context.Context) (*GoogleIntegration, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var bestSync *GoogleIntegration
	var latest *GoogleIntegration
	for _, g := range m.google {
		if g.SyncCalendar && (bestSync == nil || g.UpdatedAt.After(bestSync.UpdatedAt)) {
			bestSync = g
		}
		if latest == nil || g.UpdatedAt.After(latest.UpdatedAt) {
			latest = g
		}
	}
	chosen := bestSync
	if chosen == nil {
		chosen = latest
	}
	if chosen == nil {
		return nil, ErrNotFound
	}
	cp := *chosen
	return &cp, nil
}

func (m *MemoryStore) DeleteGoogleIntegration(_ context.Context, idOrUserID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if idOrUserID == "" {
		clear(m.google)
		return nil
	}
	if _, ok := m.google[idOrUserID]; ok {
		delete(m.google, idOrUserID)
		return nil
	}
	for id, g := range m.google {
		if g.UserID == idOrUserID || strings.EqualFold(g.GoogleEmail, idOrUserID) {
			delete(m.google, id)
		}
	}
	return nil
}

func (m *MemoryStore) UpsertTriageItem(_ context.Context, item *TriageItem) (*TriageItem, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	if item.SourceRef != "" {
		for _, existing := range m.triage {
			if existing.Source == item.Source && existing.SourceRef == item.SourceRef {
				cp := *existing
				return &cp, nil
			}
		}
	}
	cp := *item
	if cp.ID == "" {
		cp.ID = newID("trg")
	}
	if cp.Status == "" {
		cp.Status = TriageStatusPending
	}
	cp.StartAt = cp.StartAt.UTC()
	cp.EndAt = cp.EndAt.UTC()
	cp.CreatedAt = now
	cp.UpdatedAt = now
	m.triage[cp.ID] = &cp
	out := cp
	return &out, nil
}

func (m *MemoryStore) GetTriageItem(_ context.Context, id string) (*TriageItem, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	it, ok := m.triage[id]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *it
	return &cp, nil
}

func (m *MemoryStore) ListTriageItems(_ context.Context, status string) ([]TriageItem, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]TriageItem, 0, len(m.triage))
	for _, it := range m.triage {
		if status != "" && it.Status != status {
			continue
		}
		out = append(out, *it)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartAt.Before(out[j].StartAt) })
	return out, nil
}

func (m *MemoryStore) UpdateTriageStatus(_ context.Context, id, status, approvedEventID string) (*TriageItem, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	it, ok := m.triage[id]
	if !ok {
		return nil, ErrNotFound
	}
	it.Status = status
	if approvedEventID != "" {
		it.ApprovedEventID = approvedEventID
	}
	it.UpdatedAt = time.Now().UTC()
	cp := *it
	return &cp, nil
}

func (m *MemoryStore) CreateICSFeed(_ context.Context, feed *ICSFeed) (*ICSFeed, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	cp := *feed
	if cp.ID == "" {
		cp.ID = newID("ics")
	}
	if cp.TargetCalendarID == "" {
		cp.TargetCalendarID = MainCalendarID
	}
	if cp.SyncMode == "" {
		cp.SyncMode = SyncModeOneWayImport
	}
	if cp.PrivacyMode == "" {
		cp.PrivacyMode = PrivacyModeBusyOnly
	}
	if cp.Label == "" {
		cp.Label = "Busy — Work"
	}
	cp.CreatedAt = now
	cp.UpdatedAt = now
	m.icsFeeds[cp.ID] = &cp
	out := cp
	return &out, nil
}

func (m *MemoryStore) UpdateICSFeed(_ context.Context, feed *ICSFeed) (*ICSFeed, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	existing, ok := m.icsFeeds[feed.ID]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *feed
	cp.CreatedAt = existing.CreatedAt
	cp.UpdatedAt = time.Now().UTC()
	m.icsFeeds[cp.ID] = &cp
	out := cp
	return &out, nil
}

func (m *MemoryStore) GetICSFeed(_ context.Context, id string) (*ICSFeed, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	f, ok := m.icsFeeds[id]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *f
	return &cp, nil
}

func (m *MemoryStore) ListICSFeeds(_ context.Context) ([]ICSFeed, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]ICSFeed, 0, len(m.icsFeeds))
	for _, f := range m.icsFeeds {
		out = append(out, *f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

func (m *MemoryStore) DeleteICSFeed(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.icsFeeds[id]; !ok {
		return ErrNotFound
	}
	delete(m.icsFeeds, id)
	return nil
}

func (m *MemoryStore) CreateBookingLink(_ context.Context, link *BookingLink) (*BookingLink, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	slug := strings.ToLower(strings.TrimSpace(link.Slug))
	for _, existing := range m.bookingLinks {
		if existing.Slug == slug {
			return nil, ErrConflict
		}
	}
	now := time.Now().UTC()
	cp := *link
	cp.Slug = slug
	if cp.ID == "" {
		cp.ID = newID("blk")
	}
	cp.Availability = cloneAvailMap(link.Availability)
	cp.CreatedAt = now
	cp.UpdatedAt = now
	m.bookingLinks[cp.ID] = &cp
	out := cp
	out.Availability = cloneAvailMap(cp.Availability)
	return &out, nil
}

func (m *MemoryStore) UpdateBookingLink(_ context.Context, link *BookingLink) (*BookingLink, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	existing, ok := m.bookingLinks[link.ID]
	if !ok {
		return nil, ErrNotFound
	}
	slug := strings.ToLower(strings.TrimSpace(link.Slug))
	for _, other := range m.bookingLinks {
		if other.ID != link.ID && other.Slug == slug {
			return nil, ErrConflict
		}
	}
	cp := *link
	cp.Slug = slug
	cp.Availability = cloneAvailMap(link.Availability)
	cp.CreatedAt = existing.CreatedAt
	cp.UpdatedAt = time.Now().UTC()
	m.bookingLinks[cp.ID] = &cp
	out := cp
	out.Availability = cloneAvailMap(cp.Availability)
	return &out, nil
}

func (m *MemoryStore) GetBookingLink(_ context.Context, id string) (*BookingLink, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	l, ok := m.bookingLinks[id]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *l
	cp.Availability = cloneAvailMap(l.Availability)
	return &cp, nil
}

func (m *MemoryStore) GetBookingLinkBySlug(_ context.Context, slug string) (*BookingLink, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	want := strings.ToLower(strings.TrimSpace(slug))
	for _, l := range m.bookingLinks {
		if l.Slug == want {
			cp := *l
			cp.Availability = cloneAvailMap(l.Availability)
			return &cp, nil
		}
	}
	return nil, ErrNotFound
}

func (m *MemoryStore) ListBookingLinks(_ context.Context, activeOnly bool) ([]BookingLink, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]BookingLink, 0, len(m.bookingLinks))
	for _, l := range m.bookingLinks {
		if activeOnly && !l.Active {
			continue
		}
		cp := *l
		cp.Availability = cloneAvailMap(l.Availability)
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out, nil
}

func (m *MemoryStore) DeleteBookingLink(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.bookingLinks[id]; !ok {
		return ErrNotFound
	}
	delete(m.bookingLinks, id)
	return nil
}

func (m *MemoryStore) CreateBooking(_ context.Context, b *Booking) (*Booking, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *b
	if cp.ID == "" {
		cp.ID = newID("bkg")
	}
	cp.StartAt = cp.StartAt.UTC()
	cp.EndAt = cp.EndAt.UTC()
	cp.CreatedAt = time.Now().UTC()
	m.bookings[cp.ID] = &cp
	out := cp
	return &out, nil
}

func (m *MemoryStore) GetBooking(_ context.Context, id string) (*Booking, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	b, ok := m.bookings[id]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *b
	return &cp, nil
}

func (m *MemoryStore) ListBookings(_ context.Context, bookingLinkID string) ([]Booking, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Booking, 0, len(m.bookings))
	for _, b := range m.bookings {
		if bookingLinkID != "" && b.BookingLinkID != bookingLinkID {
			continue
		}
		out = append(out, *b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartAt.Before(out[j].StartAt) })
	return out, nil
}

func (m *MemoryStore) CreateContributorAvailability(_ context.Context, a *ContributorAvailability) (*ContributorAvailability, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	cp := *a
	if cp.ID == "" {
		cp.ID = newID("cav")
	}
	cp.StartAt = cp.StartAt.UTC()
	cp.EndAt = cp.EndAt.UTC()
	cp.CreatedAt = now
	cp.UpdatedAt = now
	m.contribAvail[cp.ID] = &cp
	out := cp
	return &out, nil
}

func (m *MemoryStore) UpdateContributorAvailability(_ context.Context, a *ContributorAvailability) (*ContributorAvailability, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	existing, ok := m.contribAvail[a.ID]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *a
	cp.StartAt = cp.StartAt.UTC()
	cp.EndAt = cp.EndAt.UTC()
	cp.CreatedAt = existing.CreatedAt
	cp.UpdatedAt = time.Now().UTC()
	m.contribAvail[cp.ID] = &cp
	out := cp
	return &out, nil
}

func (m *MemoryStore) GetContributorAvailability(_ context.Context, id string) (*ContributorAvailability, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	a, ok := m.contribAvail[id]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *a
	return &cp, nil
}

func (m *MemoryStore) ListContributorAvailability(_ context.Context, contributorUserID string, start, end time.Time) ([]ContributorAvailability, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]ContributorAvailability, 0, len(m.contribAvail))
	for _, a := range m.contribAvail {
		if contributorUserID != "" && a.ContributorUserID != contributorUserID {
			continue
		}
		if a.RRule == "" {
			if !end.IsZero() && !a.StartAt.Before(end) {
				continue
			}
			if !start.IsZero() && a.EndAt.Before(start) {
				continue
			}
		}
		cp := *a
		if prof, ok := m.profiles[a.ContributorUserID]; ok {
			cp.ContributorName = prof.DisplayName
		}
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartAt.Before(out[j].StartAt) })
	return out, nil
}

func (m *MemoryStore) DeleteContributorAvailability(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.contribAvail[id]; !ok {
		return ErrNotFound
	}
	delete(m.contribAvail, id)
	return nil
}

func (m *MemoryStore) CreateShiftRequest(_ context.Context, s *ShiftRequest) (*ShiftRequest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	cp := *s
	if cp.ID == "" {
		cp.ID = newID("shf")
	}
	if cp.Status == "" {
		cp.Status = ShiftStatusPending
	}
	cp.StartAt = cp.StartAt.UTC()
	cp.EndAt = cp.EndAt.UTC()
	cp.CreatedAt = now
	cp.UpdatedAt = now
	m.shifts[cp.ID] = &cp
	out := cp
	return &out, nil
}

func (m *MemoryStore) UpdateShiftRequest(_ context.Context, s *ShiftRequest) (*ShiftRequest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	existing, ok := m.shifts[s.ID]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *s
	cp.StartAt = cp.StartAt.UTC()
	cp.EndAt = cp.EndAt.UTC()
	cp.CreatedAt = existing.CreatedAt
	cp.UpdatedAt = time.Now().UTC()
	m.shifts[cp.ID] = &cp
	out := cp
	return &out, nil
}

func (m *MemoryStore) GetShiftRequest(_ context.Context, id string) (*ShiftRequest, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.shifts[id]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *s
	return &cp, nil
}

func (m *MemoryStore) ListShiftRequests(_ context.Context, contributorUserID string) ([]ShiftRequest, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]ShiftRequest, 0, len(m.shifts))
	for _, s := range m.shifts {
		if contributorUserID != "" && s.ContributorUserID != contributorUserID {
			continue
		}
		cp := *s
		if prof, ok := m.profiles[s.ContributorUserID]; ok {
			cp.ContributorName = prof.DisplayName
		}
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartAt.Before(out[j].StartAt) })
	return out, nil
}

func (m *MemoryStore) DeleteShiftRequest(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.shifts[id]; !ok {
		return ErrNotFound
	}
	delete(m.shifts, id)
	return nil
}

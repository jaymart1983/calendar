package domain

import (
	"errors"
	"time"
)

var (
	ErrNotFound     = errors.New("not found")
	ErrForbidden    = errors.New("forbidden")
	ErrConflict     = errors.New("conflict")
	ErrInvalidInput = errors.New("invalid input")
)

const (
	RoleAdmin       = "admin"
	RoleMember      = "member"
	RoleContributor = "contributor"
)

const (
	SourceLocal        = "local"
	SourceGoogle       = "google"
	SourceM365Busy     = "m365_busy"
	SourceBabysitter   = "babysitter"
	SourceBooking      = "booking"
	SourceAIEmail      = "ai_email"
	SourceAIScreenshot = "ai_screenshot"
)

const (
	VisibilityHousehold       = "household"
	VisibilityBusyOnly        = "busy_only"
	VisibilityContributorOnly = "contributor_only"
)

const (
	EventStatusConfirmed = "confirmed"
	EventStatusTentative = "tentative"
	EventStatusCancelled = "cancelled"
)

const (
	TriageStatusPending   = "pending"
	TriageStatusApproved  = "approved"
	TriageStatusDismissed = "dismissed"
)

const (
	PrivacyModeBusyOnly  = "busy_only"
	PrivacyModeFullTitle = "full_title"
)

const (
	ShiftStatusPending   = "pending"
	ShiftStatusAccepted  = "accepted"
	ShiftStatusDeclined  = "declined"
	ShiftStatusCancelled = "cancelled"
)

const (
	CalendarTypeSyncMain     = "sync_main"
	CalendarTypeUserPersonal = "user_personal"
	CalendarTypeImportFeed   = "import_feed"

	SyncModeBidirectional = "bidirectional_sync"
	SyncModeOneWayImport  = "one_way_import"
)

// Calendar represents a first-class calendar (either Main Shared Calendar or a managed user/collaborator's personal calendar).
type Calendar struct {
	ID                       string    `json:"id"`
	Name                     string    `json:"name"`
	Kind                     string    `json:"kind"` // main | collaborator
	OwnerUserID              string    `json:"owner_user_id,omitempty"`
	OwnerProfileID           string    `json:"owner_profile_id,omitempty"`
	CalendarKind             string    `json:"calendar_kind"` // sync_main | user_personal | import_feed
	SyncMode                 string    `json:"sync_mode"`     // bidirectional_sync | one_way_import
	GoogleMirrorCalendarID   string    `json:"google_mirror_calendar_id,omitempty"`
	GoogleMirrorCalendarName string    `json:"google_mirror_calendar_name,omitempty"`
	MirrorToGoogle           bool      `json:"mirror_to_google"`
	BlocksBooking            bool      `json:"blocks_booking"`
	PrivacyMode              string    `json:"privacy_mode"` // full_title | busy_only
	Color                    string    `json:"color"`
	CreatedAt                time.Time `json:"created_at"`
	UpdatedAt                time.Time `json:"updated_at"`

	// Computed presentation fields for the requesting viewer
	Writable    bool   `json:"writable,omitempty"`
	AccessLevel string `json:"access_level,omitempty"` // full_details | titles_only | availability_only | none
}

// Profile represents a Calendar domain user profile with strict role separation.
// Managed user profiles may have an empty Email initially and link an email later.
type Profile struct {
	UserID             string    `json:"user_id"`
	Email              string    `json:"email"`
	Phone              string    `json:"phone,omitempty"`
	DisplayName        string    `json:"display_name"`
	DomainRole         string    `json:"domain_role"`          // admin | member | contributor
	MainCalendarAccess string    `json:"main_calendar_access"` // none | availability_only | titles_only | full_details
	Timezone           string    `json:"timezone"`
	Color              string    `json:"color"`
	InvitedBy          string    `json:"invited_by,omitempty"`
	Active             bool      `json:"active"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
}

// IsHousehold reports whether the profile belongs to a household admin or member.
func (p *Profile) IsHousehold() bool {
	return p != nil && (p.DomainRole == RoleAdmin || p.DomainRole == RoleMember)
}

// IsAdmin reports whether the profile has household admin privileges.
func (p *Profile) IsAdmin() bool {
	return p != nil && p.DomainRole == RoleAdmin
}

// IsContributor reports whether the profile is a strictly scoped contributor/babysitter.
func (p *Profile) IsContributor() bool {
	return p != nil && p.DomainRole == RoleContributor
}

// Event represents a calendar event belonging to either the Main Shared Calendar
// or a specific collaborator's separate personal calendar.
type Event struct {
	ID                 string         `json:"id"`
	CalendarID         string         `json:"calendar_id"`
	Title              string         `json:"title"`
	Description        string         `json:"description,omitempty"`
	Location           string         `json:"location,omitempty"`
	StartAt            time.Time      `json:"start_at"`
	EndAt              time.Time      `json:"end_at"`
	AllDay             bool           `json:"all_day"`
	Timezone           string         `json:"timezone"`
	RRule              string         `json:"rrule,omitempty"`
	Source             string         `json:"source"`
	Visibility         string         `json:"visibility"`
	ShareVisibility    string         `json:"share_visibility"` // inherit | private | availability_only | titles_only | full_details
	ExternalID         string         `json:"external_id,omitempty"`
	ExternalETag       string         `json:"external_etag,omitempty"`
	ExternalCalendarID string         `json:"external_calendar_id,omitempty"`
	ICSFeedID          string         `json:"ics_feed_id,omitempty"`
	OwnerUserID        string         `json:"owner_user_id,omitempty"`
	CreatedBy          string         `json:"created_by,omitempty"`
	CreatedByUserID    string         `json:"created_by_user_id,omitempty"`
	CreatedByName      string         `json:"created_by_name,omitempty"`
	CreatedByEmail     string         `json:"created_by_email,omitempty"`
	ApprovedForMain    bool           `json:"approved_for_main"`
	ApprovedByUserID   string         `json:"approved_by_user_id,omitempty"`
	ApprovedByName     string         `json:"approved_by_name,omitempty"`
	ApprovedAt             *time.Time     `json:"approved_at,omitempty"`
	MainGoogleEventID      string         `json:"main_google_event_id,omitempty"`
	GoogleMirrorEventID    string         `json:"google_mirror_event_id,omitempty"`
	GoogleMirrorCalendarID string         `json:"google_mirror_calendar_id,omitempty"`
	Status                 string         `json:"status"`
	Metadata           map[string]any `json:"metadata,omitempty"`
	CreatedAt          time.Time      `json:"created_at"`
	UpdatedAt          time.Time      `json:"updated_at"`

	// Computed presentation fields (not persisted directly)
	OccurrenceID        string   `json:"occurrence_id,omitempty"`
	SourceCalendarName  string   `json:"source_calendar_name,omitempty"`
	OnMainCalendar      bool     `json:"on_main_calendar,omitempty"`
	HasConflict         bool     `json:"has_conflict,omitempty"`
	ConflictIDs         []string `json:"conflict_ids,omitempty"`
	ReadOnly            bool     `json:"read_only,omitempty"`
	Redacted            bool     `json:"redacted,omitempty"`
	EffectiveVisibility string   `json:"effective_visibility,omitempty"`
}

// EventFilter scopes event queries.
type EventFilter struct {
	CalendarID          string
	IncludeApprovedMain bool
	Start               time.Time
	End                 time.Time
	Source              string
	ICSFeedID           string
	IncludeCancelled    bool
}

// FreeSlot represents a computed available time window.
type FreeSlot struct {
	StartAt time.Time `json:"start_at"`
	EndAt   time.Time `json:"end_at"`
}

// GoogleIntegration holds admin Google Calendar & Gmail OAuth state (tokens encrypted at rest).
type GoogleIntegration struct {
	ID                    string     `json:"id"`
	UserID                string     `json:"user_id"`
	GoogleEmail           string     `json:"google_email"`
	EncryptedRefreshToken string     `json:"-"`
	EncryptedAccessToken  string     `json:"-"`
	TokenExpiry           *time.Time `json:"token_expiry,omitempty"`
	SelectedCalendarID    string     `json:"selected_calendar_id"`
	SelectedCalendarName  string     `json:"selected_calendar_name"`
	SyncToken             string     `json:"-"`
	SyncMode              string     `json:"sync_mode"` // bidirectional_sync | one_way_import
	TargetCalendarID      string     `json:"target_calendar_id,omitempty"`
	SyncCalendar          bool       `json:"sync_calendar"`
	ScrapeGmail           bool       `json:"scrape_gmail"`
	GmailEnabled          bool       `json:"gmail_enabled"`
	NeedsReconnect        bool       `json:"needs_reconnect"`
	GmailLastCheckedAt    *time.Time `json:"gmail_last_checked_at,omitempty"`
	LastSyncAt            *time.Time `json:"last_sync_at,omitempty"`
	LastError             string     `json:"last_error,omitempty"`
	CreatedAt             time.Time  `json:"created_at"`
	UpdatedAt             time.Time  `json:"updated_at"`
}

// TriageItem represents a candidate event extracted by AI from Gmail or a screenshot.
type TriageItem struct {
	ID              string    `json:"id"`
	Source          string    `json:"source"` // gmail | screenshot
	SourceRef       string    `json:"source_ref,omitempty"`
	SourceSubject   string    `json:"source_subject,omitempty"`
	SourceSnippet   string    `json:"source_snippet,omitempty"`
	Title           string    `json:"title"`
	Description     string    `json:"description,omitempty"`
	Location        string    `json:"location,omitempty"`
	StartAt         time.Time `json:"start_at"`
	EndAt           time.Time `json:"end_at"`
	AllDay          bool      `json:"all_day"`
	Timezone        string    `json:"timezone"`
	Confidence      float64   `json:"confidence"`
	ConflictWarning string    `json:"conflict_warning,omitempty"`
	Status          string    `json:"status"` // pending | approved | dismissed
	ApprovedEventID string    `json:"approved_event_id,omitempty"`
	CreatedBy       string    `json:"created_by,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// ICSFeed represents an M365 or external published ICS feed configuration (strict one-way import).
type ICSFeed struct {
	ID               string     `json:"id"`
	Name             string     `json:"name"`
	Label            string     `json:"label"`
	EncryptedURL     string     `json:"-"`
	OwnerProfileID   string     `json:"owner_profile_id,omitempty"`
	TargetCalendarID string     `json:"target_calendar_id"`
	SyncMode         string     `json:"sync_mode"` // one_way_import
	PrivacyMode      string     `json:"privacy_mode"` // busy_only | full_title
	PushToGoogle     bool       `json:"push_to_google"`
	MirrorToGoogle   bool       `json:"mirror_to_google"`
	BlocksBooking    bool       `json:"blocks_booking"`
	Enabled          bool       `json:"enabled"`
	LastFetchedAt    *time.Time `json:"last_fetched_at,omitempty"`
	LastETag         string     `json:"-"`
	LastError        string     `json:"last_error,omitempty"`
	CreatedBy        string     `json:"created_by,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

// DayWindow defines open booking hours for a weekday ("09:00"-"17:00").
type DayWindow struct {
	Enabled bool   `json:"enabled"`
	Start   string `json:"start"` // HH:MM
	End     string `json:"end"`   // HH:MM
}

// BookingLink defines a public /book/[slug] scheduling page.
type BookingLink struct {
	ID               string               `json:"id"`
	Slug             string               `json:"slug"`
	Title            string               `json:"title"`
	Description      string               `json:"description,omitempty"`
	OwnerUserID      string               `json:"owner_user_id"`
	DurationMinutes  int                  `json:"duration_minutes"`
	BufferMinutes    int                  `json:"buffer_minutes"`
	HorizonDays      int                  `json:"horizon_days"`
	Timezone         string               `json:"timezone"`
	Availability     map[string]DayWindow `json:"availability"` // "0".."6" (Sun..Sat)
	RequiresApproval bool                 `json:"requires_approval"`
	Active           bool                 `json:"active"`
	CreatedAt        time.Time            `json:"created_at"`
	UpdatedAt        time.Time            `json:"updated_at"`
}

// Booking represents a guest reservation submitted through a public booking link.
type Booking struct {
	ID            string    `json:"id"`
	BookingLinkID string    `json:"booking_link_id"`
	EventID       string    `json:"event_id,omitempty"`
	GuestName     string    `json:"guest_name"`
	GuestEmail    string    `json:"guest_email"`
	GuestNotes    string    `json:"guest_notes,omitempty"`
	StartAt       time.Time `json:"start_at"`
	EndAt         time.Time `json:"end_at"`
	Status        string    `json:"status"` // confirmed | pending | cancelled
	CreatedAt     time.Time `json:"created_at"`
}

// ContributorAvailability represents an availability or class schedule block for a contributor.
type ContributorAvailability struct {
	ID                string    `json:"id"`
	ContributorUserID string    `json:"contributor_user_id"`
	ContributorName   string    `json:"contributor_name,omitempty"`
	Title             string    `json:"title"`
	Kind              string    `json:"kind"` // available | unavailable | class
	StartAt           time.Time `json:"start_at"`
	EndAt             time.Time `json:"end_at"`
	RRule             string    `json:"rrule,omitempty"`
	Source            string    `json:"source"` // manual | ai_screenshot
	Notes             string    `json:"notes,omitempty"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}

// ShiftRequest represents a babysitting shift request sent to a contributor.
type ShiftRequest struct {
	ID                string     `json:"id"`
	ContributorUserID string     `json:"contributor_user_id"`
	ContributorName   string     `json:"contributor_name,omitempty"`
	RequestedBy       string     `json:"requested_by"`
	Title             string     `json:"title"`
	Notes             string     `json:"notes,omitempty"`
	Location          string     `json:"location,omitempty"`
	StartAt           time.Time  `json:"start_at"`
	EndAt             time.Time  `json:"end_at"`
	Status            string     `json:"status"` // pending | accepted | declined | cancelled
	EventID           string     `json:"event_id,omitempty"`
	RespondedAt       *time.Time `json:"responded_at,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

// DefaultAvailability returns standard Mon-Fri 09:00-17:00 booking windows.
func DefaultAvailability() map[string]DayWindow {
	return map[string]DayWindow{
		"0": {Enabled: false, Start: "09:00", End: "17:00"},
		"1": {Enabled: true, Start: "09:00", End: "17:00"},
		"2": {Enabled: true, Start: "09:00", End: "17:00"},
		"3": {Enabled: true, Start: "09:00", End: "17:00"},
		"4": {Enabled: true, Start: "09:00", End: "17:00"},
		"5": {Enabled: true, Start: "09:00", End: "17:00"},
		"6": {Enabled: false, Start: "09:00", End: "17:00"},
	}
}

// IsValidSource checks whether source is an allowed calendar.events.source value.
func IsValidSource(source string) bool {
	switch source {
	case SourceLocal, SourceGoogle, SourceM365Busy, SourceBabysitter, SourceBooking, SourceAIEmail, SourceAIScreenshot, SourceCollaborator:
		return true
	default:
		return false
	}
}

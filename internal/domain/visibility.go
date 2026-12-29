package domain

import "strings"

const (
	MainCalendarID = "main"

	CalendarKindMain         = "main"
	CalendarKindCollaborator = "collaborator"

	// Collaborator Main Shared Calendar access levels
	AccessNone             = "none"
	AccessAvailabilityOnly = "availability_only"
	AccessTitlesOnly       = "titles_only"
	AccessFullDetails      = "full_details"

	// Per-event visibility overrides on Main Shared Calendar
	ShareVisibilityInherit          = "inherit"
	ShareVisibilityPrivate          = "private"
	ShareVisibilityAvailabilityOnly = "availability_only"
	ShareVisibilityTitlesOnly       = "titles_only"
	ShareVisibilityFullDetails      = "full_details"

	// Additional event source for collaborator personal calendars
	SourceCollaborator = "collaborator"
)

// IsValidMainCalendarAccess checks whether level is a valid collaborator access permission.
func IsValidMainCalendarAccess(level string) bool {
	switch strings.TrimSpace(level) {
	case AccessNone, AccessAvailabilityOnly, AccessTitlesOnly, AccessFullDetails:
		return true
	default:
		return false
	}
}

// IsValidShareVisibility checks whether vis is a valid per-event share_visibility value.
func IsValidShareVisibility(vis string) bool {
	switch strings.TrimSpace(vis) {
	case ShareVisibilityInherit, ShareVisibilityPrivate, ShareVisibilityAvailabilityOnly, ShareVisibilityTitlesOnly, ShareVisibilityFullDetails:
		return true
	default:
		return false
	}
}

func accessRank(level string) int {
	switch strings.TrimSpace(level) {
	case AccessNone:
		return 0
	case AccessAvailabilityOnly:
		return 1
	case AccessTitlesOnly:
		return 2
	case AccessFullDetails:
		return 3
	default:
		return 1 // Fail-safe default: availability_only
	}
}

func visibilityCapRank(shareVis string, viewerRank int) int {
	switch strings.TrimSpace(shareVis) {
	case ShareVisibilityPrivate:
		return 0 // Household/admin only — never shown to external collaborators
	case ShareVisibilityAvailabilityOnly:
		return 1
	case ShareVisibilityTitlesOnly:
		return 2
	case ShareVisibilityFullDetails:
		return 3
	case ShareVisibilityInherit, "":
		return viewerRank
	default:
		return 1
	}
}

// SanitizeEventForCollaborator applies strict server-side visibility redaction for a
// collaborator viewing an event on the Main Shared Calendar.
// Returns (sanitizedEvent, true) if visible, or (Event{}, false) if hidden.
func SanitizeEventForCollaborator(ev Event, viewerAccess string) (Event, bool) {
	vRank := accessRank(viewerAccess)
	if vRank == 0 {
		return Event{}, false
	}

	evCap := visibilityCapRank(ev.ShareVisibility, vRank)
	// M365 busy-only blocks are always capped at availability_only for collaborators.
	if ev.Visibility == VisibilityBusyOnly && evCap > 1 {
		evCap = 1
	}
	effRank := vRank
	if evCap < effRank {
		effRank = evCap
	}
	if effRank == 0 {
		return Event{}, false
	}

	out := Event{
		ID:                 ev.ID,
		OccurrenceID:       ev.OccurrenceID,
		CalendarID:         ev.CalendarID,
		SourceCalendarName: ev.SourceCalendarName,
		OnMainCalendar:     ev.CalendarID == MainCalendarID || ev.CalendarID == "" || ev.ApprovedForMain,
		ApprovedForMain:    ev.ApprovedForMain,
		StartAt:            ev.StartAt,
		EndAt:              ev.EndAt,
		AllDay:             ev.AllDay,
		Timezone:           ev.Timezone,
		Source:             ev.Source,
		Status:             ev.Status,
		ReadOnly:           true,
		HasConflict:        ev.HasConflict,
		ShareVisibility:    ev.ShareVisibility,
	}
	if out.CalendarID == "" {
		out.CalendarID = MainCalendarID
	}

	switch effRank {
	case 1:
		// Free/Busy ONLY: strip title, description, location, creator identity, attendees, and metadata server-side.
		out.Title = "Busy"
		out.Description = ""
		out.Location = ""
		out.CreatedByName = ""
		out.CreatedByEmail = ""
		out.ApprovedByName = ""
		out.Metadata = nil
		out.Redacted = true
		out.EffectiveVisibility = AccessAvailabilityOnly
	case 2:
		// Titles Only: expose title + timing + provenance name, strip descriptions/locations/notes/attendees/metadata.
		out.Title = ev.Title
		out.Description = ""
		out.Location = ""
		out.CreatedByName = ev.CreatedByName
		out.ApprovedByName = ev.ApprovedByName
		out.Metadata = nil
		out.Redacted = true
		out.EffectiveVisibility = AccessTitlesOnly
	default:
		// Full Details: expose title, description, location, and provenance (still strip internal sync/email metadata).
		out.Title = ev.Title
		out.Description = ev.Description
		out.Location = ev.Location
		out.CreatedByName = ev.CreatedByName
		out.ApprovedByName = ev.ApprovedByName
		out.Metadata = nil
		out.Redacted = false
		out.EffectiveVisibility = AccessFullDetails
	}
	return out, true
}

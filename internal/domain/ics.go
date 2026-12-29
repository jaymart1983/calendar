package domain

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// windowsToIANA maps common Microsoft 365 / Exchange TZIDs to IANA timezones.
var windowsToIANA = map[string]string{
	"UTC":                            "UTC",
	"Coordinated Universal Time":     "UTC",
	"GMT Standard Time":              "Europe/London",
	"Eastern Standard Time":          "America/New_York",
	"US Eastern Standard Time":       "America/New_York",
	"Central Standard Time":          "America/Chicago",
	"Mountain Standard Time":         "America/Denver",
	"US Mountain Standard Time":      "America/Phoenix",
	"Pacific Standard Time":          "America/Los_Angeles",
	"Alaskan Standard Time":          "America/Anchorage",
	"Hawaiian Standard Time":         "Pacific/Honolulu",
	"Atlantic Standard Time":         "America/Halifax",
	"W. Europe Standard Time":        "Europe/Berlin",
	"Central Europe Standard Time":   "Europe/Budapest",
	"Romance Standard Time":          "Europe/Paris",
	"India Standard Time":            "Asia/Kolkata",
	"Tokyo Standard Time":            "Asia/Tokyo",
	"AUS Eastern Standard Time":      "Australia/Sydney",
}

// ParsedICSEvent represents a single parsed VEVENT from an ICS feed.
type ParsedICSEvent struct {
	UID         string
	Summary     string
	Description string
	Location    string
	StartAt     time.Time
	EndAt       time.Time
	AllDay      bool
	Timezone    string
	RRule       string
	ExDates     []time.Time
	Transparent bool
	Cancelled   bool
}

// ParseICS parses an RFC 5545 iCalendar payload (supporting folded lines, VTIMEZONE,
// Windows TZID mapping, RRULE, EXDATE, DURATION, TRANSP:TRANSPARENT, and STATUS:CANCELLED)
// and expands non-transparent, non-cancelled events overlapping [windowStart, windowEnd).
func ParseICS(raw string, windowStart, windowEnd time.Time) []Event {
	lines := unfoldICSLines(raw)

	// Pass 1: extract VTIMEZONE offset fallbacks (TZID -> fixed offset seconds).
	tzOffsets := make(map[string]int)
	inVTimezone := false
	curTZID := ""
	for _, line := range lines {
		upper := strings.ToUpper(line)
		switch {
		case upper == "BEGIN:VTIMEZONE":
			inVTimezone = true
			curTZID = ""
		case upper == "END:VTIMEZONE":
			inVTimezone = false
			curTZID = ""
		case inVTimezone && strings.HasPrefix(upper, "TZID:"):
			curTZID = strings.TrimSpace(line[5:])
		case inVTimezone && curTZID != "" && strings.HasPrefix(upper, "TZOFFSETTO:"):
			if _, exists := tzOffsets[curTZID]; !exists {
				if sec, ok := parseICSTZOffset(strings.TrimSpace(line[11:])); ok {
					tzOffsets[curTZID] = sec
				}
			}
		}
	}

	// Pass 2: parse VEVENT blocks.
	var parsed []ParsedICSEvent
	var cur *ParsedICSEvent
	var curDuration string
	inAlarm := false

	for _, line := range lines {
		upper := strings.ToUpper(line)
		if upper == "BEGIN:VALARM" {
			inAlarm = true
			continue
		}
		if upper == "END:VALARM" {
			inAlarm = false
			continue
		}
		if inAlarm {
			continue
		}
		if upper == "BEGIN:VEVENT" {
			cur = &ParsedICSEvent{}
			curDuration = ""
			continue
		}
		if upper == "END:VEVENT" {
			if cur != nil {
				if cur.EndAt.IsZero() && !cur.StartAt.IsZero() {
					if d, ok := parseICSDuration(curDuration); ok && d > 0 {
						cur.EndAt = cur.StartAt.Add(d)
					} else if cur.AllDay {
						cur.EndAt = cur.StartAt.Add(24 * time.Hour)
					} else {
						cur.EndAt = cur.StartAt.Add(30 * time.Minute)
					}
				}
				if !cur.StartAt.IsZero() && !cur.Transparent && !cur.Cancelled {
					parsed = append(parsed, *cur)
				}
			}
			cur = nil
			continue
		}
		if cur == nil {
			continue
		}

		name, params, val := splitICSProperty(line)
		switch name {
		case "UID":
			cur.UID = strings.TrimSpace(val)
		case "SUMMARY":
			cur.Summary = unescapeICSText(val)
		case "DESCRIPTION":
			cur.Description = unescapeICSText(val)
		case "LOCATION":
			cur.Location = unescapeICSText(val)
		case "RRULE":
			cur.RRule = strings.TrimSpace(val)
		case "DURATION":
			curDuration = strings.TrimSpace(val)
		case "STATUS":
			if strings.EqualFold(strings.TrimSpace(val), "CANCELLED") {
				cur.Cancelled = true
			}
		case "TRANSP":
			if strings.EqualFold(strings.TrimSpace(val), "TRANSPARENT") {
				cur.Transparent = true
			}
		case "X-MICROSOFT-CDO-BUSYSTATUS":
			if strings.EqualFold(strings.TrimSpace(val), "FREE") {
				cur.Transparent = true
			}
		case "DTSTART":
			loc, tzName := resolveICSLoc(params["TZID"], tzOffsets)
			if t, allDay, ok := parseICSPropTime(val, params["VALUE"], loc); ok {
				cur.StartAt = t
				cur.AllDay = allDay
				if tzName != "" {
					cur.Timezone = tzName
				}
			}
		case "DTEND":
			loc, _ := resolveICSLoc(params["TZID"], tzOffsets)
			if t, _, ok := parseICSPropTime(val, params["VALUE"], loc); ok {
				cur.EndAt = t
			}
		case "EXDATE":
			loc, _ := resolveICSLoc(params["TZID"], tzOffsets)
			for _, part := range strings.Split(val, ",") {
				if t, _, ok := parseICSPropTime(part, params["VALUE"], loc); ok {
					cur.ExDates = append(cur.ExDates, t)
				}
			}
		}
	}

	var out []Event
	for idx, pe := range parsed {
		uid := pe.UID
		if uid == "" {
			uid = fmt.Sprintf("ics-%d-%d", idx, pe.StartAt.Unix())
		}
		tz := pe.Timezone
		if tz == "" {
			tz = "UTC"
		}
		base := Event{
			ID:          uid,
			ExternalID:  uid,
			Title:       strings.TrimSpace(pe.Summary),
			Description: strings.TrimSpace(pe.Description),
			Location:    strings.TrimSpace(pe.Location),
			StartAt:     pe.StartAt.UTC(),
			EndAt:       pe.EndAt.UTC(),
			AllDay:      pe.AllDay,
			Timezone:    tz,
			RRule:       pe.RRule,
			Source:      SourceM365Busy,
			Status:      EventStatusConfirmed,
		}
		occurrences := ExpandEventOccurrences(base, windowStart, windowEnd, pe.ExDates)
		for _, occ := range occurrences {
			occ.RRule = "" // Store concrete expanded occurrences for mirrored feeds.
			out = append(out, occ)
		}
	}
	return out
}

func unfoldICSLines(raw string) []string {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	rawLines := strings.Split(normalized, "\n")
	var out []string
	for _, l := range rawLines {
		if len(l) > 0 && (l[0] == ' ' || l[0] == '\t') && len(out) > 0 {
			out[len(out)-1] += l[1:]
		} else if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return out
}

func splitICSProperty(line string) (string, map[string]string, string) {
	// Find first ':' outside quotes.
	inQuotes := false
	colonIdx := -1
	for i := 0; i < len(line); i++ {
		if line[i] == '"' {
			inQuotes = !inQuotes
		} else if line[i] == ':' && !inQuotes {
			colonIdx = i
			break
		}
	}
	if colonIdx < 0 {
		return strings.ToUpper(strings.TrimSpace(line)), nil, ""
	}
	head := line[:colonIdx]
	val := line[colonIdx+1:]
	parts := strings.Split(head, ";")
	name := strings.ToUpper(strings.TrimSpace(parts[0]))
	params := make(map[string]string)
	for _, p := range parts[1:] {
		k, v, ok := strings.Cut(p, "=")
		if ok {
			params[strings.ToUpper(strings.TrimSpace(k))] = strings.Trim(strings.TrimSpace(v), `"`)
		}
	}
	return name, params, val
}

func resolveICSLoc(tzid string, tzOffsets map[string]int) (*time.Location, string) {
	tzid = strings.Trim(strings.TrimSpace(tzid), `"`)
	if tzid == "" {
		return time.UTC, "UTC"
	}
	if mapped, ok := windowsToIANA[tzid]; ok {
		if loc, err := time.LoadLocation(mapped); err == nil {
			return loc, mapped
		}
	}
	if loc, err := time.LoadLocation(tzid); err == nil {
		return loc, tzid
	}
	if sec, ok := tzOffsets[tzid]; ok {
		return time.FixedZone(tzid, sec), tzid
	}
	return time.UTC, "UTC"
}

func parseICSTZOffset(raw string) (int, bool) {
	if len(raw) < 5 {
		return 0, false
	}
	sign := 1
	if raw[0] == '-' {
		sign = -1
	} else if raw[0] != '+' {
		return 0, false
	}
	h, err1 := strconv.Atoi(raw[1:3])
	m, err2 := strconv.Atoi(raw[3:5])
	if err1 != nil || err2 != nil {
		return 0, false
	}
	return sign * (h*3600 + m*60), true
}

func parseICSPropTime(val, valueParam string, loc *time.Location) (time.Time, bool, bool) {
	val = strings.TrimSpace(val)
	if val == "" {
		return time.Time{}, false, false
	}
	if strings.EqualFold(valueParam, "DATE") || (len(val) == 8 && !strings.Contains(val, "T")) {
		if t, err := time.ParseInLocation("20060102", val, loc); err == nil {
			return t.UTC(), true, true
		}
	}
	if t, ok := parseICSDateTime(val, loc); ok {
		return t, false, true
	}
	return time.Time{}, false, false
}

func parseICSDuration(raw string) (time.Duration, bool) {
	raw = strings.ToUpper(strings.TrimSpace(raw))
	if !strings.HasPrefix(raw, "P") && !strings.HasPrefix(raw, "+P") {
		return 0, false
	}
	raw = strings.TrimPrefix(strings.TrimPrefix(raw, "+"), "P")
	var total time.Duration
	num := ""
	inTime := false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c == 'T' {
			inTime = true
			continue
		}
		if c >= '0' && c <= '9' {
			num += string(c)
			continue
		}
		n, err := strconv.Atoi(num)
		num = ""
		if err != nil {
			return 0, false
		}
		switch c {
		case 'W':
			total += time.Duration(n) * 7 * 24 * time.Hour
		case 'D':
			total += time.Duration(n) * 24 * time.Hour
		case 'H':
			total += time.Duration(n) * time.Hour
		case 'M':
			if inTime {
				total += time.Duration(n) * time.Minute
			}
		case 'S':
			total += time.Duration(n) * time.Second
		}
	}
	return total, total > 0
}

func unescapeICSText(s string) string {
	r := strings.NewReplacer(`\\`, `\`, `\n`, "\n", `\N`, "\n", `\,`, ",", `\;`, ";")
	return r.Replace(strings.TrimSpace(s))
}

// --- ICS Feed HTTP Handlers & Sync Logic ---

func (s *Service) registerICSFeedRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/integrations/ics-feeds", s.requireHousehold(http.HandlerFunc(s.handleListICSFeeds)))
	mux.Handle("POST /api/integrations/ics-feeds", s.requireHousehold(http.HandlerFunc(s.handleCreateICSFeed)))
	mux.Handle("PATCH /api/integrations/ics-feeds/{id}", s.requireHousehold(http.HandlerFunc(s.handleUpdateICSFeed)))
	mux.Handle("DELETE /api/integrations/ics-feeds/{id}", s.requireHousehold(http.HandlerFunc(s.handleDeleteICSFeed)))
	mux.Handle("POST /api/integrations/ics-feeds/{id}/sync", s.requireHousehold(http.HandlerFunc(s.handleSyncICSFeed)))
}

func (s *Service) handleListICSFeeds(w http.ResponseWriter, r *http.Request) {
	feeds, err := s.store.ListICSFeeds(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "list_ics_feeds_failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"feeds": feeds})
}

func (s *Service) handleCreateICSFeed(w http.ResponseWriter, r *http.Request) {
	prof, _ := profileFromContext(r.Context())
	_, acting := realAdminFromContext(r.Context())
	var req struct {
		Name             string `json:"name"`
		Label            string `json:"label"`
		URL              string `json:"url"`
		OwnerProfileID   string `json:"owner_profile_id"`
		TargetCalendarID string `json:"target_calendar_id"`
		PrivacyMode      string `json:"privacy_mode"`
		PushToGoogle     *bool  `json:"push_to_google"`
		MirrorToGoogle   *bool  `json:"mirror_to_google"`
		BlocksBooking    *bool  `json:"blocks_booking"`
		Enabled          *bool  `json:"enabled"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json"})
		return
	}
	name := strings.TrimSpace(req.Name)
	rawURL := strings.TrimSpace(req.URL)
	if name == "" || !isValidICSURL(rawURL) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "name and valid http(s) url are required"})
		return
	}
	privacyMode := strings.TrimSpace(req.PrivacyMode)
	if privacyMode == "" {
		privacyMode = PrivacyModeBusyOnly
	}
	if privacyMode != PrivacyModeBusyOnly && privacyMode != PrivacyModeFullTitle {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "privacy_mode must be busy_only or full_title"})
		return
	}
	label := strings.TrimSpace(req.Label)
	if label == "" {
		label = "Busy — Work"
	}
	encURL, err := s.box.Encrypt(rawURL)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "encrypt_url_failed"})
		return
	}
	ownerProfID := strings.TrimSpace(req.OwnerProfileID)
	targetCalID := strings.TrimSpace(req.TargetCalendarID)
	if acting && ownerProfID == "" && targetCalID == "" {
		ownerProfID = prof.UserID
		if cal, cerr := s.ensureCollaboratorCalendar(r.Context(), prof); cerr == nil && cal != nil {
			targetCalID = cal.ID
		}
	}
	if ownerProfID != "" && targetCalID == "" {
		if targetProf, perr := s.store.GetProfileByUserID(r.Context(), ownerProfID); perr == nil && targetProf != nil {
			if cal, cerr := s.ensureCollaboratorCalendar(r.Context(), targetProf); cerr == nil && cal != nil {
				targetCalID = cal.ID
			}
		}
	}
	if targetCalID == "" {
		targetCalID = MainCalendarID
	}

	mirrorToGoogle := true
	if req.MirrorToGoogle != nil {
		mirrorToGoogle = *req.MirrorToGoogle
	} else if req.PushToGoogle != nil {
		mirrorToGoogle = *req.PushToGoogle
	}
	blocksBooking := true
	if req.BlocksBooking != nil {
		blocksBooking = *req.BlocksBooking
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	created, err := s.store.CreateICSFeed(r.Context(), &ICSFeed{
		Name:             name,
		Label:            label,
		EncryptedURL:     encURL,
		OwnerProfileID:   ownerProfID,
		TargetCalendarID: targetCalID,
		SyncMode:         SyncModeOneWayImport,
		PrivacyMode:      privacyMode,
		PushToGoogle:     mirrorToGoogle,
		MirrorToGoogle:   mirrorToGoogle,
		BlocksBooking:    blocksBooking,
		Enabled:          enabled,
		CreatedBy:        prof.UserID,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "create_ics_feed_failed"})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"feed": created})
}

func (s *Service) handleUpdateICSFeed(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	existing, err := s.store.GetICSFeed(r.Context(), id)
	if errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "ics_feed_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "get_ics_feed_failed"})
		return
	}
	var req struct {
		Name             *string `json:"name"`
		Label            *string `json:"label"`
		URL              *string `json:"url"`
		OwnerProfileID   *string `json:"owner_profile_id"`
		TargetCalendarID *string `json:"target_calendar_id"`
		PrivacyMode      *string `json:"privacy_mode"`
		PushToGoogle     *bool   `json:"push_to_google"`
		MirrorToGoogle   *bool   `json:"mirror_to_google"`
		BlocksBooking    *bool   `json:"blocks_booking"`
		Enabled          *bool   `json:"enabled"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json"})
		return
	}
	if req.Name != nil && strings.TrimSpace(*req.Name) != "" {
		existing.Name = strings.TrimSpace(*req.Name)
	}
	if req.Label != nil && strings.TrimSpace(*req.Label) != "" {
		existing.Label = strings.TrimSpace(*req.Label)
	}
	if req.OwnerProfileID != nil {
		existing.OwnerProfileID = strings.TrimSpace(*req.OwnerProfileID)
	}
	if req.TargetCalendarID != nil && strings.TrimSpace(*req.TargetCalendarID) != "" {
		existing.TargetCalendarID = strings.TrimSpace(*req.TargetCalendarID)
	}
	if req.PrivacyMode != nil {
		pm := strings.TrimSpace(*req.PrivacyMode)
		if pm != PrivacyModeBusyOnly && pm != PrivacyModeFullTitle {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_privacy_mode"})
			return
		}
		existing.PrivacyMode = pm
	}
	if req.URL != nil && strings.TrimSpace(*req.URL) != "" {
		if !isValidICSURL(*req.URL) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_url"})
			return
		}
		enc, err := s.box.Encrypt(strings.TrimSpace(*req.URL))
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "encrypt_url_failed"})
			return
		}
		existing.EncryptedURL = enc
		existing.LastETag = ""
	}
	if req.MirrorToGoogle != nil {
		existing.MirrorToGoogle = *req.MirrorToGoogle
		existing.PushToGoogle = *req.MirrorToGoogle
	} else if req.PushToGoogle != nil {
		existing.PushToGoogle = *req.PushToGoogle
		existing.MirrorToGoogle = *req.PushToGoogle
	}
	if req.BlocksBooking != nil {
		existing.BlocksBooking = *req.BlocksBooking
	}
	if req.Enabled != nil {
		existing.Enabled = *req.Enabled
	}
	updated, err := s.store.UpdateICSFeed(r.Context(), existing)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "update_ics_feed_failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"feed": updated})
}

func (s *Service) handleDeleteICSFeed(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	oldEvents, _ := s.store.ListEvents(r.Context(), EventFilter{ICSFeedID: id, IncludeCancelled: true})
	for i := range oldEvents {
		if s.deleteEventHook != nil && oldEvents[i].ExternalID != "" && oldEvents[i].ExternalCalendarID != "" {
			_ = s.deleteEventHook(r.Context(), &oldEvents[i])
		}
		if s.deleteMirrorHook != nil && oldEvents[i].GoogleMirrorEventID != "" {
			_ = s.deleteMirrorHook(r.Context(), &oldEvents[i])
		}
	}
	_ = s.store.DeleteEventsByICSFeed(r.Context(), id)
	if err := s.store.DeleteICSFeed(r.Context(), id); errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "ics_feed_not_found"})
		return
	} else if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "delete_ics_feed_failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Service) handleSyncICSFeed(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	count, err := s.SyncICSFeed(r.Context(), id)
	if errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "ics_feed_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mirrored_events": count})
}

// SyncAllICSFeeds syncs every enabled ICS feed.
func (s *Service) SyncAllICSFeeds(ctx context.Context) (int, error) {
	feeds, err := s.store.ListICSFeeds(ctx)
	if err != nil {
		return 0, err
	}
	total := 0
	var firstErr error
	for _, f := range feeds {
		if !f.Enabled {
			continue
		}
		n, err := s.SyncICSFeed(ctx, f.ID)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		total += n
	}
	return total, firstErr
}

// SyncICSFeed fetches, parses, and mirrors a single ICS feed into calendar.events
// (and optionally pushes busy-only blocks to the shared Google Calendar).
func (s *Service) SyncICSFeed(ctx context.Context, feedID string) (int, error) {
	feed, err := s.store.GetICSFeed(ctx, feedID)
	if err != nil {
		return 0, err
	}
	feedURL, err := s.box.Decrypt(feed.EncryptedURL)
	if err != nil {
		return 0, fmt.Errorf("decrypt ics url: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, feedURL, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", "Calendar-ICS-Sync/1.0")
	resp, err := s.httpClient.Do(req)
	now := s.nowFn()
	if err != nil {
		feed.LastError = err.Error()
		_, _ = s.store.UpdateICSFeed(ctx, feed)
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		feed.LastError = fmt.Sprintf("HTTP %d", resp.StatusCode)
		_, _ = s.store.UpdateICSFeed(ctx, feed)
		return 0, fmt.Errorf("ics fetch returned HTTP %d", resp.StatusCode)
	}
	rawBytes, err := io.ReadAll(io.LimitReader(resp.Body, 5<<20))
	if err != nil {
		return 0, err
	}

	windowStart := now.AddDate(0, 0, -7).Truncate(24 * time.Hour)
	windowEnd := now.AddDate(0, 0, 90).Truncate(24 * time.Hour)
	parsed := ParseICS(string(rawBytes), windowStart, windowEnd)

	// Remove previous mirrored blocks for this feed (and clean up stale Google Calendar & sub-calendar copies).
	prev, _ := s.store.ListEvents(ctx, EventFilter{ICSFeedID: feed.ID, IncludeCancelled: true})
	for i := range prev {
		if s.deleteEventHook != nil && prev[i].ExternalID != "" && prev[i].ExternalCalendarID != "" {
			_ = s.deleteEventHook(ctx, &prev[i])
		}
		if s.deleteMirrorHook != nil && prev[i].GoogleMirrorEventID != "" {
			_ = s.deleteMirrorHook(ctx, &prev[i])
		}
	}
	if err := s.store.DeleteEventsByICSFeed(ctx, feed.ID); err != nil {
		return 0, err
	}

	targetCalID := strings.TrimSpace(feed.TargetCalendarID)
	if targetCalID == "" {
		targetCalID = MainCalendarID
	}
	var targetCal *Calendar
	if targetCalID != MainCalendarID {
		targetCal, _ = s.store.GetCalendar(ctx, targetCalID)
	}
	ownerUID := feed.OwnerProfileID
	if ownerUID == "" && targetCal != nil {
		ownerUID = targetCal.OwnerUserID
	}

	creatorName := "ICS Feed (" + feed.Name + ")"
	creatorEmail := ""
	if feed.CreatedBy != "" {
		if p, perr := s.store.GetProfileByUserID(ctx, feed.CreatedBy); perr == nil && p != nil {
			creatorName = profileDisplayName(p)
			creatorEmail = p.Email
		}
	}

	mirrored := 0
	for _, ev := range parsed {
		title := feed.Label
		desc := ""
		loc := ""
		vis := VisibilityBusyOnly
		shareVis := ShareVisibilityAvailabilityOnly
		if feed.PrivacyMode == PrivacyModeFullTitle {
			if strings.TrimSpace(ev.Title) != "" {
				title = ev.Title
			}
			desc = ev.Description
			loc = ev.Location
			vis = VisibilityHousehold
			shareVis = ShareVisibilityInherit
		}
		created, err := s.store.CreateEvent(ctx, &Event{
			CalendarID:      targetCalID,
			Title:           title,
			Description:     desc,
			Location:        loc,
			StartAt:         ev.StartAt.UTC(),
			EndAt:           ev.EndAt.UTC(),
			AllDay:          ev.AllDay,
			Timezone:        ev.Timezone,
			Source:          SourceM365Busy,
			Visibility:      vis,
			ShareVisibility: shareVis,
			ICSFeedID:       feed.ID,
			OwnerUserID:     ownerUID,
			CreatedBy:       feed.CreatedBy,
			CreatedByUserID: feed.CreatedBy,
			CreatedByName:   creatorName,
			CreatedByEmail:  creatorEmail,
			Status:          EventStatusConfirmed,
			Metadata: map[string]any{
				"ics_feed_name": feed.Name,
				"ics_uid":       ev.ExternalID,
				"privacy_mode":  feed.PrivacyMode,
			},
		})
		if err != nil {
			continue
		}
		shouldMirror := feed.MirrorToGoogle || feed.PushToGoogle
		if shouldMirror {
			if targetCalID != MainCalendarID && targetCal != nil && targetCal.MirrorToGoogle && s.pushMirrorHook != nil {
				// Mirror strictly into THAT user's dedicated secondary Google sub-calendar!
				mirrorCal := *targetCal
				mirrorCal.PrivacyMode = feed.PrivacyMode
				_ = s.pushMirrorHook(ctx, created, &mirrorCal)
			} else if targetCalID == MainCalendarID && s.pushEventHook != nil {
				pushCopy := *created
				if feed.PrivacyMode == PrivacyModeBusyOnly {
					pushCopy.Title = feed.Label
					pushCopy.Description = ""
					pushCopy.Location = ""
				}
				_ = s.pushEventHook(ctx, &pushCopy)
			}
		}
		mirrored++
	}

	feed.LastFetchedAt = &now
	feed.LastETag = resp.Header.Get("ETag")
	feed.LastError = ""
	_, _ = s.store.UpdateICSFeed(ctx, feed)
	s.broadcastEvent("calendar.ics.synced", feed.ID)
	return mirrored, nil
}

func isValidICSURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	return scheme == "https" || scheme == "http"
}

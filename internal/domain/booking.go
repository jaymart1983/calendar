package domain

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"regexp"
	"strings"
	"time"

	"github.com/jaymart1983/homelab-ops/platform/pkg/comms"
	"github.com/jaymart1983/homelab-ops/platform/pkg/security"
)

var bookingSlugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,48}$`)

func (s *Service) registerBookingRoutes(mux *http.ServeMux) {
	// Household management endpoints (strictly blocked for contributors).
	mux.Handle("GET /api/calendar/booking-links", s.requireHousehold(http.HandlerFunc(s.handleListBookingLinks)))
	mux.Handle("POST /api/calendar/booking-links", s.requireHousehold(http.HandlerFunc(s.handleCreateBookingLink)))
	mux.Handle("PATCH /api/calendar/booking-links/{id}", s.requireHousehold(http.HandlerFunc(s.handleUpdateBookingLink)))
	mux.Handle("DELETE /api/calendar/booking-links/{id}", s.requireHousehold(http.HandlerFunc(s.handleDeleteBookingLink)))
	mux.Handle("GET /api/calendar/bookings", s.requireHousehold(http.HandlerFunc(s.handleListBookings)))

	// Unauthenticated public booking endpoints (Turnstile + IP rate-limited, zero private data leakage).
	mux.HandleFunc("GET /api/public/book/{slug}", s.handlePublicBookingLink)
	mux.HandleFunc("GET /api/public/book/{slug}/slots", s.handlePublicBookingSlots)
	mux.HandleFunc("POST /api/public/book/{slug}", s.handlePublicCreateBooking)
	mux.HandleFunc("GET /api/public/bookings/{id}/invite.ics", s.handlePublicBookingICS)
}

func (s *Service) handleListBookingLinks(w http.ResponseWriter, r *http.Request) {
	links, err := s.store.ListBookingLinks(r.Context(), false)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "list_booking_links_failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"booking_links": links})
}

func (s *Service) handleCreateBookingLink(w http.ResponseWriter, r *http.Request) {
	prof, _ := profileFromContext(r.Context())
	var req struct {
		Slug             string               `json:"slug"`
		Title            string               `json:"title"`
		Description      string               `json:"description"`
		DurationMinutes  int                  `json:"duration_minutes"`
		BufferMinutes    int                  `json:"buffer_minutes"`
		HorizonDays      int                  `json:"horizon_days"`
		Timezone         string               `json:"timezone"`
		Availability     map[string]DayWindow `json:"availability"`
		RequiresApproval bool                 `json:"requires_approval"`
		Active           *bool                `json:"active"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json"})
		return
	}
	slug := strings.ToLower(strings.TrimSpace(req.Slug))
	title := strings.TrimSpace(req.Title)
	if !bookingSlugRe.MatchString(slug) || title == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "valid slug (lowercase alphanumeric/hyphens) and title are required"})
		return
	}
	if req.DurationMinutes == 0 {
		req.DurationMinutes = 30
	}
	switch req.DurationMinutes {
	case 15, 30, 45, 60, 90:
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "duration_minutes must be 15, 30, 45, 60, or 90"})
		return
	}
	if req.BufferMinutes < 0 || req.BufferMinutes > 120 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "buffer_minutes must be 0..120"})
		return
	}
	if req.HorizonDays <= 0 {
		req.HorizonDays = 14
	}
	if req.HorizonDays > 90 {
		req.HorizonDays = 90
	}
	tz := strings.TrimSpace(req.Timezone)
	if tz == "" {
		tz = prof.Timezone
	}
	if tz == "" {
		tz = "America/Chicago"
	}
	avail := req.Availability
	if len(avail) == 0 {
		avail = DefaultAvailability()
	}
	active := true
	if req.Active != nil {
		active = *req.Active
	}
	created, err := s.store.CreateBookingLink(r.Context(), &BookingLink{
		Slug:             slug,
		Title:            title,
		Description:      strings.TrimSpace(req.Description),
		OwnerUserID:      prof.UserID,
		DurationMinutes:  req.DurationMinutes,
		BufferMinutes:    req.BufferMinutes,
		HorizonDays:      req.HorizonDays,
		Timezone:         tz,
		Availability:     avail,
		RequiresApproval: req.RequiresApproval,
		Active:           active,
	})
	if errors.Is(err, ErrConflict) {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "slug_already_exists"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "create_booking_link_failed"})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"booking_link": created})
}

func (s *Service) handleUpdateBookingLink(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	existing, err := s.store.GetBookingLink(r.Context(), id)
	if errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "booking_link_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "get_booking_link_failed"})
		return
	}
	var req struct {
		Title            *string              `json:"title"`
		Description      *string              `json:"description"`
		DurationMinutes  *int                 `json:"duration_minutes"`
		BufferMinutes    *int                 `json:"buffer_minutes"`
		HorizonDays      *int                 `json:"horizon_days"`
		Timezone         *string              `json:"timezone"`
		Availability     map[string]DayWindow `json:"availability"`
		RequiresApproval *bool                `json:"requires_approval"`
		Active           *bool                `json:"active"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json"})
		return
	}
	if req.Title != nil && strings.TrimSpace(*req.Title) != "" {
		existing.Title = strings.TrimSpace(*req.Title)
	}
	if req.Description != nil {
		existing.Description = strings.TrimSpace(*req.Description)
	}
	if req.DurationMinutes != nil {
		switch *req.DurationMinutes {
		case 15, 30, 45, 60, 90:
			existing.DurationMinutes = *req.DurationMinutes
		default:
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_duration"})
			return
		}
	}
	if req.BufferMinutes != nil && *req.BufferMinutes >= 0 && *req.BufferMinutes <= 120 {
		existing.BufferMinutes = *req.BufferMinutes
	}
	if req.HorizonDays != nil && *req.HorizonDays >= 1 && *req.HorizonDays <= 90 {
		existing.HorizonDays = *req.HorizonDays
	}
	if req.Timezone != nil && strings.TrimSpace(*req.Timezone) != "" {
		existing.Timezone = strings.TrimSpace(*req.Timezone)
	}
	if len(req.Availability) > 0 {
		existing.Availability = req.Availability
	}
	if req.RequiresApproval != nil {
		existing.RequiresApproval = *req.RequiresApproval
	}
	if req.Active != nil {
		existing.Active = *req.Active
	}
	updated, err := s.store.UpdateBookingLink(r.Context(), existing)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "update_booking_link_failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"booking_link": updated})
}

func (s *Service) handleDeleteBookingLink(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if err := s.store.DeleteBookingLink(r.Context(), id); errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "booking_link_not_found"})
		return
	} else if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "delete_booking_link_failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Service) handleListBookings(w http.ResponseWriter, r *http.Request) {
	linkID := strings.TrimSpace(r.URL.Query().Get("booking_link_id"))
	items, err := s.store.ListBookings(r.Context(), linkID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "list_bookings_failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"bookings": items})
}

func (s *Service) handlePublicBookingLink(w http.ResponseWriter, r *http.Request) {
	slug := strings.ToLower(strings.TrimSpace(r.PathValue("slug")))
	link, err := s.store.GetBookingLinkBySlug(r.Context(), slug)
	if errors.Is(err, ErrNotFound) || (link != nil && !link.Active) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "booking_link_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "load_booking_link_failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"booking_link": map[string]any{
			"slug":              link.Slug,
			"title":             link.Title,
			"description":       link.Description,
			"duration_minutes":  link.DurationMinutes,
			"horizon_days":      link.HorizonDays,
			"timezone":          link.Timezone,
			"requires_approval": link.RequiresApproval,
		},
		"turnstile_enabled":  s.cfg.TurnstileEnabled(),
		"turnstile_site_key": s.cfg.TurnstileSiteKey,
	})
}

func (s *Service) handlePublicBookingSlots(w http.ResponseWriter, r *http.Request) {
	slug := strings.ToLower(strings.TrimSpace(r.PathValue("slug")))
	link, err := s.store.GetBookingLinkBySlug(r.Context(), slug)
	if errors.Is(err, ErrNotFound) || (link != nil && !link.Active) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "booking_link_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "load_booking_link_failed"})
		return
	}

	now := s.nowFn()
	rangeStart := now
	rangeEnd := now.AddDate(0, 0, link.HorizonDays)
	if raw := strings.TrimSpace(r.URL.Query().Get("start")); raw != "" {
		if t, err := time.Parse(time.RFC3339, raw); err == nil && t.After(now) {
			rangeStart = t.UTC()
		}
	}
	if raw := strings.TrimSpace(r.URL.Query().Get("end")); raw != "" {
		if t, err := time.Parse(time.RFC3339, raw); err == nil && t.Before(rangeEnd) && t.After(rangeStart) {
			rangeEnd = t.UTC()
		}
	}

	// Merge Main Shared Calendar busy events ONLY (local + Google + M365 busy + existing bookings;
	// never expose event titles and never mix unrelated collaborator personal calendars).
	events, err := s.store.ListEvents(r.Context(), EventFilter{
		CalendarID:          MainCalendarID,
		IncludeApprovedMain: true,
		Start:               rangeStart.Add(-24 * time.Hour),
		End:                 rangeEnd.Add(24 * time.Hour),
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "compute_slots_failed"})
		return
	}
	slots := ComputeFreeSlots(events, rangeStart, rangeEnd, link.DurationMinutes, link.BufferMinutes, link.Timezone, link.Availability, now)
	writeJSON(w, http.StatusOK, map[string]any{
		"slots":            slots,
		"duration_minutes": link.DurationMinutes,
		"timezone":         link.Timezone,
	})
}

func (s *Service) handlePublicCreateBooking(w http.ResponseWriter, r *http.Request) {
	clientIP := security.ClientIP(r)
	if s.bookingLimiter != nil && !s.bookingLimiter.Allow(clientIP) {
		w.Header().Set("Retry-After", "60")
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "rate_limited"})
		return
	}

	slug := strings.ToLower(strings.TrimSpace(r.PathValue("slug")))
	link, err := s.store.GetBookingLinkBySlug(r.Context(), slug)
	if errors.Is(err, ErrNotFound) || (link != nil && !link.Active) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "booking_link_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "load_booking_link_failed"})
		return
	}

	var req struct {
		StartAt             string `json:"start_at"`
		GuestName           string `json:"guest_name"`
		GuestEmail          string `json:"guest_email"`
		GuestNotes          string `json:"guest_notes"`
		TurnstileToken      string `json:"turnstile_token"`
		CFTurnstileResponse string `json:"cf-turnstile-response"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json"})
		return
	}

	// Enforce Cloudflare Turnstile on unauthenticated public booking when configured.
	if s.cfg.TurnstileEnabled() {
		tok := strings.TrimSpace(req.TurnstileToken)
		if tok == "" {
			tok = strings.TrimSpace(req.CFTurnstileResponse)
		}
		if s.turnstile == nil || s.turnstile.Verify(r.Context(), tok, clientIP) != nil {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "turnstile_failed"})
			return
		}
	}

	guestName := strings.TrimSpace(req.GuestName)
	guestEmail := strings.ToLower(strings.TrimSpace(req.GuestEmail))
	if guestName == "" || len(guestName) > 120 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "guest_name is required"})
		return
	}
	if _, err := mail.ParseAddress(guestEmail); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "valid guest_email is required"})
		return
	}
	startAt, err := time.Parse(time.RFC3339, strings.TrimSpace(req.StartAt))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid start_at"})
		return
	}
	startAt = startAt.UTC()
	endAt := startAt.Add(time.Duration(link.DurationMinutes) * time.Minute)
	now := s.nowFn()
	if startAt.Before(now) || startAt.After(now.AddDate(0, 0, link.HorizonDays+1)) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "slot_out_of_range"})
		return
	}

	// Serialize slot check + creation to prevent double booking.
	s.bookingMu.Lock()
	defer s.bookingMu.Unlock()

	events, err := s.store.ListEvents(r.Context(), EventFilter{
		CalendarID:          MainCalendarID,
		IncludeApprovedMain: true,
		Start:               startAt.Add(-24 * time.Hour),
		End:                 endAt.Add(24 * time.Hour),
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "conflict_check_failed"})
		return
	}
	buf := time.Duration(link.BufferMinutes) * time.Minute
	if len(FindConflictsForInterval(events, startAt.Add(-buf), endAt.Add(buf))) > 0 {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "slot_no_longer_available"})
		return
	}

	status := EventStatusConfirmed
	bookingStatus := "confirmed"
	if link.RequiresApproval {
		status = EventStatusTentative
		bookingStatus = "pending"
	}

	evTitle := fmt.Sprintf("%s — %s", link.Title, guestName)
	evDesc := fmt.Sprintf("Booked by %s (%s)\n%s", guestName, guestEmail, strings.TrimSpace(req.GuestNotes))
	createdEv, err := s.store.CreateEvent(r.Context(), &Event{
		CalendarID:      MainCalendarID,
		Title:           evTitle,
		Description:     strings.TrimSpace(evDesc),
		StartAt:         startAt,
		EndAt:           endAt,
		Timezone:        link.Timezone,
		Source:          SourceBooking,
		Visibility:      VisibilityHousehold,
		ShareVisibility: ShareVisibilityInherit,
		OwnerUserID:     link.OwnerUserID,
		CreatedBy:       "guest:" + guestEmail,
		CreatedByUserID: "guest:" + guestEmail,
		CreatedByName:   guestName,
		CreatedByEmail:  guestEmail,
		Status:          status,
		Metadata: map[string]any{
			"booking_slug": link.Slug,
			"guest_name":   guestName,
			"guest_email":  guestEmail,
		},
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "create_booking_event_failed"})
		return
	}
	if s.pushEventHook != nil {
		if err := s.pushEventHook(r.Context(), createdEv); err != nil {
			s.logger.Warn("google push failed for booking", "event_id", createdEv.ID, "err", err)
		}
	}

	booking, err := s.store.CreateBooking(r.Context(), &Booking{
		BookingLinkID: link.ID,
		EventID:       createdEv.ID,
		GuestName:     guestName,
		GuestEmail:    guestEmail,
		GuestNotes:    strings.TrimSpace(req.GuestNotes),
		StartAt:       startAt,
		EndAt:         endAt,
		Status:        bookingStatus,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "create_booking_failed"})
		return
	}

	icsContent := buildBookingICS(booking, link)
	downloadToken := s.signBookingICSToken(booking.ID)
	icsDownloadURL := fmt.Sprintf("/api/public/bookings/%s/invite.ics?token=%s", booking.ID, downloadToken)

	// Send Telnyx / Comms confirmation email to guest.
	if s.commsSvc != nil {
		loc := loadLocationOrUTC(link.Timezone)
		emailBody := fmt.Sprintf(
			"Hi %s,\n\nYour booking \"%s\" is %s.\n\nWhen: %s – %s (%s)\nDownload calendar invite (.ics): %s%s\n",
			guestName,
			link.Title,
			bookingStatus,
			startAt.In(loc).Format("Mon, Jan 2, 2006 at 3:04 PM"),
			endAt.In(loc).Format("3:04 PM"),
			link.Timezone,
			s.cfg.PublicOrigin,
			icsDownloadURL,
		)
		if _, err := s.commsSvc.Send(r.Context(), comms.OutboundMessage{
			Channel: comms.ChannelEmail,
			To:      guestEmail,
			Subject: fmt.Sprintf("Booking %s: %s", bookingStatus, link.Title),
			Body:    emailBody,
		}); err != nil {
			s.logger.Warn("booking confirmation email failed", "booking_id", booking.ID, "err", err)
		}
	}

	s.broadcastEvent("calendar.booking.created", booking.ID)
	writeJSON(w, http.StatusCreated, map[string]any{
		"booking":          booking,
		"ics_download_url": icsDownloadURL,
		"ics_content":      icsContent,
	})
}

func (s *Service) handlePublicBookingICS(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	tok := strings.TrimSpace(r.URL.Query().Get("token"))
	if !s.verifyBookingICSToken(id, tok) {
		http.Error(w, "invalid or missing download token", http.StatusForbidden)
		return
	}
	booking, err := s.store.GetBooking(r.Context(), id)
	if errors.Is(err, ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "failed to load booking", http.StatusInternalServerError)
		return
	}
	link, _ := s.store.GetBookingLink(r.Context(), booking.BookingLinkID)
	ics := buildBookingICS(booking, link)
	w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="booking-%s.ics"`, booking.ID))
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(ics))
}

func (s *Service) signBookingICSToken(bookingID string) string {
	mac := hmac.New(sha256.New, s.cfg.SessionKey)
	mac.Write([]byte("booking-ics-v1:" + bookingID))
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *Service) verifyBookingICSToken(bookingID, got string) bool {
	if bookingID == "" || got == "" {
		return false
	}
	want := s.signBookingICSToken(bookingID)
	return hmac.Equal([]byte(want), []byte(got))
}

func buildBookingICS(b *Booking, link *BookingLink) string {
	title := "Scheduled Meeting"
	if link != nil && link.Title != "" {
		title = link.Title
	}
	escape := func(s string) string {
		r := strings.NewReplacer(`\`, `\\`, "\r\n", `\n`, "\n", `\n`, ",", `\,`, ";", `\;`)
		return r.Replace(strings.TrimSpace(s))
	}
	return strings.Join([]string{
		"BEGIN:VCALENDAR",
		"VERSION:2.0",
		"PRODID:-//Calendar//Booking//EN",
		"CALSCALE:GREGORIAN",
		"METHOD:PUBLISH",
		"BEGIN:VEVENT",
		"UID:" + b.ID + "@calendar",
		"DTSTAMP:" + b.CreatedAt.UTC().Format("20060102T150405Z"),
		"DTSTART:" + b.StartAt.UTC().Format("20060102T150405Z"),
		"DTEND:" + b.EndAt.UTC().Format("20060102T150405Z"),
		"SUMMARY:" + escape(title),
		"DESCRIPTION:" + escape(fmt.Sprintf("Booked by %s (%s). %s", b.GuestName, b.GuestEmail, b.GuestNotes)),
		"STATUS:CONFIRMED",
		"END:VEVENT",
		"END:VCALENDAR",
		"",
	}, "\r\n")
}

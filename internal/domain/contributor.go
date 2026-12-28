package domain

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"github.com/jaymart1983/homelab-ops/platform/pkg/auth"
	"github.com/jaymart1983/homelab-ops/platform/pkg/comms"
)

func (s *Service) registerContributorRoutes(mux *http.ServeMux) {
	// Household / Admin endpoints for managing contributors & sending shift requests.
	mux.Handle("POST /api/calendar/contributors/invite", s.requireAdmin(http.HandlerFunc(s.handleInviteContributor)))
	mux.Handle("GET /api/calendar/contributors", s.requireHousehold(http.HandlerFunc(s.handleListContributors)))
	mux.Handle("GET /api/calendar/contributors/availability", s.requireHousehold(http.HandlerFunc(s.handleHouseholdContributorAvailability)))
	mux.Handle("GET /api/calendar/shift-requests", s.requireHousehold(http.HandlerFunc(s.handleHouseholdListShifts)))
	mux.Handle("POST /api/calendar/shift-requests", s.requireHousehold(http.HandlerFunc(s.handleCreateShiftRequest)))
	mux.Handle("DELETE /api/calendar/shift-requests/{id}", s.requireHousehold(http.HandlerFunc(s.handleDeleteShiftRequest)))

	// STRICTLY SCOPED Contributor portal endpoints (own availability + assigned shifts ONLY).
	mux.Handle("GET /api/contributor/availability", s.requireProfile(http.HandlerFunc(s.handleContributorListAvailability)))
	mux.Handle("POST /api/contributor/availability", s.requireProfile(http.HandlerFunc(s.handleContributorCreateAvailability)))
	mux.Handle("PATCH /api/contributor/availability/{id}", s.requireProfile(http.HandlerFunc(s.handleContributorUpdateAvailability)))
	mux.Handle("DELETE /api/contributor/availability/{id}", s.requireProfile(http.HandlerFunc(s.handleContributorDeleteAvailability)))
	mux.Handle("POST /api/contributor/availability/parse-schedule", s.requireProfile(http.HandlerFunc(s.handleContributorParseSchedule)))
	mux.Handle("GET /api/contributor/shifts", s.requireProfile(http.HandlerFunc(s.handleContributorListShifts)))
	mux.Handle("POST /api/contributor/shifts/{id}/respond", s.requireProfile(http.HandlerFunc(s.handleContributorRespondShift)))
}

// handleInviteContributor lets a household admin invite a babysitter/contributor by email.
// Creates calendar.profiles with domain_role='contributor', pre-provisions auth.users,
// adds email to allowlist for invite-only Google OR Email+Password auth, and sends invite email.
func (s *Service) handleInviteContributor(w http.ResponseWriter, r *http.Request) {
	adminProf, _ := profileFromContext(r.Context())
	var req struct {
		Email       string `json:"email"`
		DisplayName string `json:"display_name"`
		Timezone    string `json:"timezone"`
		Color       string `json:"color"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json"})
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if _, err := mail.ParseAddress(email); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "valid email is required"})
		return
	}
	if s.cfg != nil && s.cfg.IsAdminEmail(email) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "cannot_downgrade_admin_email"})
		return
	}
	displayName := strings.TrimSpace(req.DisplayName)
	if displayName == "" {
		displayName = strings.Split(email, "@")[0]
	}
	tz := strings.TrimSpace(req.Timezone)
	if tz == "" {
		tz = adminProf.Timezone
	}
	color := strings.TrimSpace(req.Color)
	if color == "" {
		color = "#9333ea"
	}

	userID := ""
	if s.authStore != nil {
		u, err := s.authStore.GetUserByEmail(r.Context(), email)
		if err != nil {
			u, err = s.authStore.UpsertUser(r.Context(), &auth.User{
				Email:       email,
				DisplayName: displayName,
				Role:        "member",
				Active:      true,
				Profile:     auth.UserProfile{Timezone: tz},
			})
		}
		if err == nil && u != nil {
			userID = u.ID
		}
	}

	// Safely allowlist the invited email for invite-only Google OIDC & Email+Password signup.
	s.inviteMu.Lock()
	if s.cfg != nil {
		if s.cfg.AllowedEmails == nil {
			s.cfg.AllowedEmails = make(map[string]struct{})
		}
		s.cfg.AllowedEmails[email] = struct{}{}
	}
	s.inviteMu.Unlock()

	profile, err := s.store.UpsertProfile(r.Context(), &Profile{
		UserID:      userID,
		Email:       email,
		DisplayName: displayName,
		DomainRole:  RoleContributor,
		Timezone:    tz,
		Color:       color,
		InvitedBy:   adminProf.UserID,
		Active:      true,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "invite_contributor_failed"})
		return
	}

	if s.commsSvc != nil && s.cfg != nil {
		body := fmt.Sprintf(
			"Hi %s,\n\nYou have been invited to share your availability and view babysitting shift requests on Calendar.\n\nSign in with Google or register with Email + Password at:\n%s/contributor\n",
			displayName, s.cfg.PublicOrigin,
		)
		_, _ = s.commsSvc.Send(r.Context(), comms.OutboundMessage{
			Channel: comms.ChannelEmail,
			To:      email,
			Subject: "You're invited to Calendar — Contributor Schedule Portal",
			Body:    body,
		})
	}

	writeJSON(w, http.StatusCreated, map[string]any{"contributor": profile})
}

func (s *Service) handleListContributors(w http.ResponseWriter, r *http.Request) {
	profiles, err := s.store.ListProfiles(r.Context(), RoleContributor)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "list_contributors_failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"contributors": profiles})
}

func (s *Service) handleHouseholdContributorAvailability(w http.ResponseWriter, r *http.Request) {
	contribID := strings.TrimSpace(r.URL.Query().Get("contributor_user_id"))
	start, end := parseQueryRange(r, s.nowFn())
	blocks, err := s.store.ListContributorAvailability(r.Context(), contribID, start, end)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "list_availability_failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"availability": blocks})
}

func (s *Service) handleHouseholdListShifts(w http.ResponseWriter, r *http.Request) {
	contribID := strings.TrimSpace(r.URL.Query().Get("contributor_user_id"))
	shifts, err := s.store.ListShiftRequests(r.Context(), contribID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "list_shifts_failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"shifts": shifts})
}

func (s *Service) handleCreateShiftRequest(w http.ResponseWriter, r *http.Request) {
	prof, _ := profileFromContext(r.Context())
	var req struct {
		ContributorUserID string `json:"contributor_user_id"`
		Title             string `json:"title"`
		Notes             string `json:"notes"`
		Location          string `json:"location"`
		StartAt           string `json:"start_at"`
		EndAt             string `json:"end_at"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json"})
		return
	}
	contribProf, err := s.store.GetProfileByUserID(r.Context(), strings.TrimSpace(req.ContributorUserID))
	if err != nil || !contribProf.IsContributor() {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "valid contributor_user_id is required"})
		return
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = "Babysitting Shift"
	}
	startAt, err1 := time.Parse(time.RFC3339, strings.TrimSpace(req.StartAt))
	endAt, err2 := time.Parse(time.RFC3339, strings.TrimSpace(req.EndAt))
	if err1 != nil || err2 != nil || endAt.Before(startAt) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "valid start_at and end_at are required"})
		return
	}
	created, err := s.store.CreateShiftRequest(r.Context(), &ShiftRequest{
		ContributorUserID: contribProf.UserID,
		ContributorName:   contribProf.DisplayName,
		RequestedBy:       prof.UserID,
		Title:             title,
		Notes:             strings.TrimSpace(req.Notes),
		Location:          strings.TrimSpace(req.Location),
		StartAt:           startAt.UTC(),
		EndAt:             endAt.UTC(),
		Status:            ShiftStatusPending,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "create_shift_failed"})
		return
	}
	if s.commsSvc != nil && contribProf.Email != "" && s.cfg != nil {
		loc := loadLocationOrUTC(contribProf.Timezone)
		body := fmt.Sprintf(
			"Hi %s,\n\nYou have a new babysitting shift request: %s\nWhen: %s – %s (%s)\n\nAccept or decline here:\n%s/contributor\n",
			contribProf.DisplayName,
			created.Title,
			created.StartAt.In(loc).Format("Mon, Jan 2 at 3:04 PM"),
			created.EndAt.In(loc).Format("3:04 PM"),
			contribProf.Timezone,
			s.cfg.PublicOrigin,
		)
		_, _ = s.commsSvc.Send(r.Context(), comms.OutboundMessage{
			Channel: comms.ChannelEmail,
			To:      contribProf.Email,
			Subject: "New Shift Request: " + created.Title,
			Body:    body,
		})
	}
	writeJSON(w, http.StatusCreated, map[string]any{"shift": created})
}

func (s *Service) handleDeleteShiftRequest(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if err := s.store.DeleteShiftRequest(r.Context(), id); errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "shift_not_found"})
		return
	} else if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "delete_shift_failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// --- Contributor Self-Scoped Endpoints (STRICT caller-only access) ---

func (s *Service) handleContributorListAvailability(w http.ResponseWriter, r *http.Request) {
	prof, _ := profileFromContext(r.Context())
	var start, end time.Time
	if raw := strings.TrimSpace(r.URL.Query().Get("start")); raw != "" {
		if t, err := time.Parse(time.RFC3339, raw); err == nil {
			start = t.UTC()
		}
	}
	if raw := strings.TrimSpace(r.URL.Query().Get("end")); raw != "" {
		if t, err := time.Parse(time.RFC3339, raw); err == nil {
			end = t.UTC()
		}
	}
	blocks, err := s.store.ListContributorAvailability(r.Context(), prof.UserID, start, end)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "list_availability_failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"availability": blocks})
}

func (s *Service) handleContributorCreateAvailability(w http.ResponseWriter, r *http.Request) {
	prof, _ := profileFromContext(r.Context())
	var req struct {
		Title   string `json:"title"`
		Kind    string `json:"kind"`
		StartAt string `json:"start_at"`
		EndAt   string `json:"end_at"`
		RRule   string `json:"rrule"`
		Source  string `json:"source"`
		Notes   string `json:"notes"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json"})
		return
	}
	startAt, err1 := time.Parse(time.RFC3339, strings.TrimSpace(req.StartAt))
	endAt, err2 := time.Parse(time.RFC3339, strings.TrimSpace(req.EndAt))
	if err1 != nil || err2 != nil || endAt.Before(startAt) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "valid start_at and end_at are required"})
		return
	}
	kind := strings.TrimSpace(req.Kind)
	if kind == "" {
		kind = "available"
	}
	if kind != "available" && kind != "unavailable" && kind != "class" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "kind must be available, unavailable, or class"})
		return
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = strings.ToUpper(kind[:1]) + kind[1:]
	}
	src := strings.TrimSpace(req.Source)
	if src != "ai_screenshot" {
		src = "manual"
	}
	created, err := s.store.CreateContributorAvailability(r.Context(), &ContributorAvailability{
		ContributorUserID: prof.UserID,
		ContributorName:   prof.DisplayName,
		Title:             title,
		Kind:              kind,
		StartAt:           startAt.UTC(),
		EndAt:             endAt.UTC(),
		RRule:             strings.TrimSpace(req.RRule),
		Source:            src,
		Notes:             strings.TrimSpace(req.Notes),
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "create_availability_failed"})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"block": created})
}

func (s *Service) handleContributorUpdateAvailability(w http.ResponseWriter, r *http.Request) {
	prof, _ := profileFromContext(r.Context())
	id := strings.TrimSpace(r.PathValue("id"))
	existing, err := s.store.GetContributorAvailability(r.Context(), id)
	if errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "availability_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "get_availability_failed"})
		return
	}
	// STRICT scoping: contributors may ONLY edit their own availability blocks.
	if existing.ContributorUserID != prof.UserID {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "forbidden"})
		return
	}
	var req struct {
		Title   *string `json:"title"`
		Kind    *string `json:"kind"`
		StartAt *string `json:"start_at"`
		EndAt   *string `json:"end_at"`
		RRule   *string `json:"rrule"`
		Notes   *string `json:"notes"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json"})
		return
	}
	if req.Title != nil && strings.TrimSpace(*req.Title) != "" {
		existing.Title = strings.TrimSpace(*req.Title)
	}
	if req.Kind != nil && (*req.Kind == "available" || *req.Kind == "unavailable" || *req.Kind == "class") {
		existing.Kind = *req.Kind
	}
	if req.StartAt != nil {
		if t, err := time.Parse(time.RFC3339, strings.TrimSpace(*req.StartAt)); err == nil {
			existing.StartAt = t.UTC()
		}
	}
	if req.EndAt != nil {
		if t, err := time.Parse(time.RFC3339, strings.TrimSpace(*req.EndAt)); err == nil {
			existing.EndAt = t.UTC()
		}
	}
	if req.RRule != nil {
		existing.RRule = strings.TrimSpace(*req.RRule)
	}
	if req.Notes != nil {
		existing.Notes = strings.TrimSpace(*req.Notes)
	}
	updated, err := s.store.UpdateContributorAvailability(r.Context(), existing)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "update_availability_failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"block": updated})
}

func (s *Service) handleContributorDeleteAvailability(w http.ResponseWriter, r *http.Request) {
	prof, _ := profileFromContext(r.Context())
	id := strings.TrimSpace(r.PathValue("id"))
	existing, err := s.store.GetContributorAvailability(r.Context(), id)
	if errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "availability_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "get_availability_failed"})
		return
	}
	if existing.ContributorUserID != prof.UserID {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "forbidden"})
		return
	}
	if err := s.store.DeleteContributorAvailability(r.Context(), id); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "delete_availability_failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Service) handleContributorListShifts(w http.ResponseWriter, r *http.Request) {
	prof, _ := profileFromContext(r.Context())
	// STRICT scoping: returns ONLY shifts explicitly assigned to caller.
	shifts, err := s.store.ListShiftRequests(r.Context(), prof.UserID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "list_shifts_failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"shifts": shifts})
}

func (s *Service) handleContributorRespondShift(w http.ResponseWriter, r *http.Request) {
	prof, _ := profileFromContext(r.Context())
	id := strings.TrimSpace(r.PathValue("id"))
	shift, err := s.store.GetShiftRequest(r.Context(), id)
	if errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "shift_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "get_shift_failed"})
		return
	}
	// STRICT scoping: contributors may ONLY respond to shifts explicitly assigned to them.
	if shift.ContributorUserID != prof.UserID {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "forbidden"})
		return
	}

	var req struct {
		Action string `json:"action"` // accept | decline
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json"})
		return
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action != "accept" && action != "decline" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "action must be accept or decline"})
		return
	}

	now := s.nowFn()
	shift.RespondedAt = &now
	if action == "accept" {
		shift.Status = ShiftStatusAccepted
		if shift.EventID == "" {
			ev, err := s.store.CreateEvent(r.Context(), &Event{
				Title:       fmt.Sprintf("%s (%s)", shift.Title, prof.DisplayName),
				Description: shift.Notes,
				Location:    shift.Location,
				StartAt:     shift.StartAt,
				EndAt:       shift.EndAt,
				Timezone:    prof.Timezone,
				Source:      SourceBabysitter,
				Visibility:  VisibilityHousehold,
				OwnerUserID: shift.RequestedBy,
				CreatedBy:   prof.UserID,
				Status:      EventStatusConfirmed,
				Metadata: map[string]any{
					"shift_request_id":    shift.ID,
					"contributor_user_id": prof.UserID,
				},
			})
			if err == nil && ev != nil {
				shift.EventID = ev.ID
				if s.pushEventHook != nil {
					_ = s.pushEventHook(r.Context(), ev)
				}
			}
		}
	} else {
		shift.Status = ShiftStatusDeclined
		if shift.EventID != "" {
			if ev, err := s.store.GetEvent(r.Context(), shift.EventID); err == nil {
				_ = s.store.DeleteEvent(r.Context(), ev.ID)
				if s.deleteEventHook != nil && ev.ExternalID != "" {
					_ = s.deleteEventHook(r.Context(), ev)
				}
			}
			shift.EventID = ""
		}
	}

	updated, err := s.store.UpdateShiftRequest(r.Context(), shift)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "update_shift_failed"})
		return
	}
	s.broadcastEvent("calendar.shift.responded", updated.ID)
	writeJSON(w, http.StatusOK, map[string]any{"shift": updated})
}

func (s *Service) handleContributorParseSchedule(w http.ResponseWriter, r *http.Request) {
	prof, _ := profileFromContext(r.Context())
	imgBytes, mimeType, err := readUploadedImage(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	candidates, err := s.parseScheduleImageWithGemini(r.Context(), imgBytes, mimeType, prof.Timezone, true)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"blocks":   candidates,
		"timezone": prof.Timezone,
	})
}

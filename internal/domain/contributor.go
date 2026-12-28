package domain

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"strings"

	"github.com/jaymart1983/homelab-ops/platform/pkg/auth"
	"github.com/jaymart1983/homelab-ops/platform/pkg/comms"
)

func (s *Service) registerContributorRoutes(mux *http.ServeMux) {
	// Household / Admin endpoints for managing Collaborators & their Shared Calendar permissions.
	mux.Handle("POST /api/calendar/collaborators/invite", s.requireAdmin(http.HandlerFunc(s.handleInviteCollaborator)))
	mux.Handle("GET /api/calendar/collaborators", s.requireHousehold(http.HandlerFunc(s.handleListCollaborators)))
	mux.Handle("PATCH /api/calendar/collaborators/{user_id}", s.requireHousehold(http.HandlerFunc(s.handleUpdateCollaborator)))

	// Compatibility aliases for earlier contributor management endpoints (shift-request routes removed).
	mux.Handle("POST /api/calendar/contributors/invite", s.requireAdmin(http.HandlerFunc(s.handleInviteCollaborator)))
	mux.Handle("GET /api/calendar/contributors", s.requireHousehold(http.HandlerFunc(s.handleListCollaborators)))
}

// handleInviteCollaborator invites a collaborator by email, assigns domain_role='contributor'
// with default main_calendar_access='availability_only', provisions their dedicated separate
// personal calendar, allowlists them for Google or Email+Password sign-in, and sends an invite email.
func (s *Service) handleInviteCollaborator(w http.ResponseWriter, r *http.Request) {
	adminProf, _ := profileFromContext(r.Context())
	var req struct {
		Email              string `json:"email"`
		DisplayName        string `json:"display_name"`
		Timezone           string `json:"timezone"`
		Color              string `json:"color"`
		MainCalendarAccess string `json:"main_calendar_access"`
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
	access := strings.TrimSpace(req.MainCalendarAccess)
	if access == "" {
		access = AccessAvailabilityOnly // Safe default: Free/Busy only
	}
	if !IsValidMainCalendarAccess(access) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "main_calendar_access must be none, availability_only, titles_only, or full_details"})
		return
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

	s.inviteMu.Lock()
	if s.cfg != nil {
		if s.cfg.AllowedEmails == nil {
			s.cfg.AllowedEmails = make(map[string]struct{})
		}
		s.cfg.AllowedEmails[email] = struct{}{}
	}
	s.inviteMu.Unlock()

	profile, err := s.store.UpsertProfile(r.Context(), &Profile{
		UserID:             userID,
		Email:              email,
		DisplayName:        displayName,
		DomainRole:         RoleContributor,
		MainCalendarAccess: access,
		Timezone:           tz,
		Color:              color,
		InvitedBy:          adminProf.UserID,
		Active:             true,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "invite_collaborator_failed"})
		return
	}

	cal, _ := s.ensureCollaboratorCalendar(r.Context(), profile)

	if s.commsSvc != nil && s.cfg != nil {
		body := fmt.Sprintf(
			"Hi %s,\n\nYou have been invited as a collaborator on Calendar with your own separate calendar.\n\nSign in with Google or register with Email + Password at:\n%s/\n",
			displayName, s.cfg.PublicOrigin,
		)
		_, _ = s.commsSvc.Send(r.Context(), comms.OutboundMessage{
			Channel: comms.ChannelEmail,
			To:      email,
			Subject: "You're invited to Calendar — Shared Collaborator Calendar",
			Body:    body,
		})
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"collaborator": profile,
		"contributor":  profile,
		"calendar":     cal,
	})
}

func (s *Service) handleListCollaborators(w http.ResponseWriter, r *http.Request) {
	profiles, err := s.store.ListProfiles(r.Context(), RoleContributor)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "list_collaborators_failed"})
		return
	}
	for i := range profiles {
		if !IsValidMainCalendarAccess(profiles[i].MainCalendarAccess) {
			profiles[i].MainCalendarAccess = AccessAvailabilityOnly
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"collaborators": profiles,
		"contributors":  profiles,
	})
}

func (s *Service) handleUpdateCollaborator(w http.ResponseWriter, r *http.Request) {
	userID := strings.TrimSpace(r.PathValue("user_id"))
	prof, err := s.store.GetProfileByUserID(r.Context(), userID)
	if errors.Is(err, ErrNotFound) || (prof != nil && !prof.IsContributor()) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "collaborator_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "get_collaborator_failed"})
		return
	}

	var req struct {
		MainCalendarAccess *string `json:"main_calendar_access"`
		Color              *string `json:"color"`
		DisplayName        *string `json:"display_name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json"})
		return
	}
	if req.MainCalendarAccess != nil {
		lvl := strings.TrimSpace(*req.MainCalendarAccess)
		if !IsValidMainCalendarAccess(lvl) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid main_calendar_access"})
			return
		}
		prof.MainCalendarAccess = lvl
	}
	if req.Color != nil && strings.TrimSpace(*req.Color) != "" {
		prof.Color = strings.TrimSpace(*req.Color)
	}
	if req.DisplayName != nil && strings.TrimSpace(*req.DisplayName) != "" {
		prof.DisplayName = strings.TrimSpace(*req.DisplayName)
	}
	updated, err := s.store.UpsertProfile(r.Context(), prof)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "update_collaborator_failed"})
		return
	}
	// Keep collaborator's personal calendar name & color in sync.
	if cal, err := s.ensureCollaboratorCalendar(r.Context(), updated); err == nil && cal != nil {
		cal.Color = updated.Color
		if updated.DisplayName != "" {
			cal.Name = updated.DisplayName + "'s Calendar"
		}
		_, _ = s.store.UpsertCalendar(r.Context(), cal)
	}
	writeJSON(w, http.StatusOK, map[string]any{"collaborator": updated})
}

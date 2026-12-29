package domain

import (
	"context"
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
	// Household / Admin endpoints for Managed Users, Collaborators & Shared Calendar permissions.
	mux.Handle("POST /api/calendar/collaborators", s.requireAdmin(http.HandlerFunc(s.handleInviteCollaborator)))
	mux.Handle("POST /api/calendar/collaborators/invite", s.requireAdmin(http.HandlerFunc(s.handleInviteCollaborator)))
	mux.Handle("GET /api/calendar/collaborators", s.requireHousehold(http.HandlerFunc(s.handleListCollaborators)))
	mux.Handle("PATCH /api/calendar/collaborators/{user_id}", s.requireHousehold(http.HandlerFunc(s.handleUpdateCollaborator)))
	mux.Handle("POST /api/calendar/collaborators/{user_id}/send-invite", s.requireAdmin(http.HandlerFunc(s.handleSendCollaboratorInvite)))

	// Admin user directory (all active profiles + personal calendars for Switch-To-User & Managed Users UI).
	mux.Handle("GET /api/calendar/users", s.requireAdmin(http.HandlerFunc(s.handleListAllUsers)))

	// Compatibility aliases for earlier contributor management endpoints.
	mux.Handle("POST /api/calendar/contributors/invite", s.requireAdmin(http.HandlerFunc(s.handleInviteCollaborator)))
	mux.Handle("GET /api/calendar/contributors", s.requireHousehold(http.HandlerFunc(s.handleListCollaborators)))
}

func (s *Service) allowlistAndProvisionAuthUser(ctx context.Context, email, displayName, tz string) string {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return ""
	}
	userID := ""
	if s.authStore != nil {
		u, err := s.authStore.GetUserByEmail(ctx, email)
		if err != nil {
			u, err = s.authStore.UpsertUser(ctx, &auth.User{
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
	return userID
}

func (s *Service) sendManagedUserInviteEmail(ctx context.Context, email, displayName string) (string, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return "", nil
	}
	// Prefer platform/v0.11.0 authSvc.SendUserInvite so invited users get a 1-click 72h invite
	// link + 6-digit code supporting Passkey, Email/SMS OTP, TOTP, and optional Password onboarding.
	if s.authSvc != nil {
		link, err := s.authSvc.SendUserInvite(ctx, email, displayName, "/")
		if err == nil {
			return link, nil
		}
		if !strings.Contains(err.Error(), "email sender is not configured") {
			return "", err
		}
	}
	if s.commsSvc == nil || s.cfg == nil {
		return "", nil
	}
	body := fmt.Sprintf(
		"Hi %s,\n\nYou have been invited to Calendar with your own separate calendar.\n\nSign in with Google, Passkey, or Email OTP at:\n%s/\n",
		displayName, s.cfg.PublicOrigin,
	)
	_, err := s.commsSvc.Send(ctx, comms.OutboundMessage{
		Channel: comms.ChannelEmail,
		To:      email,
		Subject: "You're invited to Calendar — Shared Calendar Access",
		Body:    body,
	})
	return "", err
}

// handleInviteCollaborator creates a managed user/collaborator profile with OPTIONAL email.
// Email may be omitted initially (managed user with display name + color + role + visibility level)
// and linked later to send a login/invite link.
func (s *Service) handleInviteCollaborator(w http.ResponseWriter, r *http.Request) {
	adminProf, _ := profileFromContext(r.Context())
	if realAdmin, ok := realAdminFromContext(r.Context()); ok {
		adminProf = realAdmin
	}
	var req struct {
		Email              string `json:"email"`
		Phone              string `json:"phone"`
		DisplayName        string `json:"display_name"`
		DomainRole         string `json:"domain_role"`
		Timezone           string `json:"timezone"`
		Color              string `json:"color"`
		MainCalendarAccess string `json:"main_calendar_access"`
		MirrorToGoogle     *bool  `json:"mirror_to_google"`
		BlocksBooking      *bool  `json:"blocks_booking"`
		PrivacyMode        string `json:"privacy_mode"`
		SendInvite         *bool  `json:"send_invite"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json"})
		return
	}

	email := strings.ToLower(strings.TrimSpace(req.Email))
	if email != "" {
		if _, err := mail.ParseAddress(email); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "valid email is required when provided"})
			return
		}
		if s.cfg != nil && s.cfg.IsAdminEmail(email) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "cannot_downgrade_admin_email"})
			return
		}
	}
	displayName := strings.TrimSpace(req.DisplayName)
	if displayName == "" && email != "" {
		displayName = strings.Split(email, "@")[0]
	}
	if displayName == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "display_name is required"})
		return
	}

	domainRole := strings.TrimSpace(req.DomainRole)
	if domainRole == "" {
		domainRole = RoleContributor
	}
	if domainRole != RoleContributor && domainRole != RoleMember {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "domain_role must be contributor or member"})
		return
	}

	tz := strings.TrimSpace(req.Timezone)
	if tz == "" {
		tz = adminProf.Timezone
	}
	if tz == "" {
		tz = "America/Chicago"
	}
	color := strings.TrimSpace(req.Color)
	if color == "" {
		color = "#9333ea"
	}
	access := strings.TrimSpace(req.MainCalendarAccess)
	if access == "" {
		if domainRole == RoleMember {
			access = AccessFullDetails
		} else {
			access = AccessAvailabilityOnly // Safe default: Free/Busy only
		}
	}
	if !IsValidMainCalendarAccess(access) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "main_calendar_access must be none, availability_only, titles_only, or full_details"})
		return
	}
	privMode := strings.TrimSpace(req.PrivacyMode)
	if privMode == "" {
		privMode = PrivacyModeFullTitle
	}
	if privMode != PrivacyModeFullTitle && privMode != PrivacyModeBusyOnly {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "privacy_mode must be full_title or busy_only"})
		return
	}

	userID := ""
	if email != "" {
		userID = s.allowlistAndProvisionAuthUser(r.Context(), email, displayName, tz)
	}

	profile, err := s.store.UpsertProfile(r.Context(), &Profile{
		UserID:             userID,
		Email:              email,
		Phone:              strings.TrimSpace(req.Phone),
		DisplayName:        displayName,
		DomainRole:         domainRole,
		MainCalendarAccess: access,
		Timezone:           tz,
		Color:              color,
		InvitedBy:          adminProf.UserID,
		Active:             true,
	})
	if errors.Is(err, ErrConflict) {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "email_already_linked_to_another_profile"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "create_managed_user_failed"})
		return
	}

	mirrorToGoogle := true
	if req.MirrorToGoogle != nil {
		mirrorToGoogle = *req.MirrorToGoogle
	}
	blocksBooking := true
	if req.BlocksBooking != nil {
		blocksBooking = *req.BlocksBooking
	}
	cal, _ := s.store.UpsertCalendar(r.Context(), &Calendar{
		ID:             "cal_" + profile.UserID,
		Name:           displayName + "'s Calendar",
		Kind:           CalendarKindCollaborator,
		OwnerUserID:    profile.UserID,
		OwnerProfileID: profile.UserID,
		CalendarKind:   CalendarTypeUserPersonal,
		SyncMode:       SyncModeOneWayImport,
		MirrorToGoogle: mirrorToGoogle,
		BlocksBooking:  blocksBooking,
		PrivacyMode:    privMode,
		Color:          color,
	})

	inviteSent := false
	shouldSend := email != "" && (req.SendInvite == nil || *req.SendInvite)
	if shouldSend {
		if _, err := s.sendManagedUserInviteEmail(r.Context(), email, displayName); err == nil {
			inviteSent = true
		}
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"collaborator": profile,
		"contributor":  profile,
		"user":         profile,
		"calendar":     cal,
		"invite_sent":  inviteSent,
	})
}

type managedUserView struct {
	Profile
	Calendar *Calendar `json:"calendar,omitempty"`
}

func (s *Service) attachCalendarsToProfiles(ctx context.Context, profiles []Profile) []managedUserView {
	cals, _ := s.store.ListCalendars(ctx)
	calByOwner := map[string]Calendar{}
	for _, c := range cals {
		if c.Kind == CalendarKindCollaborator && c.OwnerUserID != "" {
			calByOwner[c.OwnerUserID] = c
		}
	}
	out := make([]managedUserView, 0, len(profiles))
	for _, p := range profiles {
		if !IsValidMainCalendarAccess(p.MainCalendarAccess) {
			p.MainCalendarAccess = AccessAvailabilityOnly
		}
		v := managedUserView{Profile: p}
		if c, ok := calByOwner[p.UserID]; ok {
			cp := c
			v.Calendar = &cp
		}
		out = append(out, v)
	}
	return out
}

func (s *Service) handleListCollaborators(w http.ResponseWriter, r *http.Request) {
	allProfiles, err := s.store.ListProfiles(r.Context(), "")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "list_collaborators_failed"})
		return
	}
	// Include all collaborators plus any managed non-admin profiles (e.g. invited/managed household members).
	var managed []Profile
	for _, p := range allProfiles {
		if p.DomainRole == RoleContributor || (p.DomainRole == RoleMember && (p.InvitedBy != "" || p.Email == "")) {
			managed = append(managed, p)
		}
	}
	views := s.attachCalendarsToProfiles(r.Context(), managed)
	writeJSON(w, http.StatusOK, map[string]any{
		"collaborators": views,
		"contributors":  views,
	})
}

func (s *Service) handleListAllUsers(w http.ResponseWriter, r *http.Request) {
	profiles, err := s.store.ListProfiles(r.Context(), "")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "list_users_failed"})
		return
	}
	views := s.attachCalendarsToProfiles(r.Context(), profiles)
	writeJSON(w, http.StatusOK, map[string]any{"users": views})
}

func (s *Service) handleUpdateCollaborator(w http.ResponseWriter, r *http.Request) {
	actor, _ := profileFromContext(r.Context())
	realAdmin, _ := realAdminFromContext(r.Context())
	isAdmin := (actor != nil && actor.IsAdmin()) || (realAdmin != nil && realAdmin.IsAdmin())

	userID := strings.TrimSpace(r.PathValue("user_id"))
	prof, err := s.store.GetProfileByUserID(r.Context(), userID)
	if errors.Is(err, ErrNotFound) || (prof != nil && prof.IsAdmin()) {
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
		Email              *string `json:"email"`
		Phone              *string `json:"phone"`
		DomainRole         *string `json:"domain_role"`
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
	if req.Phone != nil {
		if !isAdmin {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "admin_access_required"})
			return
		}
		prof.Phone = strings.TrimSpace(*req.Phone)
	}
	if req.DomainRole != nil {
		if !isAdmin {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "admin_access_required"})
			return
		}
		dr := strings.TrimSpace(*req.DomainRole)
		if dr != RoleContributor && dr != RoleMember {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "domain_role must be contributor or member"})
			return
		}
		prof.DomainRole = dr
	}
	if req.Email != nil {
		if !isAdmin {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "admin_access_required"})
			return
		}
		newEmail := strings.ToLower(strings.TrimSpace(*req.Email))
		if newEmail != "" {
			if _, err := mail.ParseAddress(newEmail); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid email address"})
				return
			}
			if s.cfg != nil && s.cfg.IsAdminEmail(newEmail) {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "cannot_link_admin_email"})
				return
			}
			s.allowlistAndProvisionAuthUser(r.Context(), newEmail, prof.DisplayName, prof.Timezone)
		}
		prof.Email = newEmail
	}

	updated, err := s.store.UpsertProfile(r.Context(), prof)
	if errors.Is(err, ErrConflict) {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "email_already_linked_to_another_profile"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "update_collaborator_failed"})
		return
	}
	// Keep personal calendar name & color in sync.
	var cal *Calendar
	if c, cerr := s.ensureCollaboratorCalendar(r.Context(), updated); cerr == nil && c != nil {
		c.Color = updated.Color
		if updated.DisplayName != "" {
			c.Name = updated.DisplayName + "'s Calendar"
		}
		cal, _ = s.store.UpsertCalendar(r.Context(), c)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"collaborator": updated,
		"calendar":     cal,
	})
}

func (s *Service) handleSendCollaboratorInvite(w http.ResponseWriter, r *http.Request) {
	userID := strings.TrimSpace(r.PathValue("user_id"))
	prof, err := s.store.GetProfileByUserID(r.Context(), userID)
	if errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "user_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "get_user_failed"})
		return
	}
	email := strings.ToLower(strings.TrimSpace(prof.Email))
	if email == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "link an email address before sending an invite"})
		return
	}
	if _, err := mail.ParseAddress(email); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid email address"})
		return
	}
	s.allowlistAndProvisionAuthUser(r.Context(), email, profileDisplayName(prof), prof.Timezone)
	if _, err := s.sendManagedUserInviteEmail(r.Context(), email, profileDisplayName(prof)); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "send_invite_failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"invited_to":  email,
		"user_id":     prof.UserID,
		"allowlisted": true,
	})
}

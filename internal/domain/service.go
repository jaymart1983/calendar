package domain

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jaymart1983/homelab-ops/platform/pkg/auth"
	"github.com/jaymart1983/homelab-ops/platform/pkg/comms"
	"github.com/jaymart1983/homelab-ops/platform/pkg/config"
	"github.com/jaymart1983/homelab-ops/platform/pkg/jobs"
	"github.com/jaymart1983/homelab-ops/platform/pkg/mcp"
	"github.com/jaymart1983/homelab-ops/platform/pkg/media"
	"github.com/jaymart1983/homelab-ops/platform/pkg/notify"
	"github.com/jaymart1983/homelab-ops/platform/pkg/security"
	"github.com/jaymart1983/homelab-ops/platform/pkg/sse"
)

// Options configures the Calendar domain Service.
type Options struct {
	Config     *config.Config
	Store      Store
	AuthSvc    *auth.Service
	AuthStore  auth.Store
	SecretBox  *SecretBox
	CommsSvc   *comms.Service
	Broker     *sse.Broker
	NotifySvc  *notify.Service
	MediaStore *media.Store
	Scheduler  *jobs.Scheduler
	Logger     *slog.Logger
}

// Service implements Calendar domain business logic, HTTP handlers, background sync hooks, and MCP tools.
type Service struct {
	cfg        *config.Config
	store      Store
	authSvc    *auth.Service
	authStore  auth.Store
	box        *SecretBox
	commsSvc   *comms.Service
	broker     *sse.Broker
	notifySvc  *notify.Service
	mediaStore *media.Store
	sched      *jobs.Scheduler
	logger     *slog.Logger
	httpClient *http.Client
	nowFn      func() time.Time

	inviteMu       sync.Mutex
	bookingMu      sync.Mutex
	bookingLimiter *security.IPRateLimiter
	turnstile      auth.TurnstileVerifier
	endpoints      ExternalEndpoints
	gOAuthStates   *googleOAuthStateStore

	// Pluggable hooks wired by sync/integration subsystems
	pushEventHook    func(ctx context.Context, ev *Event) error
	deleteEventHook  func(ctx context.Context, ev *Event) error
	pushMirrorHook   func(ctx context.Context, ev *Event, cal *Calendar) error
	deleteMirrorHook func(ctx context.Context, ev *Event) error
	triggerSyncHook  func(ctx context.Context) (map[string]any, error)
}

// NewService creates a new Calendar domain service.
func NewService(opts Options) *Service {
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	store := opts.Store
	if store == nil {
		store = NewMemoryStore()
	}
	var ts auth.TurnstileVerifier
	if opts.Config != nil && opts.Config.TurnstileEnabled() {
		ts = auth.NewCloudflareTurnstileVerifier(opts.Config.TurnstileSecretKey, opts.Config.TurnstileVerifyURL, nil)
	}
	svc := &Service{
		cfg:            opts.Config,
		store:          store,
		authSvc:        opts.AuthSvc,
		authStore:      opts.AuthStore,
		box:            opts.SecretBox,
		commsSvc:       opts.CommsSvc,
		broker:         opts.Broker,
		notifySvc:      opts.NotifySvc,
		mediaStore:     opts.MediaStore,
		sched:          opts.Scheduler,
		logger:         logger,
		httpClient:     &http.Client{Timeout: 20 * time.Second},
		nowFn:          func() time.Time { return time.Now().UTC() },
		bookingLimiter: security.NewIPRateLimiter(20, time.Minute),
		turnstile:      ts,
		endpoints:      defaultEndpoints(),
		gOAuthStates:   newGoogleOAuthStateStore(),
	}
	svc.pushEventHook = svc.PushEventToGoogle
	svc.deleteEventHook = svc.DeleteEventFromGoogle
	svc.pushMirrorHook = svc.PushEventToGoogleMirror
	svc.deleteMirrorHook = svc.DeleteEventFromGoogleMirror
	svc.triggerSyncHook = svc.TriggerFullSync
	return svc
}

// SetTurnstileVerifier overrides the Cloudflare Turnstile verifier for public booking (used in tests).
func (s *Service) SetTurnstileVerifier(v auth.TurnstileVerifier) {
	s.turnstile = v
}

// Store returns the underlying domain Store.
func (s *Service) Store() Store { return s.store }

// SeedInvitedEmails loads active invited profiles from Postgres into cfg.AllowedEmails before serving requests.
func (s *Service) SeedInvitedEmails(ctx context.Context) {
	if s.cfg == nil {
		return
	}
	profiles, err := s.store.ListProfiles(ctx, "")
	if err != nil {
		s.logger.Warn("failed to load invited profiles into allowlist", "err", err)
		return
	}
	if s.cfg.AllowedEmails == nil {
		s.cfg.AllowedEmails = make(map[string]struct{})
	}
	for _, p := range profiles {
		if p.Active && p.Email != "" {
			s.cfg.AllowedEmails[strings.ToLower(strings.TrimSpace(p.Email))] = struct{}{}
		}
	}
}

// Register mounts all Calendar HTTP routes and MCP tools.
func (s *Service) Register(mux *http.ServeMux, mcpSrv *mcp.Server) {
	if mux != nil {
		mux.Handle("GET /api/calendar/me", s.authSvc.RequireAuth(http.HandlerFunc(s.handleMe)))
		mux.Handle("GET /api/calendar/calendars", s.requireProfile(http.HandlerFunc(s.handleListCalendars)))
		mux.Handle("PATCH /api/calendar/calendars/{id}", s.requireProfile(http.HandlerFunc(s.handleUpdateCalendar)))
		mux.Handle("POST /api/calendar/calendars/{id}/provision-google-subcalendar", s.requireAdmin(http.HandlerFunc(s.handleProvisionGoogleSubCalendar)))
		mux.Handle("GET /api/calendar/events", s.requireProfile(http.HandlerFunc(s.handleListEvents)))
		mux.Handle("POST /api/calendar/events", s.requireProfile(http.HandlerFunc(s.handleCreateEvent)))
		mux.Handle("GET /api/calendar/events/{id}", s.requireProfile(http.HandlerFunc(s.handleGetEvent)))
		mux.Handle("PATCH /api/calendar/events/{id}", s.requireProfile(http.HandlerFunc(s.handleUpdateEvent)))
		mux.Handle("PUT /api/calendar/events/{id}", s.requireProfile(http.HandlerFunc(s.handleUpdateEvent)))
		mux.Handle("DELETE /api/calendar/events/{id}", s.requireProfile(http.HandlerFunc(s.handleDeleteEvent)))
		mux.Handle("POST /api/calendar/events/{id}/approve-main", s.requireAdmin(http.HandlerFunc(s.handleApproveEventForMain)))
		mux.Handle("GET /api/calendar/free-slots", s.requireHousehold(http.HandlerFunc(s.handleFreeSlots)))
		mux.Handle("GET /api/calendar/triage", s.requireHousehold(http.HandlerFunc(s.handleListTriage)))
		mux.Handle("POST /api/calendar/triage/{id}/approve", s.requireHousehold(http.HandlerFunc(s.handleApproveTriage)))
		mux.Handle("POST /api/calendar/triage/{id}/dismiss", s.requireHousehold(http.HandlerFunc(s.handleDismissTriage)))

		// Server-side fallback for PWA share_target when Service Worker is not yet active.
		mux.HandleFunc("POST /share-target", s.handleShareTargetFallback)

		// PR #2: Admin Google Calendar/Gmail OAuth + sync & M365 ICS feeds.
		s.registerGoogleIntegrationRoutes(mux)
		s.registerICSFeedRoutes(mux)

		// PR #3/#5: Public booking (/book/[slug]), collaborator calendars & screenshot AI import.
		s.registerBookingRoutes(mux)
		s.registerContributorRoutes(mux)
		s.registerImportRoutes(mux)
	}
	if s.sched != nil {
		s.sched.Register(jobs.Job{
			Name:     "google-calendar-sync",
			Interval: 10 * time.Minute,
			Run: func(ctx context.Context) error {
				_, err := s.SyncGoogleCalendar(ctx)
				if errors.Is(err, ErrNotFound) {
					return nil
				}
				return err
			},
		})
		s.sched.Register(jobs.Job{
			Name:     "gmail-ai-triage",
			Interval: 15 * time.Minute,
			Run: func(ctx context.Context) error {
				_, err := s.ScanGmailForScheduleItems(ctx)
				if errors.Is(err, ErrNotFound) {
					return nil
				}
				return err
			},
		})
		s.sched.Register(jobs.Job{
			Name:     "ics-feeds-sync",
			Interval: 15 * time.Minute,
			Run: func(ctx context.Context) error {
				_, err := s.SyncAllICSFeeds(ctx)
				return err
			},
		})
	}
	if mcpSrv != nil {
		s.registerMCPTools(mcpSrv)
	}
}

// ResolveProfile resolves (or auto-provisions for household users) the calendar.profiles row for an auth.User.
// Pre-invited contributors always retain domain_role='contributor' even after signing in.
func (s *Service) ResolveProfile(ctx context.Context, u *auth.User) (*Profile, error) {
	if u == nil {
		return nil, ErrForbidden
	}
	if p, err := s.store.GetProfileByUserID(ctx, u.ID); err == nil {
		if !p.Active {
			return nil, ErrForbidden
		}
		if u.Profile.Timezone != "" && p.Timezone != u.Profile.Timezone {
			p.Timezone = u.Profile.Timezone
			if updated, uerr := s.store.UpsertProfile(ctx, p); uerr == nil {
				return updated, nil
			}
		}
		return p, nil
	}
	// Check if pre-invited by email (e.g. contributor invited before first login).
	if p, err := s.store.GetProfileByEmail(ctx, u.Email); err == nil {
		if !p.Active {
			return nil, ErrForbidden
		}
		p.UserID = u.ID
		if u.DisplayName != "" && p.DisplayName == "" {
			p.DisplayName = u.DisplayName
		}
		if u.Profile.Timezone != "" {
			p.Timezone = u.Profile.Timezone
		}
		return s.store.UpsertProfile(ctx, p)
	}

	// Brand-new household user (admin or member based on auth.users.role / AUTH_ADMIN_EMAILS).
	domainRole := RoleMember
	if u.Role == "admin" || (s.cfg != nil && s.cfg.IsAdminEmail(u.Email)) {
		domainRole = RoleAdmin
	}
	tz := u.Profile.Timezone
	if tz == "" {
		tz = "America/Chicago"
	}
	return s.store.UpsertProfile(ctx, &Profile{
		UserID:      u.ID,
		Email:       u.Email,
		DisplayName: u.DisplayName,
		DomainRole:  domainRole,
		Timezone:    tz,
		Color:       "#2563eb",
		Active:      true,
	})
}

type profileCtxKey struct{}
type realAdminCtxKey struct{}

func withProfile(ctx context.Context, p *Profile) context.Context {
	return context.WithValue(ctx, profileCtxKey{}, p)
}

func profileFromContext(ctx context.Context) (*Profile, bool) {
	p, ok := ctx.Value(profileCtxKey{}).(*Profile)
	return p, ok && p != nil
}

func withRealAdmin(ctx context.Context, p *Profile) context.Context {
	return context.WithValue(ctx, realAdminCtxKey{}, p)
}

func realAdminFromContext(ctx context.Context) (*Profile, bool) {
	p, ok := ctx.Value(realAdminCtxKey{}).(*Profile)
	return p, ok && p != nil
}

// resolveEffectiveProfile enforces Admin-only Switch-To-User (X-Act-As-User) impersonation.
// Non-admins sending X-Act-As-User ALWAYS receive ErrForbidden (403).
func (s *Service) resolveEffectiveProfile(r *http.Request, realProf *Profile) (*Profile, *Profile, error) {
	actAsID := strings.TrimSpace(r.Header.Get("X-Act-As-User"))
	if actAsID == "" {
		return realProf, nil, nil
	}
	if realProf == nil || !realProf.IsAdmin() {
		return nil, nil, ErrForbidden
	}
	if actAsID == realProf.UserID {
		return realProf, nil, nil
	}
	target, err := s.store.GetProfileByUserID(r.Context(), actAsID)
	if err != nil {
		return nil, nil, ErrNotFound
	}
	if !target.Active {
		return nil, nil, ErrForbidden
	}
	return target, realProf, nil
}

// auditCreatorProvenance computes creator attribution, recording "<Admin> (for <User>)" when
// an admin creates an event while acting as another user profile.
func auditCreatorProvenance(ctx context.Context, actingProf *Profile) (userID, name, email string) {
	if realAdmin, ok := realAdminFromContext(ctx); ok && actingProf != nil && realAdmin.UserID != actingProf.UserID {
		return realAdmin.UserID, fmt.Sprintf("%s (for %s)", profileDisplayName(realAdmin), profileDisplayName(actingProf)), realAdmin.Email
	}
	if actingProf == nil {
		return "", "", ""
	}
	return actingProf.UserID, profileDisplayName(actingProf), actingProf.Email
}

// requireHousehold enforces authenticated household admin or member access (blocks contributors with 403).
// Admins using X-Act-As-User remain authorized as admins while passing the acting profile in context.
func (s *Service) requireHousehold(next http.Handler) http.Handler {
	return s.authSvc.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, _ := auth.UserFromContext(r.Context())
		realProf, err := s.ResolveProfile(r.Context(), u)
		if err != nil || !realProf.IsHousehold() {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "household_access_required"})
			return
		}
		effProf, realAdmin, err := s.resolveEffectiveProfile(r, realProf)
		if errors.Is(err, ErrForbidden) {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "admin_act_as_required"})
			return
		}
		if errors.Is(err, ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "act_as_user_not_found"})
			return
		}
		ctx := withProfile(r.Context(), effProf)
		if realAdmin != nil {
			ctx = withRealAdmin(ctx, realAdmin)
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	}))
}

// requireAdmin enforces authenticated household admin access (blocks members and contributors with 403).
func (s *Service) requireAdmin(next http.Handler) http.Handler {
	return s.authSvc.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, _ := auth.UserFromContext(r.Context())
		realProf, err := s.ResolveProfile(r.Context(), u)
		if err != nil || !realProf.IsAdmin() {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "admin_access_required"})
			return
		}
		effProf, realAdmin, err := s.resolveEffectiveProfile(r, realProf)
		if errors.Is(err, ErrForbidden) {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "admin_act_as_required"})
			return
		}
		if errors.Is(err, ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "act_as_user_not_found"})
			return
		}
		ctx := withProfile(r.Context(), effProf)
		if realAdmin != nil {
			ctx = withRealAdmin(ctx, realAdmin)
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	}))
}

// requireProfile enforces authenticated profile access (with strict admin-only X-Act-As-User support).
func (s *Service) requireProfile(next http.Handler) http.Handler {
	return s.authSvc.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, _ := auth.UserFromContext(r.Context())
		realProf, err := s.ResolveProfile(r.Context(), u)
		if err != nil {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "profile_unavailable"})
			return
		}
		effProf, realAdmin, err := s.resolveEffectiveProfile(r, realProf)
		if errors.Is(err, ErrForbidden) {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "admin_act_as_required"})
			return
		}
		if errors.Is(err, ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "act_as_user_not_found"})
			return
		}
		ctx := withProfile(r.Context(), effProf)
		if realAdmin != nil {
			ctx = withRealAdmin(ctx, realAdmin)
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	}))
}

func (s *Service) ensureCollaboratorCalendar(ctx context.Context, prof *Profile) (*Calendar, error) {
	if prof == nil {
		return nil, ErrForbidden
	}
	if cal, err := s.store.GetCalendarByOwner(ctx, prof.UserID); err == nil {
		return cal, nil
	}
	name := strings.TrimSpace(prof.DisplayName)
	if name == "" {
		name = "User"
	}
	color := prof.Color
	if color == "" {
		color = "#9333ea"
	}
	return s.store.UpsertCalendar(ctx, &Calendar{
		ID:             "cal_" + prof.UserID,
		Name:           name + "'s Calendar",
		Kind:           CalendarKindCollaborator,
		OwnerUserID:    prof.UserID,
		OwnerProfileID: prof.UserID,
		CalendarKind:   CalendarTypeUserPersonal,
		SyncMode:       SyncModeOneWayImport,
		MirrorToGoogle: true,
		BlocksBooking:  true,
		PrivacyMode:    PrivacyModeFullTitle,
		Color:          color,
	})
}

func (s *Service) handleMe(w http.ResponseWriter, r *http.Request) {
	u, _ := auth.UserFromContext(r.Context())
	realProf, err := s.ResolveProfile(r.Context(), u)
	if err != nil {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "profile_forbidden"})
		return
	}
	p, realAdmin, err := s.resolveEffectiveProfile(r, realProf)
	if errors.Is(err, ErrForbidden) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "admin_act_as_required"})
		return
	}
	if errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "act_as_user_not_found"})
		return
	}
	var pendingTriage int
	var ownCalendarID string
	if p.IsHousehold() && realAdmin == nil {
		ownCalendarID = MainCalendarID
		if items, err := s.store.ListTriageItems(r.Context(), TriageStatusPending); err == nil {
			pendingTriage = len(items)
		}
	} else {
		if cal, err := s.ensureCollaboratorCalendar(r.Context(), p); err == nil && cal != nil {
			ownCalendarID = cal.ID
		}
		if realAdmin != nil {
			if items, err := s.store.ListTriageItems(r.Context(), TriageStatusPending); err == nil {
				pendingTriage = len(items)
			}
		}
	}
	access := p.MainCalendarAccess
	if !IsValidMainCalendarAccess(access) {
		access = AccessAvailabilityOnly
	}
	if p.IsHousehold() {
		access = AccessFullDetails
	}
	resp := map[string]any{
		"profile":              p,
		"is_household":         p.IsHousehold(),
		"is_admin":             p.IsAdmin(),
		"real_is_admin":        realProf.IsAdmin(),
		"real_admin_name":      profileDisplayName(realProf),
		"acting_as":            realAdmin != nil,
		"is_collaborator":      p.IsContributor() || (realAdmin != nil && !p.IsAdmin()),
		"is_contributor":       p.IsContributor(),
		"own_calendar_id":      ownCalendarID,
		"main_calendar_access": access,
		"pending_triage":       pendingTriage,
		"ai_enabled":           s.aiConfigured(),
	}
	if realAdmin != nil {
		resp["acting_as_user"] = map[string]any{
			"user_id":      p.UserID,
			"display_name": profileDisplayName(p),
			"email":        p.Email,
			"domain_role":  p.DomainRole,
			"color":        p.Color,
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Service) handleListCalendars(w http.ResponseWriter, r *http.Request) {
	prof, _ := profileFromContext(r.Context())
	realAdmin, acting := realAdminFromContext(r.Context())
	if prof.IsHousehold() && !acting {
		// Ensure all active collaborator profiles have a calendar row.
		if collabs, err := s.store.ListProfiles(r.Context(), RoleContributor); err == nil {
			for i := range collabs {
				_, _ = s.ensureCollaboratorCalendar(r.Context(), &collabs[i])
			}
		}
		cals, err := s.store.ListCalendars(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "list_calendars_failed"})
			return
		}
		for i := range cals {
			cals[i].AccessLevel = AccessFullDetails
			cals[i].Writable = cals[i].Kind == CalendarKindMain
		}
		writeJSON(w, http.StatusOK, map[string]any{"calendars": cals})
		return
	}

	// Collaborator (or Admin acting as a managed user) sees that user's personal calendar + Main Shared Calendar if permitted.
	ownCal, err := s.ensureCollaboratorCalendar(r.Context(), prof)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "ensure_calendar_failed"})
		return
	}
	ownCal.Writable = true
	ownCal.AccessLevel = AccessFullDetails
	out := []Calendar{*ownCal}

	access := prof.MainCalendarAccess
	if !IsValidMainCalendarAccess(access) {
		access = AccessAvailabilityOnly
	}
	if prof.IsHousehold() || realAdmin != nil {
		if prof.IsHousehold() {
			access = AccessFullDetails
		}
	}
	if access != AccessNone {
		mainCal, err := s.store.GetCalendar(r.Context(), MainCalendarID)
		if err != nil {
			mainCal = &Calendar{
				ID:             MainCalendarID,
				Name:           "Main Shared Calendar",
				Kind:           CalendarKindMain,
				CalendarKind:   CalendarTypeSyncMain,
				SyncMode:       SyncModeBidirectional,
				MirrorToGoogle: true,
				BlocksBooking:  true,
				PrivacyMode:    PrivacyModeFullTitle,
				Color:          "#2563eb",
			}
		}
		mainCal.Writable = false
		mainCal.AccessLevel = access
		out = append([]Calendar{*mainCal}, out...)
	}
	writeJSON(w, http.StatusOK, map[string]any{"calendars": out})
}

func (s *Service) handleUpdateCalendar(w http.ResponseWriter, r *http.Request) {
	prof, _ := profileFromContext(r.Context())
	realAdmin, _ := realAdminFromContext(r.Context())
	id := strings.TrimSpace(r.PathValue("id"))
	cal, err := s.store.GetCalendar(r.Context(), id)
	if errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "calendar_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "get_calendar_failed"})
		return
	}
	isAdmin := prof.IsAdmin() || (realAdmin != nil && realAdmin.IsAdmin())
	isOwn := cal.OwnerUserID != "" && cal.OwnerUserID == prof.UserID
	if !isAdmin && !isOwn {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "forbidden"})
		return
	}

	var req struct {
		Name                     *string `json:"name"`
		Color                    *string `json:"color"`
		GoogleMirrorCalendarID   *string `json:"google_mirror_calendar_id"`
		GoogleMirrorCalendarName *string `json:"google_mirror_calendar_name"`
		MirrorToGoogle           *bool   `json:"mirror_to_google"`
		BlocksBooking            *bool   `json:"blocks_booking"`
		PrivacyMode              *string `json:"privacy_mode"`
		SyncMode                 *string `json:"sync_mode"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json"})
		return
	}
	if req.Name != nil && strings.TrimSpace(*req.Name) != "" {
		cal.Name = strings.TrimSpace(*req.Name)
	}
	if req.Color != nil && strings.TrimSpace(*req.Color) != "" {
		cal.Color = strings.TrimSpace(*req.Color)
	}
	if req.GoogleMirrorCalendarID != nil && isAdmin {
		cal.GoogleMirrorCalendarID = strings.TrimSpace(*req.GoogleMirrorCalendarID)
	}
	if req.GoogleMirrorCalendarName != nil && isAdmin {
		cal.GoogleMirrorCalendarName = strings.TrimSpace(*req.GoogleMirrorCalendarName)
	}
	if req.MirrorToGoogle != nil {
		cal.MirrorToGoogle = *req.MirrorToGoogle
	}
	if req.BlocksBooking != nil && isAdmin {
		cal.BlocksBooking = *req.BlocksBooking
	}
	if req.PrivacyMode != nil {
		pm := strings.TrimSpace(*req.PrivacyMode)
		if pm != PrivacyModeBusyOnly && pm != PrivacyModeFullTitle {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "privacy_mode must be busy_only or full_title"})
			return
		}
		cal.PrivacyMode = pm
	}
	if req.SyncMode != nil && isAdmin {
		sm := strings.TrimSpace(*req.SyncMode)
		if sm != SyncModeBidirectional && sm != SyncModeOneWayImport {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid sync_mode"})
			return
		}
		cal.SyncMode = sm
	}
	updated, err := s.store.UpsertCalendar(r.Context(), cal)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "update_calendar_failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"calendar": updated})
}

func (s *Service) handleProvisionGoogleSubCalendar(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	cal, err := s.store.GetCalendar(r.Context(), id)
	if errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "calendar_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "get_calendar_failed"})
		return
	}
	if cal.Kind == CalendarKindMain {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "cannot_provision_subcalendar_for_main"})
		return
	}
	gid, err := s.EnsureUserGoogleSubCalendar(r.Context(), cal)
	if errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "sync_google_account_not_connected"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	updated, _ := s.store.GetCalendar(r.Context(), cal.ID)
	if updated == nil {
		updated = cal
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"calendar":                  updated,
		"google_mirror_calendar_id": gid,
	})
}

func (s *Service) handleListEvents(w http.ResponseWriter, r *http.Request) {
	prof, _ := profileFromContext(r.Context())
	start, end := parseQueryRange(r, s.nowFn())
	source := strings.TrimSpace(r.URL.Query().Get("source"))
	calID := strings.TrimSpace(r.URL.Query().Get("calendar_id"))

	_, acting := realAdminFromContext(r.Context())
	if prof.IsHousehold() && !acting {
		raw, err := s.store.ListEvents(r.Context(), EventFilter{
			CalendarID:          calID,
			IncludeApprovedMain: calID == MainCalendarID,
			Start:               start,
			End:                 end,
			Source:              source,
		})
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "list_events_failed"})
			return
		}
		expanded := ExpandEventsInRange(raw, start, end)
		s.enrichEventsProvenance(r.Context(), expanded)
		for i := range expanded {
			if expanded[i].CalendarID == "" {
				expanded[i].CalendarID = MainCalendarID
			}
			expanded[i].ReadOnly = expanded[i].CalendarID != MainCalendarID
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"events": expanded,
			"start":  start,
			"end":    end,
		})
		return
	}

	// STRICT server-side scoping & sanitization for collaborators!
	ownCal, err := s.ensureCollaboratorCalendar(r.Context(), prof)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "ensure_calendar_failed"})
		return
	}
	access := prof.MainCalendarAccess
	if !IsValidMainCalendarAccess(access) {
		access = AccessAvailabilityOnly
	}

	if calID != "" && calID != ownCal.ID && calID != MainCalendarID {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "forbidden_calendar"})
		return
	}
	if calID == MainCalendarID && access == AccessNone {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "main_calendar_access_denied"})
		return
	}

	var combined []Event
	ownEventIDs := make(map[string]struct{})
	// 1. Collaborator's own separate calendar (full details, writable).
	if calID == "" || calID == ownCal.ID {
		ownRaw, err := s.store.ListEvents(r.Context(), EventFilter{
			CalendarID: ownCal.ID,
			Start:      start,
			End:        end,
			Source:     source,
		})
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "list_events_failed"})
			return
		}
		ownExpanded := ExpandEventsInRange(ownRaw, start, end)
		s.enrichEventsProvenance(r.Context(), ownExpanded)
		for i := range ownExpanded {
			ownExpanded[i].ReadOnly = false
			ownExpanded[i].EffectiveVisibility = AccessFullDetails
			ownEventIDs[ownExpanded[i].ID] = struct{}{}
			combined = append(combined, ownExpanded[i])
		}
	}

	// 2. Main Shared Calendar (read-only, strictly sanitized server-side per access + share_visibility).
	if (calID == "" || calID == MainCalendarID) && access != AccessNone {
		mainRaw, err := s.store.ListEvents(r.Context(), EventFilter{
			CalendarID:          MainCalendarID,
			IncludeApprovedMain: true,
			Start:               start,
			End:                 end,
			Source:              source,
		})
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "list_events_failed"})
			return
		}
		mainExpanded := ExpandEventsInRange(mainRaw, start, end)
		s.enrichEventsProvenance(r.Context(), mainExpanded)
		for _, ev := range mainExpanded {
			// Avoid returning duplicate copies of the collaborator's own approved events.
			if _, dup := ownEventIDs[ev.ID]; dup {
				continue
			}
			// If explicitly querying calendar_id=main and it's the collaborator's own approved event, return full details.
			if ev.CalendarID == ownCal.ID && ev.OwnerUserID == prof.UserID {
				ev.ReadOnly = false
				ev.EffectiveVisibility = AccessFullDetails
				combined = append(combined, ev)
				continue
			}
			if sanitized, visible := SanitizeEventForCollaborator(ev, access); visible {
				combined = append(combined, sanitized)
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"events": combined,
		"start":  start,
		"end":    end,
	})
}

func (s *Service) handleGetEvent(w http.ResponseWriter, r *http.Request) {
	prof, _ := profileFromContext(r.Context())
	id := strings.TrimSpace(r.PathValue("id"))
	ev, err := s.store.GetEvent(r.Context(), id)
	if errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "event_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "get_event_failed"})
		return
	}
	s.enrichEventProvenance(r.Context(), ev)
	_, acting := realAdminFromContext(r.Context())
	if prof.IsHousehold() && !acting {
		ev.ReadOnly = ev.CalendarID != MainCalendarID && ev.CalendarID != ""
		writeJSON(w, http.StatusOK, map[string]any{"event": ev})
		return
	}
	ownCal, err := s.ensureCollaboratorCalendar(r.Context(), prof)
	if err != nil {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "forbidden"})
		return
	}
	if ev.CalendarID == ownCal.ID && ev.OwnerUserID == prof.UserID {
		ev.ReadOnly = false
		writeJSON(w, http.StatusOK, map[string]any{"event": ev})
		return
	}
	if ev.CalendarID == MainCalendarID || ev.CalendarID == "" || ev.ApprovedForMain {
		if sanitized, ok := SanitizeEventForCollaborator(*ev, prof.MainCalendarAccess); ok {
			writeJSON(w, http.StatusOK, map[string]any{"event": sanitized})
			return
		}
	}
	writeJSON(w, http.StatusForbidden, map[string]any{"error": "forbidden"})
}

type eventWriteRequest struct {
	CalendarID      string         `json:"calendar_id"`
	Title           string         `json:"title"`
	Description     string         `json:"description"`
	Location        string         `json:"location"`
	StartAt         string         `json:"start_at"`
	EndAt           string         `json:"end_at"`
	AllDay          bool           `json:"all_day"`
	Timezone        string         `json:"timezone"`
	RRule           string         `json:"rrule"`
	Source          string         `json:"source"`
	Visibility      string         `json:"visibility"`
	ShareVisibility string         `json:"share_visibility"`
	Metadata        map[string]any `json:"metadata"`
}

func (s *Service) handleCreateEvent(w http.ResponseWriter, r *http.Request) {
	prof, _ := profileFromContext(r.Context())
	var req eventWriteRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json"})
		return
	}
	_, acting := realAdminFromContext(r.Context())
	if prof.IsContributor() || acting {
		ev, err := s.createCollaboratorEvent(r.Context(), prof, req)
		if errors.Is(err, ErrForbidden) {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "collaborators can only create events on their own personal calendar"})
			return
		}
		if errors.Is(err, ErrInvalidInput) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "create_event_failed"})
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"event": ev})
		return
	}

	ev, err := s.createHouseholdEvent(r.Context(), prof, req)
	if errors.Is(err, ErrInvalidInput) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "create_event_failed"})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"event": ev})
}

func (s *Service) createCollaboratorEvent(ctx context.Context, prof *Profile, req eventWriteRequest) (*Event, error) {
	ownCal, err := s.ensureCollaboratorCalendar(ctx, prof)
	if err != nil {
		return nil, err
	}
	// Collaborators may NEVER write to Main Shared Calendar or another user's calendar.
	if req.CalendarID != "" && req.CalendarID != ownCal.ID {
		return nil, ErrForbidden
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		return nil, ErrInvalidInput
	}
	startAt, err := time.Parse(time.RFC3339, strings.TrimSpace(req.StartAt))
	if err != nil {
		return nil, ErrInvalidInput
	}
	endAt, err := time.Parse(time.RFC3339, strings.TrimSpace(req.EndAt))
	if err != nil || endAt.Before(startAt) {
		return nil, ErrInvalidInput
	}
	tz := strings.TrimSpace(req.Timezone)
	if tz == "" && prof.Timezone != "" {
		tz = prof.Timezone
	}
	if tz == "" {
		tz = "America/Chicago"
	}
	if rrule := strings.TrimSpace(req.RRule); rrule != "" {
		if _, err := parseRRule(rrule); err != nil {
			return nil, ErrInvalidInput
		}
	}
	src := SourceCollaborator
	if req.Source == SourceAIScreenshot {
		src = SourceAIScreenshot
	}
	// Saved strictly to user's own personal calendar with approved_for_main=false —
	// NEVER pushed to Main Shared Google Calendar until admin approves it,
	// while optionally mirroring to THAT user's dedicated secondary Google sub-calendar!
	creatorUID, creatorName, creatorEmail := auditCreatorProvenance(ctx, prof)
	created, err := s.store.CreateEvent(ctx, &Event{
		CalendarID:      ownCal.ID,
		Title:           title,
		Description:     strings.TrimSpace(req.Description),
		Location:        strings.TrimSpace(req.Location),
		StartAt:         startAt.UTC(),
		EndAt:           endAt.UTC(),
		AllDay:          req.AllDay,
		Timezone:        tz,
		RRule:           strings.TrimSpace(req.RRule),
		Source:          src,
		Visibility:      VisibilityContributorOnly,
		ShareVisibility: ShareVisibilityFullDetails,
		OwnerUserID:     prof.UserID,
		CreatedBy:       creatorUID,
		CreatedByUserID: creatorUID,
		CreatedByName:   creatorName,
		CreatedByEmail:  creatorEmail,
		ApprovedForMain: false,
		Status:          EventStatusConfirmed,
		Metadata:        req.Metadata,
	})
	if err != nil {
		return nil, err
	}
	if ownCal.MirrorToGoogle && s.pushMirrorHook != nil {
		if err := s.pushMirrorHook(ctx, created, ownCal); err != nil {
			s.logger.Warn("google mirror push failed after user event create", "event_id", created.ID, "err", err)
		}
	}
	s.enrichEventProvenance(ctx, created)
	return created, nil
}

func (s *Service) createHouseholdEvent(ctx context.Context, prof *Profile, req eventWriteRequest) (*Event, error) {
	title := strings.TrimSpace(req.Title)
	if title == "" {
		return nil, ErrInvalidInput
	}
	startAt, err := time.Parse(time.RFC3339, strings.TrimSpace(req.StartAt))
	if err != nil {
		return nil, ErrInvalidInput
	}
	endAt, err := time.Parse(time.RFC3339, strings.TrimSpace(req.EndAt))
	if err != nil || endAt.Before(startAt) {
		return nil, ErrInvalidInput
	}
	source := strings.TrimSpace(req.Source)
	if source == "" {
		source = SourceLocal
	}
	if !IsValidSource(source) {
		return nil, ErrInvalidInput
	}
	tz := strings.TrimSpace(req.Timezone)
	if tz == "" && prof != nil && prof.Timezone != "" {
		tz = prof.Timezone
	}
	if tz == "" {
		tz = "America/Chicago"
	}
	vis := strings.TrimSpace(req.Visibility)
	if vis == "" {
		vis = VisibilityHousehold
	}
	shareVis := strings.TrimSpace(req.ShareVisibility)
	if shareVis == "" {
		shareVis = ShareVisibilityInherit
	}
	if !IsValidShareVisibility(shareVis) {
		return nil, ErrInvalidInput
	}
	if rrule := strings.TrimSpace(req.RRule); rrule != "" {
		if _, err := parseRRule(rrule); err != nil {
			return nil, ErrInvalidInput
		}
	}
	ownerID := ""
	if prof != nil {
		ownerID = prof.UserID
	}
	creatorUID, creatorName, creatorEmail := auditCreatorProvenance(ctx, prof)
	if creatorUID == "" {
		creatorUID = ownerID
	}
	created, err := s.store.CreateEvent(ctx, &Event{
		CalendarID:      MainCalendarID,
		Title:           title,
		Description:     strings.TrimSpace(req.Description),
		Location:        strings.TrimSpace(req.Location),
		StartAt:         startAt.UTC(),
		EndAt:           endAt.UTC(),
		AllDay:          req.AllDay,
		Timezone:        tz,
		RRule:           strings.TrimSpace(req.RRule),
		Source:          source,
		Visibility:      vis,
		ShareVisibility: shareVis,
		OwnerUserID:     ownerID,
		CreatedBy:       creatorUID,
		CreatedByUserID: creatorUID,
		CreatedByName:   creatorName,
		CreatedByEmail:  creatorEmail,
		Status:          EventStatusConfirmed,
		Metadata:        req.Metadata,
	})
	if err != nil {
		return nil, err
	}
	if s.pushEventHook != nil && created.Source != SourceGoogle {
		if err := s.pushEventHook(ctx, created); err != nil {
			s.logger.Warn("google calendar push failed after create", "event_id", created.ID, "err", err)
		}
	}
	s.enrichEventProvenance(ctx, created)
	s.broadcastEvent("calendar.event.created", created.ID)
	return created, nil
}

func (s *Service) handleUpdateEvent(w http.ResponseWriter, r *http.Request) {
	prof, _ := profileFromContext(r.Context())
	id := strings.TrimSpace(r.PathValue("id"))
	existing, err := s.store.GetEvent(r.Context(), id)
	if errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "event_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "get_event_failed"})
		return
	}
	_, acting := realAdminFromContext(r.Context())
	if prof.IsContributor() || acting {
		ownCal, cerr := s.ensureCollaboratorCalendar(r.Context(), prof)
		if cerr != nil || existing.CalendarID != ownCal.ID || existing.OwnerUserID != prof.UserID {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "forbidden"})
			return
		}
	} else if existing.CalendarID != "" && existing.CalendarID != MainCalendarID && !prof.IsAdmin() {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "cannot_edit_collaborator_calendar_event"})
		return
	}

	var req map[string]any
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json"})
		return
	}
	if v, ok := req["title"].(string); ok && strings.TrimSpace(v) != "" {
		existing.Title = strings.TrimSpace(v)
	}
	if v, ok := req["description"].(string); ok {
		existing.Description = strings.TrimSpace(v)
	}
	if v, ok := req["location"].(string); ok {
		existing.Location = strings.TrimSpace(v)
	}
	if v, ok := req["start_at"].(string); ok && strings.TrimSpace(v) != "" {
		t, err := time.Parse(time.RFC3339, strings.TrimSpace(v))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_start_at"})
			return
		}
		existing.StartAt = t.UTC()
	}
	if v, ok := req["end_at"].(string); ok && strings.TrimSpace(v) != "" {
		t, err := time.Parse(time.RFC3339, strings.TrimSpace(v))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_end_at"})
			return
		}
		existing.EndAt = t.UTC()
	}
	if existing.EndAt.Before(existing.StartAt) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "end_before_start"})
		return
	}
	if v, ok := req["all_day"].(bool); ok {
		existing.AllDay = v
	}
	if v, ok := req["timezone"].(string); ok && strings.TrimSpace(v) != "" {
		existing.Timezone = strings.TrimSpace(v)
	}
	if v, ok := req["share_visibility"].(string); ok && strings.TrimSpace(v) != "" && prof.IsHousehold() {
		sv := strings.TrimSpace(v)
		if !IsValidShareVisibility(sv) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_share_visibility"})
			return
		}
		existing.ShareVisibility = sv
	}
	if v, ok := req["rrule"].(string); ok {
		rr := strings.TrimSpace(v)
		if rr != "" {
			if _, err := parseRRule(rr); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_rrule"})
				return
			}
		}
		existing.RRule = rr
	}
	// CRITICAL RULE: Editing an existing event preserves approved_for_main, approved_by_*,
	// approved_at, main_google_event_id, and original creator provenance (no re-approval required).
	updated, err := s.store.UpdateEvent(r.Context(), existing)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "update_event_failed"})
		return
	}
	onMain := updated.CalendarID == "" || updated.CalendarID == MainCalendarID || updated.ApprovedForMain
	if s.pushEventHook != nil && onMain {
		if err := s.pushEventHook(r.Context(), updated); err != nil {
			s.logger.Warn("google calendar push failed after update", "event_id", updated.ID, "err", err)
		}
	}
	if updated.CalendarID != "" && updated.CalendarID != MainCalendarID && s.pushMirrorHook != nil {
		if cal, cerr := s.store.GetCalendar(r.Context(), updated.CalendarID); cerr == nil && cal != nil && cal.MirrorToGoogle {
			if err := s.pushMirrorHook(r.Context(), updated, cal); err != nil {
				s.logger.Warn("google mirror push failed after update", "event_id", updated.ID, "err", err)
			}
		}
	}
	if onMain {
		s.broadcastEvent("calendar.event.updated", updated.ID)
	}
	s.enrichEventProvenance(r.Context(), updated)
	writeJSON(w, http.StatusOK, map[string]any{"event": updated})
}

func (s *Service) handleApproveEventForMain(w http.ResponseWriter, r *http.Request) {
	prof, _ := profileFromContext(r.Context())
	id := strings.TrimSpace(r.PathValue("id"))
	existing, err := s.store.GetEvent(r.Context(), id)
	if errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "event_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "get_event_failed"})
		return
	}

	var req struct {
		Approved bool `json:"approved"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json"})
		return
	}

	if req.Approved {
		now := s.nowFn()
		existing.ApprovedForMain = true
		existing.ApprovedByUserID = prof.UserID
		existing.ApprovedByName = profileDisplayName(prof)
		existing.ApprovedAt = &now
		updated, err := s.store.UpdateEvent(r.Context(), existing)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "approve_main_failed"})
			return
		}
		if s.pushEventHook != nil {
			if err := s.pushEventHook(r.Context(), updated); err != nil {
				s.logger.Warn("google calendar push failed after approve-main", "event_id", updated.ID, "err", err)
			}
		}
		s.broadcastEvent("calendar.event.updated", updated.ID)
		s.enrichEventProvenance(r.Context(), updated)
		writeJSON(w, http.StatusOK, map[string]any{"event": updated})
		return
	}

	// Removing from Main Shared Calendar: delete linked Google Calendar copy if present, keep collaborator event intact.
	if existing.MainGoogleEventID != "" && s.deleteEventHook != nil {
		if err := s.deleteEventHook(r.Context(), existing); err != nil {
			s.logger.Warn("google calendar delete failed after unapprove-main", "event_id", existing.ID, "err", err)
		}
	}
	existing.ApprovedForMain = false
	existing.ApprovedByUserID = ""
	existing.ApprovedByName = ""
	existing.ApprovedAt = nil
	existing.MainGoogleEventID = ""
	updated, err := s.store.UpdateEvent(r.Context(), existing)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "unapprove_main_failed"})
		return
	}
	s.broadcastEvent("calendar.event.updated", updated.ID)
	s.enrichEventProvenance(r.Context(), updated)
	writeJSON(w, http.StatusOK, map[string]any{"event": updated})
}

func (s *Service) handleDeleteEvent(w http.ResponseWriter, r *http.Request) {
	prof, _ := profileFromContext(r.Context())
	id := strings.TrimSpace(r.PathValue("id"))
	existing, err := s.store.GetEvent(r.Context(), id)
	if errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "event_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "get_event_failed"})
		return
	}
	_, acting := realAdminFromContext(r.Context())
	if prof.IsContributor() || acting {
		ownCal, cerr := s.ensureCollaboratorCalendar(r.Context(), prof)
		if cerr != nil || existing.CalendarID != ownCal.ID || existing.OwnerUserID != prof.UserID {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "forbidden"})
			return
		}
	} else if existing.CalendarID != "" && existing.CalendarID != MainCalendarID && !prof.IsAdmin() {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "cannot_delete_collaborator_calendar_event"})
		return
	}
	if err := s.store.DeleteEvent(r.Context(), id); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "delete_event_failed"})
		return
	}
	onMain := existing.CalendarID == "" || existing.CalendarID == MainCalendarID || existing.ApprovedForMain
	if s.deleteEventHook != nil && (existing.ExternalID != "" || existing.MainGoogleEventID != "") && onMain {
		if err := s.deleteEventHook(r.Context(), existing); err != nil {
			s.logger.Warn("google calendar delete failed", "event_id", existing.ID, "err", err)
		}
	}
	if s.deleteMirrorHook != nil && existing.GoogleMirrorEventID != "" {
		if err := s.deleteMirrorHook(r.Context(), existing); err != nil {
			s.logger.Warn("google mirror delete failed", "event_id", existing.ID, "err", err)
		}
	}
	if onMain {
		s.broadcastEvent("calendar.event.deleted", id)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func profileDisplayName(p *Profile) string {
	if p == nil {
		return ""
	}
	if name := strings.TrimSpace(p.DisplayName); name != "" {
		return name
	}
	return strings.TrimSpace(p.Email)
}

func (s *Service) enrichEventProvenance(ctx context.Context, ev *Event) {
	if ev == nil {
		return
	}
	slice := []Event{*ev}
	s.enrichEventsProvenance(ctx, slice)
	*ev = slice[0]
}

func (s *Service) enrichEventsProvenance(ctx context.Context, events []Event) {
	if len(events) == 0 {
		return
	}
	calNames := map[string]string{MainCalendarID: "Main Shared Calendar"}
	if cals, err := s.store.ListCalendars(ctx); err == nil {
		for _, c := range cals {
			if c.ID != "" && c.Name != "" {
				calNames[c.ID] = c.Name
			}
		}
	}
	profByID := map[string]Profile{}
	if profs, err := s.store.ListProfiles(ctx, ""); err == nil {
		for _, p := range profs {
			profByID[p.UserID] = p
		}
	}
	for i := range events {
		calID := events[i].CalendarID
		if calID == "" {
			calID = MainCalendarID
			events[i].CalendarID = MainCalendarID
		}
		if name, ok := calNames[calID]; ok {
			events[i].SourceCalendarName = name
		} else if calID == MainCalendarID {
			events[i].SourceCalendarName = "Main Shared Calendar"
		} else {
			events[i].SourceCalendarName = "Collaborator Calendar"
		}
		events[i].OnMainCalendar = calID == MainCalendarID || events[i].ApprovedForMain

		uid := events[i].CreatedByUserID
		if uid == "" {
			uid = events[i].CreatedBy
		}
		if uid == "" {
			uid = events[i].OwnerUserID
		}
		if uid != "" {
			events[i].CreatedByUserID = uid
		}
		if events[i].CreatedByName == "" || events[i].CreatedByEmail == "" {
			if p, ok := profByID[uid]; ok {
				if events[i].CreatedByName == "" {
					events[i].CreatedByName = profileDisplayName(&p)
				}
				if events[i].CreatedByEmail == "" {
					events[i].CreatedByEmail = p.Email
				}
			} else if strings.HasPrefix(uid, "guest:") {
				guestEmail := strings.TrimPrefix(uid, "guest:")
				if events[i].CreatedByEmail == "" {
					events[i].CreatedByEmail = guestEmail
				}
				if events[i].CreatedByName == "" {
					if gn, ok := events[i].Metadata["guest_name"].(string); ok && strings.TrimSpace(gn) != "" {
						events[i].CreatedByName = strings.TrimSpace(gn)
					} else {
						events[i].CreatedByName = guestEmail
					}
				}
			}
		}
		if events[i].CreatedByName == "" {
			switch events[i].Source {
			case SourceGoogle:
				events[i].CreatedByName = "Google Calendar Sync"
			case SourceM365Busy:
				if fn, ok := events[i].Metadata["ics_feed_name"].(string); ok && strings.TrimSpace(fn) != "" {
					events[i].CreatedByName = "ICS Feed (" + strings.TrimSpace(fn) + ")"
				} else {
					events[i].CreatedByName = "External ICS Feed"
				}
			case SourceBooking:
				events[i].CreatedByName = "Guest Booking"
			default:
				events[i].CreatedByName = "Household"
			}
		}
	}
}

func (s *Service) handleFreeSlots(w http.ResponseWriter, r *http.Request) {
	prof, _ := profileFromContext(r.Context())
	start, end := parseQueryRange(r, s.nowFn())
	duration := 30
	if raw := strings.TrimSpace(r.URL.Query().Get("duration")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 15 && n <= 240 {
			duration = n
		}
	}
	buffer := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("buffer")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 && n <= 120 {
			buffer = n
		}
	}
	tz := strings.TrimSpace(r.URL.Query().Get("tz"))
	if tz == "" && prof != nil {
		tz = prof.Timezone
	}
	events, err := s.listBookingBlockingEvents(r.Context(), start.Add(-24*time.Hour), end.Add(24*time.Hour))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "free_slots_failed"})
		return
	}
	slots := ComputeFreeSlots(events, start, end, duration, buffer, tz, DefaultAvailability(), s.nowFn())
	writeJSON(w, http.StatusOK, map[string]any{
		"slots":            slots,
		"duration_minutes": duration,
		"timezone":         tz,
	})
}

// listBookingBlockingEvents returns all events that should block Main availability & public bookings:
// Main Shared Calendar events (excluding feeds with blocks_booking=false), admin-approved collaborator
// events, and one-way imported events on user calendars where both calendar & feed have blocks_booking=true.
func (s *Service) listBookingBlockingEvents(ctx context.Context, start, end time.Time) ([]Event, error) {
	all, err := s.store.ListEvents(ctx, EventFilter{
		Start: start,
		End:   end,
	})
	if err != nil {
		return nil, err
	}
	calByID := map[string]Calendar{}
	if cals, err := s.store.ListCalendars(ctx); err == nil {
		for _, c := range cals {
			calByID[c.ID] = c
		}
	}
	feedByID := map[string]ICSFeed{}
	if feeds, err := s.store.ListICSFeeds(ctx); err == nil {
		for _, f := range feeds {
			feedByID[f.ID] = f
		}
	}

	out := make([]Event, 0, len(all))
	for _, ev := range all {
		// Respect feed-level blocks_booking toggle if this event came from an ICS feed.
		if ev.ICSFeedID != "" {
			if f, ok := feedByID[ev.ICSFeedID]; ok && !f.BlocksBooking {
				continue
			}
		}
		calID := ev.CalendarID
		if calID == "" {
			calID = MainCalendarID
		}
		if calID == MainCalendarID {
			if c, ok := calByID[calID]; ok && !c.BlocksBooking {
				continue
			}
			out = append(out, ev)
			continue
		}
		if ev.ApprovedForMain {
			out = append(out, ev)
			continue
		}
		// One-way imported events on a user's personal calendar block bookings when calendar.blocks_booking=true.
		if ev.ICSFeedID != "" || ev.Source == SourceM365Busy {
			if c, ok := calByID[calID]; !ok || c.BlocksBooking {
				out = append(out, ev)
			}
		}
	}
	return out, nil
}

func (s *Service) handleListTriage(w http.ResponseWriter, r *http.Request) {
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	items, err := s.store.ListTriageItems(r.Context(), status)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "list_triage_failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Service) handleApproveTriage(w http.ResponseWriter, r *http.Request) {
	prof, _ := profileFromContext(r.Context())
	id := strings.TrimSpace(r.PathValue("id"))
	item, ev, err := s.approveTriageItem(r.Context(), prof, id)
	if errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "triage_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "approve_triage_failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"item": item, "event": ev})
}

func (s *Service) approveTriageItem(ctx context.Context, prof *Profile, id string) (*TriageItem, *Event, error) {
	item, err := s.store.GetTriageItem(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	if item.Status == TriageStatusApproved && item.ApprovedEventID != "" {
		ev, _ := s.store.GetEvent(ctx, item.ApprovedEventID)
		return item, ev, nil
	}
	source := SourceAIEmail
	if item.Source == "screenshot" {
		source = SourceAIScreenshot
	}
	ev, err := s.createHouseholdEvent(ctx, prof, eventWriteRequest{
		Title:       item.Title,
		Description: item.Description,
		Location:    item.Location,
		StartAt:     item.StartAt.UTC().Format(time.RFC3339),
		EndAt:       item.EndAt.UTC().Format(time.RFC3339),
		AllDay:      item.AllDay,
		Timezone:    item.Timezone,
		Source:      source,
		Metadata: map[string]any{
			"triage_id":      item.ID,
			"source_subject": item.SourceSubject,
		},
	})
	if err != nil {
		return nil, nil, err
	}
	updated, err := s.store.UpdateTriageStatus(ctx, item.ID, TriageStatusApproved, ev.ID)
	if err != nil {
		return nil, ev, err
	}
	return updated, ev, nil
}

func (s *Service) handleDismissTriage(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	updated, err := s.store.UpdateTriageStatus(r.Context(), id, TriageStatusDismissed, "")
	if errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "triage_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "dismiss_triage_failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"item": updated})
}

func (s *Service) handleShareTargetFallback(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/import?shared=1", http.StatusSeeOther)
}

func (s *Service) broadcastEvent(eventType, entityID string) {
	if s.broker == nil {
		return
	}
	profiles, err := s.store.ListProfiles(context.Background(), "")
	if err != nil {
		return
	}
	evt := sse.Event{
		Type: eventType,
		Data: map[string]any{"id": entityID},
	}
	for _, p := range profiles {
		if p.Active && p.IsHousehold() {
			s.broker.Publish(p.UserID, evt)
		}
	}
}

func parseQueryRange(r *http.Request, now time.Time) (time.Time, time.Time) {
	start := now.AddDate(0, 0, -7).Truncate(24 * time.Hour)
	end := now.AddDate(0, 1, 7).Truncate(24 * time.Hour)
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
	if !end.After(start) {
		end = start.AddDate(0, 0, 30)
	}
	return start, end
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

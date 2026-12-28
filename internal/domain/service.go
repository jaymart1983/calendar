package domain

import (
	"context"
	"encoding/json"
	"errors"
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
	pushEventHook   func(ctx context.Context, ev *Event) error
	deleteEventHook func(ctx context.Context, ev *Event) error
	triggerSyncHook func(ctx context.Context) (map[string]any, error)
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
		mux.Handle("GET /api/calendar/events", s.requireHousehold(http.HandlerFunc(s.handleListEvents)))
		mux.Handle("POST /api/calendar/events", s.requireHousehold(http.HandlerFunc(s.handleCreateEvent)))
		mux.Handle("GET /api/calendar/events/{id}", s.requireHousehold(http.HandlerFunc(s.handleGetEvent)))
		mux.Handle("PATCH /api/calendar/events/{id}", s.requireHousehold(http.HandlerFunc(s.handleUpdateEvent)))
		mux.Handle("DELETE /api/calendar/events/{id}", s.requireHousehold(http.HandlerFunc(s.handleDeleteEvent)))
		mux.Handle("GET /api/calendar/free-slots", s.requireHousehold(http.HandlerFunc(s.handleFreeSlots)))
		mux.Handle("GET /api/calendar/triage", s.requireHousehold(http.HandlerFunc(s.handleListTriage)))
		mux.Handle("POST /api/calendar/triage/{id}/approve", s.requireHousehold(http.HandlerFunc(s.handleApproveTriage)))
		mux.Handle("POST /api/calendar/triage/{id}/dismiss", s.requireHousehold(http.HandlerFunc(s.handleDismissTriage)))

		// Server-side fallback for PWA share_target when Service Worker is not yet active.
		mux.HandleFunc("POST /share-target", s.handleShareTargetFallback)

		// PR #2: Admin Google Calendar/Gmail OAuth + sync & M365 ICS feeds.
		s.registerGoogleIntegrationRoutes(mux)
		s.registerICSFeedRoutes(mux)

		// PR #3: Public booking (/book/[slug]), scoped contributor portal & screenshot AI import.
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

func withProfile(ctx context.Context, p *Profile) context.Context {
	return context.WithValue(ctx, profileCtxKey{}, p)
}

func profileFromContext(ctx context.Context) (*Profile, bool) {
	p, ok := ctx.Value(profileCtxKey{}).(*Profile)
	return p, ok && p != nil
}

// requireHousehold enforces authenticated household admin or member access (blocks contributors with 403).
func (s *Service) requireHousehold(next http.Handler) http.Handler {
	return s.authSvc.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, _ := auth.UserFromContext(r.Context())
		p, err := s.ResolveProfile(r.Context(), u)
		if err != nil || !p.IsHousehold() {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "household_access_required"})
			return
		}
		next.ServeHTTP(w, r.WithContext(withProfile(r.Context(), p)))
	}))
}

// requireAdmin enforces authenticated household admin access (blocks members and contributors with 403).
func (s *Service) requireAdmin(next http.Handler) http.Handler {
	return s.authSvc.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, _ := auth.UserFromContext(r.Context())
		p, err := s.ResolveProfile(r.Context(), u)
		if err != nil || !p.IsAdmin() {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "admin_access_required"})
			return
		}
		next.ServeHTTP(w, r.WithContext(withProfile(r.Context(), p)))
	}))
}

// requireContributor enforces authenticated contributor (or household) access scoped to own contributor data.
func (s *Service) requireProfile(next http.Handler) http.Handler {
	return s.authSvc.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, _ := auth.UserFromContext(r.Context())
		p, err := s.ResolveProfile(r.Context(), u)
		if err != nil {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "profile_unavailable"})
			return
		}
		next.ServeHTTP(w, r.WithContext(withProfile(r.Context(), p)))
	}))
}

func (s *Service) handleMe(w http.ResponseWriter, r *http.Request) {
	u, _ := auth.UserFromContext(r.Context())
	p, err := s.ResolveProfile(r.Context(), u)
	if err != nil {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "profile_forbidden"})
		return
	}
	var pendingTriage int
	var pendingShifts int
	if p.IsHousehold() {
		if items, err := s.store.ListTriageItems(r.Context(), TriageStatusPending); err == nil {
			pendingTriage = len(items)
		}
	} else if p.IsContributor() {
		if shifts, err := s.store.ListShiftRequests(r.Context(), p.UserID); err == nil {
			for _, sr := range shifts {
				if sr.Status == ShiftStatusPending {
					pendingShifts++
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"profile":        p,
		"is_household":   p.IsHousehold(),
		"is_admin":       p.IsAdmin(),
		"is_contributor": p.IsContributor(),
		"pending_triage": pendingTriage,
		"pending_shifts": pendingShifts,
	})
}

func (s *Service) handleListEvents(w http.ResponseWriter, r *http.Request) {
	start, end := parseQueryRange(r, s.nowFn())
	source := strings.TrimSpace(r.URL.Query().Get("source"))
	raw, err := s.store.ListEvents(r.Context(), EventFilter{
		Start:  start,
		End:    end,
		Source: source,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "list_events_failed"})
		return
	}
	expanded := ExpandEventsInRange(raw, start, end)
	writeJSON(w, http.StatusOK, map[string]any{
		"events": expanded,
		"start":  start,
		"end":    end,
	})
}

func (s *Service) handleGetEvent(w http.ResponseWriter, r *http.Request) {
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
	writeJSON(w, http.StatusOK, map[string]any{"event": ev})
}

type eventWriteRequest struct {
	Title       string         `json:"title"`
	Description string         `json:"description"`
	Location    string         `json:"location"`
	StartAt     string         `json:"start_at"`
	EndAt       string         `json:"end_at"`
	AllDay      bool           `json:"all_day"`
	Timezone    string         `json:"timezone"`
	RRule       string         `json:"rrule"`
	Source      string         `json:"source"`
	Visibility  string         `json:"visibility"`
	Metadata    map[string]any `json:"metadata"`
}

func (s *Service) handleCreateEvent(w http.ResponseWriter, r *http.Request) {
	prof, _ := profileFromContext(r.Context())
	var req eventWriteRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json"})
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
	if rrule := strings.TrimSpace(req.RRule); rrule != "" {
		if _, err := parseRRule(rrule); err != nil {
			return nil, ErrInvalidInput
		}
	}
	ownerID := ""
	if prof != nil {
		ownerID = prof.UserID
	}
	created, err := s.store.CreateEvent(ctx, &Event{
		Title:       title,
		Description: strings.TrimSpace(req.Description),
		Location:    strings.TrimSpace(req.Location),
		StartAt:     startAt.UTC(),
		EndAt:       endAt.UTC(),
		AllDay:      req.AllDay,
		Timezone:    tz,
		RRule:       strings.TrimSpace(req.RRule),
		Source:      source,
		Visibility:  vis,
		OwnerUserID: ownerID,
		CreatedBy:   ownerID,
		Status:      EventStatusConfirmed,
		Metadata:    req.Metadata,
	})
	if err != nil {
		return nil, err
	}
	if s.pushEventHook != nil && created.Source != SourceGoogle {
		if err := s.pushEventHook(ctx, created); err != nil {
			s.logger.Warn("google calendar push failed after create", "event_id", created.ID, "err", err)
		}
	}
	s.broadcastEvent("calendar.event.created", created.ID)
	return created, nil
}

func (s *Service) handleUpdateEvent(w http.ResponseWriter, r *http.Request) {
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
	updated, err := s.store.UpdateEvent(r.Context(), existing)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "update_event_failed"})
		return
	}
	if s.pushEventHook != nil {
		if err := s.pushEventHook(r.Context(), updated); err != nil {
			s.logger.Warn("google calendar push failed after update", "event_id", updated.ID, "err", err)
		}
	}
	s.broadcastEvent("calendar.event.updated", updated.ID)
	writeJSON(w, http.StatusOK, map[string]any{"event": updated})
}

func (s *Service) handleDeleteEvent(w http.ResponseWriter, r *http.Request) {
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
	if err := s.store.DeleteEvent(r.Context(), id); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "delete_event_failed"})
		return
	}
	if s.deleteEventHook != nil && existing.ExternalID != "" {
		if err := s.deleteEventHook(r.Context(), existing); err != nil {
			s.logger.Warn("google calendar delete failed", "event_id", existing.ID, "err", err)
		}
	}
	s.broadcastEvent("calendar.event.deleted", id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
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
	events, err := s.store.ListEvents(r.Context(), EventFilter{Start: start.Add(-24 * time.Hour), End: end.Add(24 * time.Hour)})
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

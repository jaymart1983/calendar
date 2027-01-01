package domain

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/jaymart1983/homelab-ops/platform/pkg/ai"
	"github.com/jaymart1983/homelab-ops/platform/pkg/security"
)

const (
	defaultGoogleAuthBase     = "https://accounts.google.com/o/oauth2/v2/auth"
	defaultGoogleTokenURL     = "https://oauth2.googleapis.com/token"
	defaultGoogleUserInfoURL  = "https://openidconnect.googleapis.com/v1/userinfo"
	defaultGoogleCalendarBase = "https://www.googleapis.com/calendar/v3"
	defaultGmailAPIBase       = "https://gmail.googleapis.com/gmail/v1"
	defaultGeminiAPIBase      = "https://generativelanguage.googleapis.com/v1beta"
	googleIntegrationScopes   = "https://www.googleapis.com/auth/calendar https://www.googleapis.com/auth/gmail.readonly openid email"
)

// ExternalEndpoints holds external Google/Gemini API base URLs (overridable in unit tests).
type ExternalEndpoints struct {
	GoogleAuthURL     string
	GoogleTokenURL    string
	GoogleUserInfoURL string
	GoogleCalendarURL string
	GmailAPIURL       string
	GeminiAPIURL      string
}

func defaultEndpoints() ExternalEndpoints {
	return ExternalEndpoints{
		GoogleAuthURL:     defaultGoogleAuthBase,
		GoogleTokenURL:    defaultGoogleTokenURL,
		GoogleUserInfoURL: defaultGoogleUserInfoURL,
		GoogleCalendarURL: defaultGoogleCalendarBase,
		GmailAPIURL:       defaultGmailAPIBase,
		GeminiAPIURL:      defaultGeminiAPIBase,
	}
}

type googleOAuthState struct {
	UserID    string
	ReturnTo  string
	ExpiresAt time.Time
}

type googleOAuthStateStore struct {
	mu     sync.Mutex
	states map[string]googleOAuthState
}

func newGoogleOAuthStateStore() *googleOAuthStateStore {
	return &googleOAuthStateStore{states: make(map[string]googleOAuthState)}
}

func (st *googleOAuthStateStore) put(hash, userID, returnTo string, ttl time.Duration) {
	st.mu.Lock()
	defer st.mu.Unlock()
	now := time.Now().UTC()
	for k, v := range st.states {
		if now.After(v.ExpiresAt) {
			delete(st.states, k)
		}
	}
	st.states[hash] = googleOAuthState{UserID: userID, ReturnTo: returnTo, ExpiresAt: now.Add(ttl)}
}

func (st *googleOAuthStateStore) consume(hash string) (googleOAuthState, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	entry, ok := st.states[hash]
	if !ok {
		return googleOAuthState{}, false
	}
	delete(st.states, hash)
	if time.Now().UTC().After(entry.ExpiresAt) {
		return googleOAuthState{}, false
	}
	return entry, true
}

// SetEndpoints overrides external Google/Gemini URLs (for hermetic HTTP mock tests).
func (s *Service) SetEndpoints(ep ExternalEndpoints) {
	if ep.GoogleAuthURL != "" {
		s.endpoints.GoogleAuthURL = ep.GoogleAuthURL
	}
	if ep.GoogleTokenURL != "" {
		s.endpoints.GoogleTokenURL = ep.GoogleTokenURL
	}
	if ep.GoogleUserInfoURL != "" {
		s.endpoints.GoogleUserInfoURL = ep.GoogleUserInfoURL
	}
	if ep.GoogleCalendarURL != "" {
		s.endpoints.GoogleCalendarURL = strings.TrimRight(ep.GoogleCalendarURL, "/")
	}
	if ep.GmailAPIURL != "" {
		s.endpoints.GmailAPIURL = strings.TrimRight(ep.GmailAPIURL, "/")
	}
	if ep.GeminiAPIURL != "" {
		s.endpoints.GeminiAPIURL = strings.TrimRight(ep.GeminiAPIURL, "/")
	}
}

func (s *Service) registerGoogleIntegrationRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/integrations/google/start", s.requireAdmin(http.HandlerFunc(s.handleGoogleIntegrationStart)))
	mux.Handle("GET /api/integrations/google/callback", s.requireAdmin(http.HandlerFunc(s.handleGoogleIntegrationCallback)))
	mux.Handle("GET /api/integrations/google/status", s.requireHousehold(http.HandlerFunc(s.handleGoogleIntegrationStatus)))
	mux.Handle("GET /api/integrations/google/calendars", s.requireAdmin(http.HandlerFunc(s.handleListGoogleCalendars)))
	mux.Handle("POST /api/integrations/google/select", s.requireAdmin(http.HandlerFunc(s.handleSelectGoogleCalendar)))
	mux.Handle("PATCH /api/integrations/google/accounts/{id}", s.requireAdmin(http.HandlerFunc(s.handleUpdateGoogleAccount)))
	mux.Handle("DELETE /api/integrations/google/accounts/{id}", s.requireAdmin(http.HandlerFunc(s.handleDeleteGoogleAccount)))
	mux.Handle("POST /api/integrations/google/sync", s.requireHousehold(http.HandlerFunc(s.handleTriggerSync)))
	mux.Handle("DELETE /api/integrations/google", s.requireAdmin(http.HandlerFunc(s.handleDisconnectGoogle)))
	mux.Handle("POST /api/calendar/triage/scan", s.requireHousehold(http.HandlerFunc(s.handleScanGmailTriage)))
}

func (s *Service) googleIntegrationRedirectURI() string {
	return strings.TrimRight(s.cfg.PublicOrigin, "/") + "/api/integrations/google/callback"
}

func sanitizeGoogleReturnTo(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "/import") || strings.HasPrefix(raw, "/settings") {
		if !strings.HasPrefix(raw, "//") && !strings.ContainsAny(raw, "\r\n") {
			return raw
		}
	}
	return "/import?tab=gmail"
}

func appendQueryParam(basePath, key, val string) string {
	sep := "?"
	if strings.Contains(basePath, "?") {
		sep = "&"
	}
	return basePath + sep + url.QueryEscape(key) + "=" + url.QueryEscape(val)
}

func (s *Service) handleGoogleIntegrationStart(w http.ResponseWriter, r *http.Request) {
	prof, _ := profileFromContext(r.Context())
	if s.cfg.GoogleClientID == "" || s.cfg.GoogleClientSecret == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "google_oauth_not_configured"})
		return
	}
	state, err := security.RandomToken("gcal_", 24)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "state_generation_failed"})
		return
	}
	returnTo := sanitizeGoogleReturnTo(r.URL.Query().Get("return_to"))
	stateHash := security.HashToken(s.cfg.SessionKey, state)
	s.gOAuthStates.put(stateHash, prof.UserID, returnTo, 10*time.Minute)

	http.SetCookie(w, &http.Cookie{
		Name:     "calendar_gint_state",
		Value:    state,
		Path:     "/api/integrations/google/callback",
		HttpOnly: true,
		Secure:   strings.HasPrefix(s.cfg.PublicOrigin, "https://"),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   600,
	})

	q := url.Values{
		"client_id":              {s.cfg.GoogleClientID},
		"redirect_uri":           {s.googleIntegrationRedirectURI()},
		"response_type":          {"code"},
		"scope":                  {googleIntegrationScopes},
		"access_type":            {"offline"},
		"prompt":                 {"select_account consent"},
		"include_granted_scopes": {"true"},
		"state":                  {state},
	}
	http.Redirect(w, r, s.endpoints.GoogleAuthURL+"?"+q.Encode(), http.StatusFound)
}

func (s *Service) handleGoogleIntegrationCallback(w http.ResponseWriter, r *http.Request) {
	prof, _ := profileFromContext(r.Context())
	defaultReturn := "/import?tab=gmail"
	if errParam := strings.TrimSpace(r.URL.Query().Get("error")); errParam != "" {
		http.Redirect(w, r, appendQueryParam(defaultReturn, "google_error", errParam), http.StatusSeeOther)
		return
	}
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	state := strings.TrimSpace(r.URL.Query().Get("state"))
	cookie, err := r.Cookie("calendar_gint_state")
	if code == "" || state == "" || err != nil || cookie.Value != state {
		http.Redirect(w, r, appendQueryParam(defaultReturn, "google_error", "invalid_state"), http.StatusSeeOther)
		return
	}
	entry, ok := s.gOAuthStates.consume(security.HashToken(s.cfg.SessionKey, state))
	if !ok || entry.UserID != prof.UserID {
		http.Redirect(w, r, appendQueryParam(defaultReturn, "google_error", "state_expired"), http.StatusSeeOther)
		return
	}
	returnTo := sanitizeGoogleReturnTo(entry.ReturnTo)
	// Clear state cookie.
	http.SetCookie(w, &http.Cookie{
		Name:     "calendar_gint_state",
		Value:    "",
		Path:     "/api/integrations/google/callback",
		HttpOnly: true,
		MaxAge:   -1,
	})

	tok, err := s.exchangeGoogleCode(r.Context(), code)
	if err != nil {
		s.logger.Warn("google integration token exchange failed", "err", err)
		http.Redirect(w, r, appendQueryParam(returnTo, "google_error", "token_exchange_failed"), http.StatusSeeOther)
		return
	}
	encAccess, err := s.box.Encrypt(tok.AccessToken)
	if err != nil {
		http.Redirect(w, r, appendQueryParam(returnTo, "google_error", "encrypt_failed"), http.StatusSeeOther)
		return
	}
	encRefresh := ""
	if tok.RefreshToken != "" {
		encRefresh, err = s.box.Encrypt(tok.RefreshToken)
		if err != nil {
			http.Redirect(w, r, appendQueryParam(returnTo, "google_error", "encrypt_failed"), http.StatusSeeOther)
			return
		}
	}
	googleEmail := s.fetchGoogleUserEmail(r.Context(), tok.AccessToken)
	if googleEmail == "" {
		googleEmail = prof.Email
	}
	expiry := s.nowFn().Add(time.Duration(tok.ExpiresIn) * time.Second)

	// Check existing accounts: reconnect matching email in-place, or add as additional Google account.
	allAccounts, _ := s.store.ListGoogleIntegrations(r.Context())
	var existing *GoogleIntegration
	hasCalendarSync := false
	for i := range allAccounts {
		if allAccounts[i].SyncCalendar {
			hasCalendarSync = true
		}
		if strings.EqualFold(allAccounts[i].GoogleEmail, googleEmail) {
			cp := allAccounts[i]
			existing = &cp
		}
	}

	selectedID := "primary"
	selectedName := "Primary Calendar"
	syncMode := SyncModeBidirectional
	targetCalID := MainCalendarID
	syncCalendar := !hasCalendarSync
	// PR #9: Do NOT force Gmail scraping on a Sync Calendar account — strictly opt-in (default false).
	scrapeGmail := false
	existingID := ""
	if existing != nil {
		existingID = existing.ID
		if existing.SelectedCalendarID != "" {
			selectedID = existing.SelectedCalendarID
			selectedName = existing.SelectedCalendarName
		}
		if encRefresh == "" {
			encRefresh = existing.EncryptedRefreshToken
		}
		if existing.SyncMode != "" {
			syncMode = existing.SyncMode
		}
		if existing.TargetCalendarID != "" {
			targetCalID = existing.TargetCalendarID
		}
		syncCalendar = existing.SyncCalendar
		scrapeGmail = existing.ScrapeGmail
	} else if hasCalendarSync {
		syncMode = SyncModeOneWayImport
	}
	_, err = s.store.UpsertGoogleIntegration(r.Context(), &GoogleIntegration{
		ID:                    existingID,
		UserID:                prof.UserID,
		GoogleEmail:           googleEmail,
		EncryptedRefreshToken: encRefresh,
		EncryptedAccessToken:  encAccess,
		TokenExpiry:           &expiry,
		SelectedCalendarID:    selectedID,
		SelectedCalendarName:  selectedName,
		SyncMode:              syncMode,
		TargetCalendarID:      targetCalID,
		SyncCalendar:          syncCalendar,
		ScrapeGmail:           scrapeGmail,
		GmailEnabled:          scrapeGmail,
		NeedsReconnect:        false,
		LastError:             "",
	})
	if err != nil {
		http.Redirect(w, r, appendQueryParam(returnTo, "google_error", "save_failed"), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, appendQueryParam(returnTo, "google", "connected"), http.StatusSeeOther)
}

func (s *Service) handleGoogleIntegrationStatus(w http.ResponseWriter, r *http.Request) {
	accounts, err := s.store.ListGoogleIntegrations(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "status_failed"})
		return
	}
	if len(accounts) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{
			"connected":    false,
			"accounts":     []GoogleIntegration{},
			"redirect_uri": s.googleIntegrationRedirectURI(),
		})
		return
	}
	var calSyncAcct *GoogleIntegration
	for i := range accounts {
		if accounts[i].SyncCalendar {
			cp := accounts[i]
			calSyncAcct = &cp
			break
		}
	}
	primary := accounts[0]
	if calSyncAcct != nil {
		primary = *calSyncAcct
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"connected":             true,
		"accounts":              accounts,
		"integration":           primary,
		"calendar_sync_account": calSyncAcct,
		"redirect_uri":          s.googleIntegrationRedirectURI(),
	})
}

type GoogleCalendarSummary struct {
	ID         string `json:"id"`
	Summary    string `json:"summary"`
	Primary    bool   `json:"primary"`
	AccessRole string `json:"access_role"`
}

func (s *Service) handleListGoogleCalendars(w http.ResponseWriter, r *http.Request) {
	accountID := strings.TrimSpace(r.URL.Query().Get("account_id"))
	cals, err := s.ListGoogleCalendarsForAccount(r.Context(), accountID)
	if errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "google_not_connected"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"calendars": cals})
}

func (s *Service) handleUpdateGoogleAccount(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	g, err := s.store.GetGoogleIntegration(r.Context(), id)
	if errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "google_account_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "get_integration_failed"})
		return
	}
	var req struct {
		CalendarID       *string `json:"calendar_id"`
		CalendarName     *string `json:"calendar_name"`
		SyncMode         *string `json:"sync_mode"`
		TargetCalendarID *string `json:"target_calendar_id"`
		SyncCalendar     *bool   `json:"sync_calendar"`
		ScrapeGmail      *bool   `json:"scrape_gmail"`
		GmailEnabled     *bool   `json:"gmail_enabled"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json"})
		return
	}
	if req.CalendarID != nil && strings.TrimSpace(*req.CalendarID) != "" {
		cid := strings.TrimSpace(*req.CalendarID)
		if g.SelectedCalendarID != cid {
			g.SyncToken = ""
		}
		g.SelectedCalendarID = cid
		if req.CalendarName != nil {
			g.SelectedCalendarName = strings.TrimSpace(*req.CalendarName)
		}
	}
	if req.SyncMode != nil {
		sm := strings.TrimSpace(*req.SyncMode)
		if sm != SyncModeBidirectional && sm != SyncModeOneWayImport {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "sync_mode must be bidirectional_sync or one_way_import"})
			return
		}
		g.SyncMode = sm
	}
	if req.TargetCalendarID != nil && strings.TrimSpace(*req.TargetCalendarID) != "" {
		g.TargetCalendarID = strings.TrimSpace(*req.TargetCalendarID)
	}
	if req.SyncCalendar != nil {
		g.SyncCalendar = *req.SyncCalendar
	}
	if req.ScrapeGmail != nil {
		g.ScrapeGmail = *req.ScrapeGmail
		g.GmailEnabled = *req.ScrapeGmail
	} else if req.GmailEnabled != nil {
		g.ScrapeGmail = *req.GmailEnabled
		g.GmailEnabled = *req.GmailEnabled
	}

	// Ensure only one connected account drives the bidirectional Shared Google Calendar link at a time
	// (while allowing any number of one_way_import read-only Google calendar accounts).
	if g.SyncCalendar && (g.SyncMode == "" || g.SyncMode == SyncModeBidirectional) {
		g.SyncMode = SyncModeBidirectional
		if all, lerr := s.store.ListGoogleIntegrations(r.Context()); lerr == nil {
			for i := range all {
				if all[i].ID != g.ID && all[i].SyncCalendar && (all[i].SyncMode == "" || all[i].SyncMode == SyncModeBidirectional) {
					all[i].SyncCalendar = false
					_, _ = s.store.UpsertGoogleIntegration(r.Context(), &all[i])
				}
			}
		}
	}

	updated, err := s.store.UpsertGoogleIntegration(r.Context(), g)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "save_failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"account": updated, "integration": updated})
}

func (s *Service) handleDeleteGoogleAccount(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "account_id_required"})
		return
	}
	if err := s.store.DeleteGoogleIntegration(r.Context(), id); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "disconnect_failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Service) handleSelectGoogleCalendar(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AccountID    string `json:"account_id"`
		CalendarID   string `json:"calendar_id"`
		CalendarName string `json:"calendar_name"`
		SyncCalendar *bool  `json:"sync_calendar"`
		ScrapeGmail  *bool  `json:"scrape_gmail"`
		GmailEnabled *bool  `json:"gmail_enabled"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json"})
		return
	}
	var (
		g   *GoogleIntegration
		err error
	)
	if strings.TrimSpace(req.AccountID) != "" {
		g, err = s.store.GetGoogleIntegration(r.Context(), strings.TrimSpace(req.AccountID))
	} else {
		g, err = s.store.GetActiveGoogleIntegration(r.Context())
	}
	if errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "google_not_connected"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "get_integration_failed"})
		return
	}
	if strings.TrimSpace(req.CalendarID) != "" {
		if g.SelectedCalendarID != strings.TrimSpace(req.CalendarID) {
			g.SyncToken = ""
		}
		g.SelectedCalendarID = strings.TrimSpace(req.CalendarID)
		g.SelectedCalendarName = strings.TrimSpace(req.CalendarName)
		if req.SyncCalendar == nil {
			g.SyncCalendar = true
		}
	}
	if req.SyncCalendar != nil {
		g.SyncCalendar = *req.SyncCalendar
	}
	if req.ScrapeGmail != nil {
		g.ScrapeGmail = *req.ScrapeGmail
		g.GmailEnabled = *req.ScrapeGmail
	} else if req.GmailEnabled != nil {
		g.ScrapeGmail = *req.GmailEnabled
		g.GmailEnabled = *req.GmailEnabled
	}
	if g.SyncCalendar {
		if all, lerr := s.store.ListGoogleIntegrations(r.Context()); lerr == nil {
			for i := range all {
				if all[i].ID != g.ID && all[i].SyncCalendar {
					all[i].SyncCalendar = false
					_, _ = s.store.UpsertGoogleIntegration(r.Context(), &all[i])
				}
			}
		}
	}
	updated, err := s.store.UpsertGoogleIntegration(r.Context(), g)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "save_failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"account": updated, "integration": updated})
}

func (s *Service) handleDisconnectGoogle(w http.ResponseWriter, r *http.Request) {
	accountID := strings.TrimSpace(r.URL.Query().Get("account_id"))
	if err := s.store.DeleteGoogleIntegration(r.Context(), accountID); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "disconnect_failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Service) handleTriggerSync(w http.ResponseWriter, r *http.Request) {
	res, err := s.TriggerFullSync(r.Context())
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error(), "summary": res})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "summary": res})
}

func (s *Service) handleScanGmailTriage(w http.ResponseWriter, r *http.Request) {
	added, err := s.ScanGmailForScheduleItems(r.Context())
	if errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "google_not_connected"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "new_triage_items": added})
}

// TriggerFullSync runs Google Calendar sync, Gmail AI schedule scan, and M365 ICS feed mirroring.
func (s *Service) TriggerFullSync(ctx context.Context) (map[string]any, error) {
	summary := map[string]any{}
	var errs []string

	if pulled, err := s.SyncGoogleCalendar(ctx); err == nil {
		summary["google_pulled"] = pulled
	} else if !errors.Is(err, ErrNotFound) {
		summary["google_error"] = err.Error()
		errs = append(errs, "google: "+err.Error())
	}

	if added, err := s.ScanGmailForScheduleItems(ctx); err == nil {
		summary["gmail_triage_added"] = added
	} else if !errors.Is(err, ErrNotFound) {
		summary["gmail_error"] = err.Error()
		errs = append(errs, "gmail: "+err.Error())
	}

	if mirrored, err := s.SyncAllICSFeeds(ctx); err == nil {
		summary["ics_mirrored"] = mirrored
	} else {
		summary["ics_error"] = err.Error()
		errs = append(errs, "ics: "+err.Error())
	}

	if len(errs) > 0 {
		return summary, errors.New(strings.Join(errs, "; "))
	}
	return summary, nil
}

type googleTokenResp struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	TokenType    string `json:"token_type"`
}

func (s *Service) exchangeGoogleCode(ctx context.Context, code string) (*googleTokenResp, error) {
	form := url.Values{
		"client_id":     {s.cfg.GoogleClientID},
		"client_secret": {s.cfg.GoogleClientSecret},
		"code":          {code},
		"grant_type":    {"authorization_code"},
		"redirect_uri":  {s.googleIntegrationRedirectURI()},
	}
	return s.postGoogleToken(ctx, form)
}

func (s *Service) refreshGoogleToken(ctx context.Context, refreshToken string) (*googleTokenResp, error) {
	form := url.Values{
		"client_id":     {s.cfg.GoogleClientID},
		"client_secret": {s.cfg.GoogleClientSecret},
		"refresh_token": {refreshToken},
		"grant_type":    {"refresh_token"},
	}
	return s.postGoogleToken(ctx, form)
}

func (s *Service) postGoogleToken(ctx context.Context, form url.Values) (*googleTokenResp, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoints.GoogleTokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("google token endpoint returned HTTP %d", resp.StatusCode)
	}
	var out googleTokenResp
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out); err != nil {
		return nil, err
	}
	if out.AccessToken == "" {
		return nil, errors.New("empty access_token from google")
	}
	if out.ExpiresIn <= 0 {
		out.ExpiresIn = 3600
	}
	return &out, nil
}

func (s *Service) fetchGoogleUserEmail(ctx context.Context, accessToken string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.endpoints.GoogleUserInfoURL, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := s.httpClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		return ""
	}
	defer resp.Body.Close()
	var info struct {
		Email string `json:"email"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 32<<10)).Decode(&info)
	return strings.ToLower(strings.TrimSpace(info.Email))
}

func (s *Service) getCalendarSyncIntegration(ctx context.Context) (*GoogleIntegration, error) {
	accounts, err := s.store.ListGoogleIntegrations(ctx)
	if err != nil {
		return nil, err
	}
	for i := range accounts {
		if accounts[i].SyncCalendar && (accounts[i].SyncMode == "" || accounts[i].SyncMode == SyncModeBidirectional) {
			cp := accounts[i]
			return &cp, nil
		}
	}
	return nil, ErrNotFound
}

func (s *Service) getGoogleAccessToken(ctx context.Context) (*GoogleIntegration, string, error) {
	g, err := s.getCalendarSyncIntegration(ctx)
	if err != nil {
		return nil, "", err
	}
	return s.getGoogleAccessTokenFor(ctx, g)
}

func (s *Service) getGoogleAccessTokenFor(ctx context.Context, g *GoogleIntegration) (*GoogleIntegration, string, error) {
	if g == nil {
		return nil, "", ErrNotFound
	}
	now := s.nowFn()
	if g.EncryptedAccessToken != "" && g.TokenExpiry != nil && g.TokenExpiry.After(now.Add(2*time.Minute)) {
		tok, err := s.box.Decrypt(g.EncryptedAccessToken)
		if err == nil && tok != "" {
			return g, tok, nil
		}
	}
	if g.EncryptedRefreshToken == "" {
		g.NeedsReconnect = true
		g.LastError = "google refresh token missing; reconnect Google integration"
		_, _ = s.store.UpsertGoogleIntegration(ctx, g)
		return g, "", errors.New(g.LastError)
	}
	refreshPlain, err := s.box.Decrypt(g.EncryptedRefreshToken)
	if err != nil {
		g.NeedsReconnect = true
		g.LastError = fmt.Sprintf("decrypt refresh token: %v", err)
		_, _ = s.store.UpsertGoogleIntegration(ctx, g)
		return g, "", fmt.Errorf("decrypt refresh token: %w", err)
	}
	refreshed, err := s.refreshGoogleToken(ctx, refreshPlain)
	if err != nil {
		g.NeedsReconnect = true
		g.LastError = err.Error()
		_, _ = s.store.UpsertGoogleIntegration(ctx, g)
		return g, "", err
	}
	encAccess, err := s.box.Encrypt(refreshed.AccessToken)
	if err != nil {
		return g, "", err
	}
	exp := now.Add(time.Duration(refreshed.ExpiresIn) * time.Second)
	g.EncryptedAccessToken = encAccess
	g.TokenExpiry = &exp
	g.NeedsReconnect = false
	g.LastError = ""
	updated, _ := s.store.UpsertGoogleIntegration(ctx, g)
	if updated != nil {
		g = updated
	}
	return g, refreshed.AccessToken, nil
}

// ListGoogleCalendars lists calendars accessible to the active calendar-sync Google account.
func (s *Service) ListGoogleCalendars(ctx context.Context) ([]GoogleCalendarSummary, error) {
	return s.ListGoogleCalendarsForAccount(ctx, "")
}

// ListGoogleCalendarsForAccount lists Google calendars for a specific connected account (or active account if empty).
func (s *Service) ListGoogleCalendarsForAccount(ctx context.Context, accountID string) ([]GoogleCalendarSummary, error) {
	var (
		g   *GoogleIntegration
		err error
	)
	if strings.TrimSpace(accountID) != "" {
		g, err = s.store.GetGoogleIntegration(ctx, strings.TrimSpace(accountID))
	} else {
		g, err = s.store.GetActiveGoogleIntegration(ctx)
	}
	if err != nil {
		return nil, err
	}
	_, token, err := s.getGoogleAccessTokenFor(ctx, g)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.endpoints.GoogleCalendarURL+"/users/me/calendarList", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("google calendarList HTTP %d", resp.StatusCode)
	}
	var body struct {
		Items []struct {
			ID         string `json:"id"`
			Summary    string `json:"summary"`
			Primary    bool   `json:"primary"`
			AccessRole string `json:"accessRole"`
		} `json:"items"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 512<<10)).Decode(&body); err != nil {
		return nil, err
	}
	out := make([]GoogleCalendarSummary, 0, len(body.Items))
	for _, it := range body.Items {
		out = append(out, GoogleCalendarSummary{
			ID:         it.ID,
			Summary:    it.Summary,
			Primary:    it.Primary,
			AccessRole: it.AccessRole,
		})
	}
	return out, nil
}

type gcalEventPayload struct {
	ID          string `json:"id,omitempty"`
	ETag        string `json:"etag,omitempty"`
	Status      string `json:"status,omitempty"`
	Summary     string `json:"summary,omitempty"`
	Description string `json:"description,omitempty"`
	Location    string `json:"location,omitempty"`
	Recurrence  []string `json:"recurrence,omitempty"`
	Start       *struct {
		DateTime string `json:"dateTime,omitempty"`
		Date     string `json:"date,omitempty"`
		TimeZone string `json:"timeZone,omitempty"`
	} `json:"start,omitempty"`
	End *struct {
		DateTime string `json:"dateTime,omitempty"`
		Date     string `json:"date,omitempty"`
		TimeZone string `json:"timeZone,omitempty"`
	} `json:"end,omitempty"`
	ExtendedProperties *struct {
		Private map[string]string `json:"private,omitempty"`
	} `json:"extendedProperties,omitempty"`
}

// PushEventToGoogle creates or updates ev on the selected shared Google Calendar with loop-prevention metadata.
// Supports both native Main Shared Calendar events (external_id) and admin-approved collaborator events (main_google_event_id).
func (s *Service) PushEventToGoogle(ctx context.Context, ev *Event) error {
	if ev == nil {
		return nil
	}
	isCollaboratorApproved := ev.CalendarID != "" && ev.CalendarID != MainCalendarID && ev.ApprovedForMain
	isMainNative := ev.CalendarID == "" || ev.CalendarID == MainCalendarID
	if !isMainNative && !isCollaboratorApproved {
		return nil
	}
	g, token, err := s.getGoogleAccessToken(ctx)
	if errors.Is(err, ErrNotFound) || g == nil || !g.SyncCalendar || g.SelectedCalendarID == "" {
		return nil
	}
	if err != nil {
		return err
	}
	payload := map[string]any{
		"summary":     ev.Title,
		"description": ev.Description,
		"location":    ev.Location,
		"extendedProperties": map[string]any{
			"private": map[string]string{
				"calendarAppEventId": ev.ID,
				"calendarAppManaged": "1",
				"calendarAppSource":  ev.Source,
			},
		},
	}
	if ev.AllDay {
		payload["start"] = map[string]string{"date": ev.StartAt.UTC().Format("2006-01-02")}
		payload["end"] = map[string]string{"date": ev.EndAt.UTC().Format("2006-01-02")}
	} else {
		payload["start"] = map[string]string{"dateTime": ev.StartAt.UTC().Format(time.RFC3339), "timeZone": ev.Timezone}
		payload["end"] = map[string]string{"dateTime": ev.EndAt.UTC().Format(time.RFC3339), "timeZone": ev.Timezone}
	}
	if strings.TrimSpace(ev.RRule) != "" {
		rr := strings.TrimSpace(ev.RRule)
		if !strings.HasPrefix(strings.ToUpper(rr), "RRULE:") {
			rr = "RRULE:" + rr
		}
		payload["recurrence"] = []string{rr}
	}
	rawBody, _ := json.Marshal(payload)

	targetGoogleID := ev.ExternalID
	if isCollaboratorApproved {
		targetGoogleID = ev.MainGoogleEventID
	}

	calEsc := url.PathEscape(g.SelectedCalendarID)
	method := http.MethodPost
	endpoint := fmt.Sprintf("%s/calendars/%s/events", s.endpoints.GoogleCalendarURL, calEsc)
	if targetGoogleID != "" && (ev.ExternalCalendarID == "" || ev.ExternalCalendarID == g.SelectedCalendarID) {
		method = http.MethodPatch
		endpoint = fmt.Sprintf("%s/calendars/%s/events/%s", s.endpoints.GoogleCalendarURL, calEsc, url.PathEscape(targetGoogleID))
	}

	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(rawBody))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("google push event HTTP %d", resp.StatusCode)
	}
	var created gcalEventPayload
	if err := json.NewDecoder(io.LimitReader(resp.Body, 128<<10)).Decode(&created); err == nil && created.ID != "" {
		if isCollaboratorApproved {
			ev.MainGoogleEventID = created.ID
		} else {
			ev.ExternalID = created.ID
		}
		ev.ExternalETag = created.ETag
		ev.ExternalCalendarID = g.SelectedCalendarID
		_, _ = s.store.UpdateEvent(ctx, ev)
	}
	return nil
}

// DeleteEventFromGoogle removes an event from the shared Google Calendar by external_id or main_google_event_id.
func (s *Service) DeleteEventFromGoogle(ctx context.Context, ev *Event) error {
	if ev == nil {
		return nil
	}
	targetGoogleID := ev.ExternalID
	if ev.CalendarID != "" && ev.CalendarID != MainCalendarID && ev.MainGoogleEventID != "" {
		targetGoogleID = ev.MainGoogleEventID
	}
	if targetGoogleID == "" {
		return nil
	}
	g, token, err := s.getGoogleAccessToken(ctx)
	if errors.Is(err, ErrNotFound) || g == nil || !g.SyncCalendar || g.SelectedCalendarID == "" {
		return nil
	}
	if err != nil {
		return err
	}
	calID := ev.ExternalCalendarID
	if calID == "" {
		calID = g.SelectedCalendarID
	}
	endpoint := fmt.Sprintf("%s/calendars/%s/events/%s", s.endpoints.GoogleCalendarURL, url.PathEscape(calID), url.PathEscape(targetGoogleID))
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusGone {
		return fmt.Errorf("google delete event HTTP %d", resp.StatusCode)
	}
	return nil
}

// EnsureUserGoogleSubCalendar guarantees a dedicated secondary Google Calendar exists inside
// the linked Sync Google Account for cal (e.g. "<User Name> (Calendar)"), auto-provisioning via
// POST /calendar/v3/calendars when google_mirror_calendar_id is empty.
func (s *Service) EnsureUserGoogleSubCalendar(ctx context.Context, cal *Calendar) (string, error) {
	if cal == nil || cal.Kind == CalendarKindMain {
		return "", ErrInvalidInput
	}
	if strings.TrimSpace(cal.GoogleMirrorCalendarID) != "" {
		return cal.GoogleMirrorCalendarID, nil
	}
	g, token, err := s.getGoogleAccessToken(ctx)
	if err != nil {
		return "", err
	}
	if g == nil || !g.SyncCalendar {
		return "", ErrNotFound
	}
	summary := strings.TrimSpace(cal.GoogleMirrorCalendarName)
	if summary == "" {
		baseName := strings.TrimSuffix(strings.TrimSpace(cal.Name), "'s Calendar")
		if baseName == "" {
			baseName = "User"
		}
		summary = baseName + " (Calendar)"
	}
	tz := "America/Chicago"
	if cal.OwnerUserID != "" {
		if prof, perr := s.store.GetProfileByUserID(ctx, cal.OwnerUserID); perr == nil && prof != nil && prof.Timezone != "" {
			tz = prof.Timezone
		}
	}
	rawBody, _ := json.Marshal(map[string]any{
		"summary":  summary,
		"timeZone": tz,
	})
	endpoint := s.endpoints.GoogleCalendarURL + "/calendars"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("google create sub-calendar HTTP %d", resp.StatusCode)
	}
	var created struct {
		ID      string `json:"id"`
		Summary string `json:"summary"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&created); err != nil {
		return "", err
	}
	if strings.TrimSpace(created.ID) == "" {
		return "", errors.New("google create sub-calendar returned empty id")
	}
	cal.GoogleMirrorCalendarID = created.ID
	if created.Summary != "" {
		cal.GoogleMirrorCalendarName = created.Summary
	} else {
		cal.GoogleMirrorCalendarName = summary
	}
	_, _ = s.store.UpsertCalendar(ctx, cal)
	return created.ID, nil
}

// PushEventToGoogleMirror pushes or updates an event inside a user's dedicated secondary Google
// sub-calendar (inside the Sync Google Account), strictly separate from Main Shared Calendar,
// respecting privacy_mode (busy_only vs full_title).
func (s *Service) PushEventToGoogleMirror(ctx context.Context, ev *Event, cal *Calendar) error {
	if ev == nil || cal == nil || cal.Kind == CalendarKindMain || !cal.MirrorToGoogle {
		return nil
	}
	g, token, err := s.getGoogleAccessToken(ctx)
	if errors.Is(err, ErrNotFound) || g == nil || !g.SyncCalendar {
		return nil
	}
	if err != nil {
		return err
	}
	mirrorCalID, err := s.EnsureUserGoogleSubCalendar(ctx, cal)
	if err != nil || mirrorCalID == "" {
		return err
	}

	title := ev.Title
	desc := ev.Description
	loc := ev.Location
	if cal.PrivacyMode == PrivacyModeBusyOnly || ev.Visibility == VisibilityBusyOnly {
		if ev.Visibility == VisibilityBusyOnly && strings.TrimSpace(ev.Title) != "" {
			title = ev.Title
		} else {
			title = "Busy — " + cal.Name
		}
		desc = ""
		loc = ""
	}
	payload := map[string]any{
		"summary":     title,
		"description": desc,
		"location":    loc,
		"extendedProperties": map[string]any{
			"private": map[string]string{
				"calendarAppEventId": ev.ID,
				"calendarAppManaged": "1",
				"calendarAppMirror":  cal.ID,
			},
		},
	}
	if ev.AllDay {
		payload["start"] = map[string]string{"date": ev.StartAt.UTC().Format("2006-01-02")}
		payload["end"] = map[string]string{"date": ev.EndAt.UTC().Format("2006-01-02")}
	} else {
		payload["start"] = map[string]string{"dateTime": ev.StartAt.UTC().Format(time.RFC3339), "timeZone": ev.Timezone}
		payload["end"] = map[string]string{"dateTime": ev.EndAt.UTC().Format(time.RFC3339), "timeZone": ev.Timezone}
	}
	if strings.TrimSpace(ev.RRule) != "" {
		rr := strings.TrimSpace(ev.RRule)
		if !strings.HasPrefix(strings.ToUpper(rr), "RRULE:") {
			rr = "RRULE:" + rr
		}
		payload["recurrence"] = []string{rr}
	}
	rawBody, _ := json.Marshal(payload)

	calEsc := url.PathEscape(mirrorCalID)
	method := http.MethodPost
	endpoint := fmt.Sprintf("%s/calendars/%s/events", s.endpoints.GoogleCalendarURL, calEsc)
	if ev.GoogleMirrorEventID != "" && (ev.GoogleMirrorCalendarID == "" || ev.GoogleMirrorCalendarID == mirrorCalID) {
		method = http.MethodPatch
		endpoint = fmt.Sprintf("%s/calendars/%s/events/%s", s.endpoints.GoogleCalendarURL, calEsc, url.PathEscape(ev.GoogleMirrorEventID))
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(rawBody))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("google mirror push HTTP %d", resp.StatusCode)
	}
	var created gcalEventPayload
	if err := json.NewDecoder(io.LimitReader(resp.Body, 128<<10)).Decode(&created); err == nil && created.ID != "" {
		ev.GoogleMirrorEventID = created.ID
		ev.GoogleMirrorCalendarID = mirrorCalID
		_, _ = s.store.UpdateEvent(ctx, ev)
	}
	return nil
}

// DeleteEventFromGoogleMirror removes a mirrored event from a user's dedicated secondary Google sub-calendar.
func (s *Service) DeleteEventFromGoogleMirror(ctx context.Context, ev *Event) error {
	if ev == nil || ev.GoogleMirrorEventID == "" || ev.GoogleMirrorCalendarID == "" {
		return nil
	}
	g, token, err := s.getGoogleAccessToken(ctx)
	if errors.Is(err, ErrNotFound) || g == nil || !g.SyncCalendar {
		return nil
	}
	if err != nil {
		return err
	}
	endpoint := fmt.Sprintf("%s/calendars/%s/events/%s", s.endpoints.GoogleCalendarURL, url.PathEscape(ev.GoogleMirrorCalendarID), url.PathEscape(ev.GoogleMirrorEventID))
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusGone {
		return fmt.Errorf("google mirror delete HTTP %d", resp.StatusCode)
	}
	return nil
}

// SyncGoogleCalendar pulls events from the bidirectional Sync Google Calendar AND any
// one-way read-only Google Import Calendars (which NEVER write back to their source Google calendar).
func (s *Service) SyncGoogleCalendar(ctx context.Context) (int, error) {
	accounts, err := s.store.ListGoogleIntegrations(ctx)
	if err != nil {
		return 0, err
	}
	totalSynced := 0
	foundAny := false
	var firstErr error
	for i := range accounts {
		acct := accounts[i]
		if !acct.SyncCalendar || acct.SelectedCalendarID == "" {
			continue
		}
		foundAny = true
		n, serr := s.syncSingleGoogleCalendarAccount(ctx, &acct)
		if serr != nil {
			if firstErr == nil {
				firstErr = serr
			}
			continue
		}
		totalSynced += n
	}
	if !foundAny {
		return 0, ErrNotFound
	}
	if totalSynced == 0 && firstErr != nil {
		return 0, firstErr
	}
	return totalSynced, nil
}

func (s *Service) syncSingleGoogleCalendarAccount(ctx context.Context, acct *GoogleIntegration) (int, error) {
	g, token, err := s.getGoogleAccessTokenFor(ctx, acct)
	if err != nil {
		return 0, err
	}
	if g.SelectedCalendarID == "" {
		return 0, errors.New("no google calendar selected")
	}
	isOneWayImport := g.SyncMode == SyncModeOneWayImport
	targetCalID := MainCalendarID
	if isOneWayImport && strings.TrimSpace(g.TargetCalendarID) != "" {
		targetCalID = strings.TrimSpace(g.TargetCalendarID)
	}
	var targetCal *Calendar
	if targetCalID != MainCalendarID {
		targetCal, _ = s.store.GetCalendar(ctx, targetCalID)
	}

	now := s.nowFn()
	q := url.Values{
		"maxResults": {"250"},
		"timeMin":    {now.AddDate(0, 0, -14).Format(time.RFC3339)},
		"timeMax":    {now.AddDate(0, 0, 90).Format(time.RFC3339)},
	}
	endpoint := fmt.Sprintf("%s/calendars/%s/events?%s", s.endpoints.GoogleCalendarURL, url.PathEscape(g.SelectedCalendarID), q.Encode())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := s.httpClient.Do(req)
	if err != nil {
		g.LastError = err.Error()
		_, _ = s.store.UpsertGoogleIntegration(ctx, g)
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		g.LastError = fmt.Sprintf("calendar events HTTP %d", resp.StatusCode)
		_, _ = s.store.UpsertGoogleIntegration(ctx, g)
		return 0, fmt.Errorf("google calendar events HTTP %d", resp.StatusCode)
	}
	var listResp struct {
		Items         []gcalEventPayload `json:"items"`
		NextSyncToken string             `json:"nextSyncToken"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&listResp); err != nil {
		return 0, err
	}

	synced := 0
	for _, item := range listResp.Items {
		if item.ID == "" {
			continue
		}
		var existing *Event
		if item.ExtendedProperties != nil && item.ExtendedProperties.Private != nil {
			if localID := item.ExtendedProperties.Private["calendarAppEventId"]; localID != "" {
				if ev, err := s.store.GetEvent(ctx, localID); err == nil {
					existing = ev
				}
			}
		}
		if existing == nil {
			if ev, err := s.store.GetEventByExternalID(ctx, g.SelectedCalendarID, item.ID); err == nil {
				existing = ev
			}
		}

		// Loop prevention: skip unchanged events we already synced/pushed.
		if existing != nil && existing.ExternalETag != "" && existing.ExternalETag == item.ETag && item.Status != "cancelled" {
			continue
		}

		if item.Status == "cancelled" {
			if existing != nil {
				_ = s.store.DeleteEvent(ctx, existing.ID)
				synced++
			}
			continue
		}

		startAt, endAt, allDay, tz, ok := parseGoogleEventTimes(item)
		if !ok {
			continue
		}
		rrule := ""
		for _, rec := range item.Recurrence {
			if strings.HasPrefix(strings.ToUpper(rec), "RRULE:") {
				rrule = strings.TrimPrefix(strings.TrimPrefix(rec, "RRULE:"), "rrule:")
				break
			}
		}
		title := strings.TrimSpace(item.Summary)
		if title == "" {
			title = "(Untitled Google Event)"
		}

		if existing != nil {
			existing.Title = title
			existing.Description = item.Description
			existing.Location = item.Location
			existing.StartAt = startAt
			existing.EndAt = endAt
			existing.AllDay = allDay
			if tz != "" {
				existing.Timezone = tz
			}
			existing.RRule = rrule
			if existing.CalendarID != MainCalendarID && existing.ApprovedForMain {
				existing.MainGoogleEventID = item.ID
			} else {
				existing.ExternalID = item.ID
			}
			existing.ExternalETag = item.ETag
			existing.ExternalCalendarID = g.SelectedCalendarID
			_, _ = s.store.UpdateEvent(ctx, existing)
		} else {
			creatorName := "Google Calendar"
			if g.GoogleEmail != "" {
				creatorName = g.GoogleEmail
			}
			ownerUID := g.UserID
			if targetCal != nil && targetCal.OwnerUserID != "" {
				ownerUID = targetCal.OwnerUserID
			}
			createdEv, cerr := s.store.CreateEvent(ctx, &Event{
				CalendarID:         targetCalID,
				Title:              title,
				Description:        item.Description,
				Location:           item.Location,
				StartAt:            startAt,
				EndAt:              endAt,
				AllDay:             allDay,
				Timezone:           tz,
				RRule:              rrule,
				Source:             SourceGoogle,
				Visibility:         VisibilityHousehold,
				ShareVisibility:    ShareVisibilityInherit,
				ExternalID:         item.ID,
				ExternalETag:       item.ETag,
				ExternalCalendarID: g.SelectedCalendarID,
				OwnerUserID:        ownerUID,
				CreatedBy:          g.UserID,
				CreatedByUserID:    g.UserID,
				CreatedByName:      creatorName,
				CreatedByEmail:     g.GoogleEmail,
				Status:             EventStatusConfirmed,
			})
			// If this is a one-way Google Import Calendar scoped to a user's personal calendar,
			// mirror into THAT user's dedicated sub-calendar inside the Sync Google Account!
			if cerr == nil && createdEv != nil && isOneWayImport && targetCal != nil && targetCal.MirrorToGoogle && s.pushMirrorHook != nil {
				_ = s.pushMirrorHook(ctx, createdEv, targetCal)
			}
		}
		synced++
	}

	g.LastSyncAt = &now
	if listResp.NextSyncToken != "" {
		g.SyncToken = listResp.NextSyncToken
	}
	g.LastError = ""
	_, _ = s.store.UpsertGoogleIntegration(ctx, g)
	s.broadcastEvent("calendar.google.synced", g.SelectedCalendarID)
	return synced, nil
}

func parseGoogleEventTimes(item gcalEventPayload) (time.Time, time.Time, bool, string, bool) {
	if item.Start == nil || item.End == nil {
		return time.Time{}, time.Time{}, false, "", false
	}
	tz := item.Start.TimeZone
	if tz == "" {
		tz = "America/Chicago"
	}
	if item.Start.Date != "" {
		st, err1 := time.Parse("2006-01-02", item.Start.Date)
		en, err2 := time.Parse("2006-01-02", item.End.Date)
		if err1 != nil {
			return time.Time{}, time.Time{}, false, "", false
		}
		if err2 != nil || !en.After(st) {
			en = st.Add(24 * time.Hour)
		}
		return st.UTC(), en.UTC(), true, tz, true
	}
	st, err1 := time.Parse(time.RFC3339, item.Start.DateTime)
	en, err2 := time.Parse(time.RFC3339, item.End.DateTime)
	if err1 != nil {
		return time.Time{}, time.Time{}, false, "", false
	}
	if err2 != nil || en.Before(st) {
		en = st.Add(time.Hour)
	}
	return st.UTC(), en.UTC(), false, tz, true
}

// --- Gmail AI Schedule Monitor (Gemini Extraction -> calendar.ai_triage_items) ---

type extractedEventCandidate struct {
	Title       string  `json:"title"`
	StartAt     string  `json:"start_at"`
	EndAt       string  `json:"end_at"`
	AllDay      bool    `json:"all_day"`
	Location    string  `json:"location"`
	Description string  `json:"description"`
	Confidence  float64 `json:"confidence"`
}

func (s *Service) aiConfig() ai.Config {
	cfg := ai.FromPlatformConfig(s.cfg)
	if cfg.AppSlug == "" {
		cfg.AppSlug = "calendar"
	}
	if strings.TrimSpace(s.endpoints.GeminiAPIURL) != "" {
		cfg.GeminiBaseURL = s.endpoints.GeminiAPIURL
	}
	cfg.HTTPClient = s.httpClient
	return cfg
}

func (s *Service) aiConfigured() bool {
	if s.aiConfig().IsConfigured() {
		return true
	}
	return ai.IsConfigured(s.cfg.GeminiAPIKey)
}

// ScanGmailForScheduleItems polls recent Gmail messages across ALL connected Google accounts
// with scrape_gmail=true, uses pkg/ai (AI_PROVIDER=agy with automatic Gemini fallback) to extract
// candidate events, checks household conflicts, and writes new items to calendar.ai_triage_items.
func (s *Service) ScanGmailForScheduleItems(ctx context.Context) (int, error) {
	accounts, err := s.store.ListGoogleIntegrations(ctx)
	if err != nil {
		return 0, err
	}
	if len(accounts) == 0 {
		return 0, ErrNotFound
	}
	if !s.aiConfigured() {
		return 0, nil
	}

	existingTriage, _ := s.store.ListTriageItems(ctx, "")
	seenRefs := make(map[string]bool, len(existingTriage))
	for _, it := range existingTriage {
		if it.SourceRef != "" {
			seenRefs[it.Source+":"+it.SourceRef] = true
		}
	}

	allEvents, _ := s.store.ListEvents(ctx, EventFilter{CalendarID: MainCalendarID, IncludeApprovedMain: true})

	totalAdded := 0
	var firstErr error
	for i := range accounts {
		acct := accounts[i]
		if !acct.ScrapeGmail {
			continue
		}
		g, token, tokErr := s.getGoogleAccessTokenFor(ctx, &acct)
		if tokErr != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("%s: %w", acct.GoogleEmail, tokErr)
			}
			continue
		}
		added, scanErr := s.scanSingleGmailAccount(ctx, g, token, allEvents, seenRefs)
		if scanErr != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("%s: %w", g.GoogleEmail, scanErr)
			}
			continue
		}
		totalAdded += added
	}

	if totalAdded > 0 {
		s.broadcastEvent("calendar.triage.added", fmt.Sprintf("%d", totalAdded))
	}
	if totalAdded == 0 && firstErr != nil {
		return 0, firstErr
	}
	return totalAdded, nil
}

func (s *Service) scanSingleGmailAccount(ctx context.Context, g *GoogleIntegration, token string, allEvents []Event, seenRefs map[string]bool) (int, error) {
	listURL := s.endpoints.GmailAPIURL + "/users/me/messages?q=" + url.QueryEscape("newer_than:7d") + "&maxResults=15"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, listURL, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		g.NeedsReconnect = true
		g.LastError = "gmail unauthorized; reconnect Google account"
		_, _ = s.store.UpsertGoogleIntegration(ctx, g)
		return 0, fmt.Errorf("gmail list messages HTTP %d", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("gmail list messages HTTP %d", resp.StatusCode)
	}
	var listBody struct {
		Messages []struct {
			ID string `json:"id"`
		} `json:"messages"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 512<<10)).Decode(&listBody); err != nil {
		return 0, err
	}

	tz := "America/Chicago"
	if prof, err := s.store.GetProfileByUserID(ctx, g.UserID); err == nil && prof.Timezone != "" {
		tz = prof.Timezone
	}

	added := 0
	for _, m := range listBody.Messages {
		if m.ID == "" {
			continue
		}
		ref := "gmail:" + g.GoogleEmail + ":" + m.ID
		legacyRef := "gmail:" + m.ID
		if seenRefs["gmail:"+ref] || seenRefs["gmail:"+legacyRef] {
			continue
		}
		subject, snippet, bodyText, err := s.fetchGmailMessage(ctx, token, m.ID)
		if err != nil {
			continue
		}
		candidates, err := s.extractEventsWithGeminiText(ctx, g.UserID, subject, snippet, bodyText, tz)
		if err != nil {
			s.logger.Warn("gemini gmail extraction failed", "msg_id", m.ID, "err", err)
			continue
		}
		for idx, c := range candidates {
			if strings.TrimSpace(c.Title) == "" || c.Confidence < 0.45 {
				continue
			}
			startAt, err1 := time.Parse(time.RFC3339, strings.TrimSpace(c.StartAt))
			endAt, err2 := time.Parse(time.RFC3339, strings.TrimSpace(c.EndAt))
			if err1 != nil {
				continue
			}
			if err2 != nil || endAt.Before(startAt) {
				endAt = startAt.Add(time.Hour)
			}
			itemRef := ref
			if idx > 0 {
				itemRef = fmt.Sprintf("%s#%d", ref, idx)
			}
			conflictWarn := formatConflictWarning(FindConflictsForInterval(allEvents, startAt.UTC(), endAt.UTC()))
			subWithAcct := subject
			if g.GoogleEmail != "" && subject != "" {
				subWithAcct = fmt.Sprintf("[%s] %s", g.GoogleEmail, subject)
			} else if g.GoogleEmail != "" {
				subWithAcct = "[" + g.GoogleEmail + "]"
			}
			_, err := s.store.UpsertTriageItem(ctx, &TriageItem{
				Source:          "gmail",
				SourceRef:       itemRef,
				SourceSubject:   subWithAcct,
				SourceSnippet:   snippet,
				Title:           strings.TrimSpace(c.Title),
				Description:     strings.TrimSpace(c.Description),
				Location:        strings.TrimSpace(c.Location),
				StartAt:         startAt.UTC(),
				EndAt:           endAt.UTC(),
				AllDay:          c.AllDay,
				Timezone:        tz,
				Confidence:      c.Confidence,
				ConflictWarning: conflictWarn,
				Status:          TriageStatusPending,
				CreatedBy:       g.UserID,
			})
			if err == nil {
				seenRefs["gmail:"+itemRef] = true
				added++
			}
		}
	}

	now := s.nowFn()
	g.GmailLastCheckedAt = &now
	g.NeedsReconnect = false
	_, _ = s.store.UpsertGoogleIntegration(ctx, g)
	return added, nil
}

func (s *Service) fetchGmailMessage(ctx context.Context, token, msgID string) (string, string, string, error) {
	endpoint := fmt.Sprintf("%s/users/me/messages/%s?format=full", s.endpoints.GmailAPIURL, url.PathEscape(msgID))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", "", "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return "", "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", "", fmt.Errorf("gmail get message HTTP %d", resp.StatusCode)
	}
	var msg struct {
		Snippet string `json:"snippet"`
		Payload struct {
			Headers []struct {
				Name  string `json:"name"`
				Value string `json:"value"`
			} `json:"headers"`
			Body struct {
				Data string `json:"data"`
			} `json:"body"`
			Parts []struct {
				MimeType string `json:"mimeType"`
				Body     struct {
					Data string `json:"data"`
				} `json:"body"`
			} `json:"parts"`
		} `json:"payload"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 512<<10)).Decode(&msg); err != nil {
		return "", "", "", err
	}
	subject := ""
	for _, h := range msg.Payload.Headers {
		if strings.EqualFold(h.Name, "Subject") {
			subject = h.Value
			break
		}
	}
	bodyText := decodeGmailBase64(msg.Payload.Body.Data)
	for _, p := range msg.Payload.Parts {
		if strings.HasPrefix(strings.ToLower(p.MimeType), "text/plain") {
			if decoded := decodeGmailBase64(p.Body.Data); decoded != "" {
				bodyText = decoded
				break
			}
		}
	}
	if len(bodyText) > 4000 {
		bodyText = bodyText[:4000]
	}
	return subject, msg.Snippet, bodyText, nil
}

func decodeGmailBase64(raw string) string {
	if raw == "" {
		return ""
	}
	if b, err := base64.RawURLEncoding.DecodeString(raw); err == nil {
		return string(b)
	}
	if b, err := base64.URLEncoding.DecodeString(raw); err == nil {
		return string(b)
	}
	return ""
}

func (s *Service) extractEventsWithGeminiText(ctx context.Context, userID, subject, snippet, bodyText, tz string) ([]extractedEventCandidate, error) {
	model := strings.TrimSpace(s.cfg.GeminiModel)
	if model == "" {
		model = "gemini-2.5-flash"
	}
	prompt := fmt.Sprintf(
		"Extract concrete calendar events (appointments, school events, flights, practices, invitations) from this email. "+
			"Return ONLY a JSON array of objects with fields: title, start_at (RFC3339), end_at (RFC3339), all_day (bool), location, description, confidence (0.0 to 1.0). "+
			"If no concrete dated event exists, return []. Reference timezone: %s. Reference current date: %s.\n\nSubject: %s\nSnippet: %s\nBody:\n%s",
		tz, s.nowFn().Format(time.RFC3339), subject, snippet, bodyText,
	)
	reqPayload := map[string]any{
		"contents": []map[string]any{
			{"parts": []map[string]any{{"text": prompt}}},
		},
		"generationConfig": map[string]any{
			"responseMimeType": "application/json",
		},
	}
	return s.callGeminiEventExtraction(ctx, userID, model, reqPayload)
}

func (s *Service) callGeminiEventExtraction(ctx context.Context, userID, model string, reqPayload map[string]any) ([]extractedEventCandidate, error) {
	raw, err := json.Marshal(reqPayload)
	if err != nil {
		return nil, err
	}
	aiCfg := s.aiConfig()
	resp, err := ai.DoGeminiGenerateContent(ctx, ai.GeminiCallOptions{
		Config:       aiCfg,
		AppSlug:      aiCfg.AppSlug,
		UserID:       userID,
		ThreadID:     "",
		GeminiAPIKey: s.cfg.GeminiAPIKey,
		HTTPClient:   s.httpClient,
	}, model, raw)
	if err != nil {
		return nil, err
	}
	var gResp struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(resp.Body, &gResp); err != nil {
		return nil, err
	}
	if len(gResp.Candidates) == 0 || len(gResp.Candidates[0].Content.Parts) == 0 {
		return nil, nil
	}
	text := strings.TrimSpace(gResp.Candidates[0].Content.Parts[0].Text)
	text = strings.TrimPrefix(strings.TrimPrefix(text, "```json"), "```")
	text = strings.TrimSuffix(text, "```")
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, nil
	}
	var out []extractedEventCandidate
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		// Also accept {"events":[...]} wrapper if model returns an object.
		var wrapped struct {
			Events []extractedEventCandidate `json:"events"`
		}
		if werr := json.Unmarshal([]byte(text), &wrapped); werr == nil {
			return wrapped.Events, nil
		}
		return nil, err
	}
	return out, nil
}

func formatConflictWarning(conflicts []Event) string {
	if len(conflicts) == 0 {
		return ""
	}
	names := make([]string, 0, len(conflicts))
	for _, c := range conflicts {
		names = append(names, c.Title)
	}
	return "Overlaps with: " + strings.Join(names, ", ")
}

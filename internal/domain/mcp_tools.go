package domain

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jaymart1983/homelab-ops/platform/pkg/mcp"
)

func (s *Service) resolveMCPHouseholdProfile(ctx context.Context, p *mcp.Principal) (*Profile, error) {
	if p == nil || p.UserID == "" {
		return nil, ErrForbidden
	}
	if prof, err := s.store.GetProfileByUserID(ctx, p.UserID); err == nil {
		if !prof.IsHousehold() || !prof.Active {
			return nil, ErrForbidden
		}
		return prof, nil
	}
	if s.authStore != nil {
		if u, err := s.authStore.GetUserByID(ctx, p.UserID); err == nil {
			prof, perr := s.ResolveProfile(ctx, u)
			if perr != nil || !prof.IsHousehold() {
				return nil, ErrForbidden
			}
			return prof, nil
		}
	}
	return nil, ErrForbidden
}

// registerMCPTools registers all 10 Calendar MCP tools on /mcp.
func (s *Service) registerMCPTools(mcpSrv *mcp.Server) {
	// 1. calendar_list_events
	mcpSrv.RegisterTool(mcp.ToolDefinition{
		Name:          "calendar_list_events",
		Description:   "List unified household calendar events (local, Google, M365 busy, babysitter, booking, AI imports) in an RFC3339 time range with conflict detection.",
		RequiredScope: mcp.ScopeRead,
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"start":  map[string]any{"type": "string", "description": "RFC3339 start timestamp"},
				"end":    map[string]any{"type": "string", "description": "RFC3339 end timestamp"},
				"source": map[string]any{"type": "string", "description": "Optional source filter (local|google|m365_busy|babysitter|booking|ai_email|ai_screenshot)"},
			},
		},
		Handler: func(ctx context.Context, p *mcp.Principal, args json.RawMessage) (any, error) {
			if _, err := s.resolveMCPHouseholdProfile(ctx, p); err != nil {
				return nil, fmt.Errorf("forbidden: household access required")
			}
			var in struct {
				Start  string `json:"start"`
				End    string `json:"end"`
				Source string `json:"source"`
			}
			_ = json.Unmarshal(args, &in)
			now := s.nowFn()
			start := now.Truncate(24 * time.Hour)
			end := start.AddDate(0, 0, 14)
			if t, err := time.Parse(time.RFC3339, strings.TrimSpace(in.Start)); err == nil {
				start = t.UTC()
			}
			if t, err := time.Parse(time.RFC3339, strings.TrimSpace(in.End)); err == nil {
				end = t.UTC()
			}
			raw, err := s.store.ListEvents(ctx, EventFilter{Start: start, End: end, Source: strings.TrimSpace(in.Source)})
			if err != nil {
				return nil, err
			}
			return map[string]any{"events": ExpandEventsInRange(raw, start, end)}, nil
		},
	})

	// 2. calendar_find_free_slots
	mcpSrv.RegisterTool(mcp.ToolDefinition{
		Name:          "calendar_find_free_slots",
		Description:   "Compute open household time slots across local, Google Calendar, M365 busy feeds, and bookings.",
		RequiredScope: mcp.ScopeRead,
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"start":            map[string]any{"type": "string", "description": "RFC3339 range start"},
				"end":              map[string]any{"type": "string", "description": "RFC3339 range end"},
				"duration_minutes": map[string]any{"type": "integer", "description": "Slot duration in minutes (default 30)"},
				"buffer_minutes":   map[string]any{"type": "integer", "description": "Buffer before/after busy events in minutes"},
				"timezone":         map[string]any{"type": "string", "description": "IANA timezone (e.g. America/Chicago)"},
			},
		},
		Handler: func(ctx context.Context, p *mcp.Principal, args json.RawMessage) (any, error) {
			prof, err := s.resolveMCPHouseholdProfile(ctx, p)
			if err != nil {
				return nil, fmt.Errorf("forbidden: household access required")
			}
			var in struct {
				Start           string `json:"start"`
				End             string `json:"end"`
				DurationMinutes int    `json:"duration_minutes"`
				BufferMinutes   int    `json:"buffer_minutes"`
				Timezone        string `json:"timezone"`
			}
			_ = json.Unmarshal(args, &in)
			now := s.nowFn()
			start := now
			end := now.AddDate(0, 0, 7)
			if t, err := time.Parse(time.RFC3339, strings.TrimSpace(in.Start)); err == nil {
				start = t.UTC()
			}
			if t, err := time.Parse(time.RFC3339, strings.TrimSpace(in.End)); err == nil {
				end = t.UTC()
			}
			if in.DurationMinutes <= 0 {
				in.DurationMinutes = 30
			}
			tz := strings.TrimSpace(in.Timezone)
			if tz == "" {
				tz = prof.Timezone
			}
			events, err := s.store.ListEvents(ctx, EventFilter{CalendarID: MainCalendarID, IncludeApprovedMain: true, Start: start.Add(-24 * time.Hour), End: end.Add(24 * time.Hour)})
			if err != nil {
				return nil, err
			}
			slots := ComputeFreeSlots(events, start, end, in.DurationMinutes, in.BufferMinutes, tz, DefaultAvailability(), now)
			return map[string]any{"slots": slots, "timezone": tz}, nil
		},
	})

	// 3. calendar_create_event
	mcpSrv.RegisterTool(mcp.ToolDefinition{
		Name:          "calendar_create_event",
		Description:   "Create a new household calendar event and sync it to the shared Google Calendar if connected.",
		RequiredScope: mcp.ScopeWrite,
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"title", "start_at", "end_at"},
			"properties": map[string]any{
				"title":       map[string]any{"type": "string"},
				"description": map[string]any{"type": "string"},
				"location":    map[string]any{"type": "string"},
				"start_at":    map[string]any{"type": "string", "description": "RFC3339 timestamp"},
				"end_at":      map[string]any{"type": "string", "description": "RFC3339 timestamp"},
				"all_day":     map[string]any{"type": "boolean"},
				"timezone":    map[string]any{"type": "string"},
				"rrule":       map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, p *mcp.Principal, args json.RawMessage) (any, error) {
			prof, err := s.resolveMCPHouseholdProfile(ctx, p)
			if err != nil {
				return nil, fmt.Errorf("forbidden: household access required")
			}
			var in eventWriteRequest
			if err := json.Unmarshal(args, &in); err != nil {
				return nil, err
			}
			ev, err := s.createHouseholdEvent(ctx, prof, in)
			if err != nil {
				return nil, err
			}
			return map[string]any{"event": ev}, nil
		},
	})

	// 4. calendar_update_event
	mcpSrv.RegisterTool(mcp.ToolDefinition{
		Name:          "calendar_update_event",
		Description:   "Update an existing household calendar event by ID.",
		RequiredScope: mcp.ScopeWrite,
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"id"},
			"properties": map[string]any{
				"id":          map[string]any{"type": "string"},
				"title":       map[string]any{"type": "string"},
				"description": map[string]any{"type": "string"},
				"location":    map[string]any{"type": "string"},
				"start_at":    map[string]any{"type": "string"},
				"end_at":      map[string]any{"type": "string"},
				"all_day":     map[string]any{"type": "boolean"},
				"rrule":       map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, p *mcp.Principal, args json.RawMessage) (any, error) {
			if _, err := s.resolveMCPHouseholdProfile(ctx, p); err != nil {
				return nil, fmt.Errorf("forbidden: household access required")
			}
			var in struct {
				ID          string `json:"id"`
				Title       string `json:"title"`
				Description *string `json:"description"`
				Location    *string `json:"location"`
				StartAt     string `json:"start_at"`
				EndAt       string `json:"end_at"`
				AllDay      *bool  `json:"all_day"`
				RRule       *string `json:"rrule"`
			}
			if err := json.Unmarshal(args, &in); err != nil || strings.TrimSpace(in.ID) == "" {
				return nil, ErrInvalidInput
			}
			ev, err := s.store.GetEvent(ctx, strings.TrimSpace(in.ID))
			if err != nil {
				return nil, err
			}
			if strings.TrimSpace(in.Title) != "" {
				ev.Title = strings.TrimSpace(in.Title)
			}
			if in.Description != nil {
				ev.Description = strings.TrimSpace(*in.Description)
			}
			if in.Location != nil {
				ev.Location = strings.TrimSpace(*in.Location)
			}
			if strings.TrimSpace(in.StartAt) != "" {
				t, err := time.Parse(time.RFC3339, strings.TrimSpace(in.StartAt))
				if err != nil {
					return nil, ErrInvalidInput
				}
				ev.StartAt = t.UTC()
			}
			if strings.TrimSpace(in.EndAt) != "" {
				t, err := time.Parse(time.RFC3339, strings.TrimSpace(in.EndAt))
				if err != nil {
					return nil, ErrInvalidInput
				}
				ev.EndAt = t.UTC()
			}
			if in.AllDay != nil {
				ev.AllDay = *in.AllDay
			}
			if in.RRule != nil {
				ev.RRule = strings.TrimSpace(*in.RRule)
			}
			updated, err := s.store.UpdateEvent(ctx, ev)
			if err != nil {
				return nil, err
			}
			if s.pushEventHook != nil {
				_ = s.pushEventHook(ctx, updated)
			}
			return map[string]any{"event": updated}, nil
		},
	})

	// 5. calendar_delete_event
	mcpSrv.RegisterTool(mcp.ToolDefinition{
		Name:          "calendar_delete_event",
		Description:   "Delete a household calendar event by ID.",
		RequiredScope: mcp.ScopeWrite,
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"id"},
			"properties": map[string]any{
				"id": map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, p *mcp.Principal, args json.RawMessage) (any, error) {
			if _, err := s.resolveMCPHouseholdProfile(ctx, p); err != nil {
				return nil, fmt.Errorf("forbidden: household access required")
			}
			var in struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(args, &in); err != nil || strings.TrimSpace(in.ID) == "" {
				return nil, ErrInvalidInput
			}
			existing, err := s.store.GetEvent(ctx, strings.TrimSpace(in.ID))
			if err != nil {
				return nil, err
			}
			if err := s.store.DeleteEvent(ctx, existing.ID); err != nil {
				return nil, err
			}
			if s.deleteEventHook != nil && existing.ExternalID != "" {
				_ = s.deleteEventHook(ctx, existing)
			}
			return map[string]any{"deleted": true, "id": existing.ID}, nil
		},
	})

	// 6. calendar_list_triage
	mcpSrv.RegisterTool(mcp.ToolDefinition{
		Name:          "calendar_list_triage",
		Description:   "List AI-extracted schedule triage items from Gmail or screenshots.",
		RequiredScope: mcp.ScopeRead,
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"status": map[string]any{"type": "string", "description": "pending | approved | dismissed (defaults to pending)"},
			},
		},
		Handler: func(ctx context.Context, p *mcp.Principal, args json.RawMessage) (any, error) {
			if _, err := s.resolveMCPHouseholdProfile(ctx, p); err != nil {
				return nil, fmt.Errorf("forbidden: household access required")
			}
			var in struct {
				Status string `json:"status"`
			}
			_ = json.Unmarshal(args, &in)
			if strings.TrimSpace(in.Status) == "" {
				in.Status = TriageStatusPending
			}
			items, err := s.store.ListTriageItems(ctx, strings.TrimSpace(in.Status))
			if err != nil {
				return nil, err
			}
			return map[string]any{"items": items}, nil
		},
	})

	// 7. calendar_approve_triage
	mcpSrv.RegisterTool(mcp.ToolDefinition{
		Name:          "calendar_approve_triage",
		Description:   "Approve a pending AI triage item, creating the household calendar event and syncing to Google Calendar.",
		RequiredScope: mcp.ScopeWrite,
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"id"},
			"properties": map[string]any{
				"id": map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, p *mcp.Principal, args json.RawMessage) (any, error) {
			prof, err := s.resolveMCPHouseholdProfile(ctx, p)
			if err != nil {
				return nil, fmt.Errorf("forbidden: household access required")
			}
			var in struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(args, &in); err != nil || strings.TrimSpace(in.ID) == "" {
				return nil, ErrInvalidInput
			}
			item, ev, err := s.approveTriageItem(ctx, prof, strings.TrimSpace(in.ID))
			if err != nil {
				return nil, err
			}
			return map[string]any{"item": item, "event": ev}, nil
		},
	})

	// 8. calendar_get_contributor_availability
	mcpSrv.RegisterTool(mcp.ToolDefinition{
		Name:          "calendar_get_contributor_availability",
		Description:   "Get contributor/babysitter availability blocks for scheduling household coverage.",
		RequiredScope: mcp.ScopeRead,
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"contributor_user_id": map[string]any{"type": "string", "description": "Optional specific contributor user ID"},
				"start":               map[string]any{"type": "string", "description": "RFC3339 start timestamp"},
				"end":                 map[string]any{"type": "string", "description": "RFC3339 end timestamp"},
			},
		},
		Handler: func(ctx context.Context, p *mcp.Principal, args json.RawMessage) (any, error) {
			if _, err := s.resolveMCPHouseholdProfile(ctx, p); err != nil {
				return nil, fmt.Errorf("forbidden: household access required")
			}
			var in struct {
				ContributorUserID string `json:"contributor_user_id"`
				Start             string `json:"start"`
				End               string `json:"end"`
			}
			_ = json.Unmarshal(args, &in)
			var start, end time.Time
			if t, err := time.Parse(time.RFC3339, strings.TrimSpace(in.Start)); err == nil {
				start = t.UTC()
			}
			if t, err := time.Parse(time.RFC3339, strings.TrimSpace(in.End)); err == nil {
				end = t.UTC()
			}
			var events []Event
			if strings.TrimSpace(in.ContributorUserID) != "" {
				events, _ = s.store.ListEvents(ctx, EventFilter{CalendarID: "cal_" + strings.TrimSpace(in.ContributorUserID), Start: start, End: end})
			} else {
				allEvs, _ := s.store.ListEvents(ctx, EventFilter{Start: start, End: end})
				for _, ev := range allEvs {
					if ev.CalendarID != "" && ev.CalendarID != MainCalendarID {
						events = append(events, ev)
					}
				}
			}
			blocks, err := s.store.ListContributorAvailability(ctx, strings.TrimSpace(in.ContributorUserID), start, end)
			if err != nil {
				return nil, err
			}
			return map[string]any{"collaborator_events": events, "availability": blocks}, nil
		},
	})

	// 9. calendar_list_booking_links
	mcpSrv.RegisterTool(mcp.ToolDefinition{
		Name:          "calendar_list_booking_links",
		Description:   "List configured public scheduling / booking links (/book/[slug]).",
		RequiredScope: mcp.ScopeRead,
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"active_only": map[string]any{"type": "boolean"},
			},
		},
		Handler: func(ctx context.Context, p *mcp.Principal, args json.RawMessage) (any, error) {
			if _, err := s.resolveMCPHouseholdProfile(ctx, p); err != nil {
				return nil, fmt.Errorf("forbidden: household access required")
			}
			var in struct {
				ActiveOnly bool `json:"active_only"`
			}
			_ = json.Unmarshal(args, &in)
			links, err := s.store.ListBookingLinks(ctx, in.ActiveOnly)
			if err != nil {
				return nil, err
			}
			return map[string]any{"booking_links": links}, nil
		},
	})

	// 10. calendar_trigger_sync
	mcpSrv.RegisterTool(mcp.ToolDefinition{
		Name:          "calendar_trigger_sync",
		Description:   "Trigger an immediate sync across Google Calendar, Gmail AI schedule monitor, and enabled M365 ICS feeds.",
		RequiredScope: mcp.ScopeWrite,
		InputSchema: map[string]any{
			"type":       "object",
			"properties": map[string]any{},
		},
		Handler: func(ctx context.Context, p *mcp.Principal, _ json.RawMessage) (any, error) {
			if _, err := s.resolveMCPHouseholdProfile(ctx, p); err != nil {
				return nil, fmt.Errorf("forbidden: household access required")
			}
			if s.triggerSyncHook == nil {
				return map[string]any{"ok": true, "status": "sync_not_configured"}, nil
			}
			res, err := s.triggerSyncHook(ctx)
			if err != nil && !errors.Is(err, ErrNotFound) {
				return nil, err
			}
			return res, nil
		},
	})
}

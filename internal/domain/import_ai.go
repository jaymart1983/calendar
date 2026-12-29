package domain

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const maxImportImageBytes = 10 << 20 // 10 MiB

func (s *Service) registerImportRoutes(mux *http.ServeMux) {
	mux.Handle("POST /api/calendar/import/parse", s.requireProfile(http.HandlerFunc(s.handleImportParse)))
	mux.Handle("POST /api/calendar/import/commit", s.requireProfile(http.HandlerFunc(s.handleImportCommit)))
}

type parsedImportCandidate struct {
	Title           string  `json:"title"`
	Kind            string  `json:"kind,omitempty"` // available | unavailable | class (for contributor schedules)
	StartAt         string  `json:"start_at"`
	EndAt           string  `json:"end_at"`
	AllDay          bool    `json:"all_day"`
	Location        string  `json:"location,omitempty"`
	Description     string  `json:"description,omitempty"`
	RRule           string  `json:"rrule,omitempty"`
	Confidence      float64 `json:"confidence"`
	ConflictWarning string  `json:"conflict_warning,omitempty"`
}

func (s *Service) handleImportParse(w http.ResponseWriter, r *http.Request) {
	prof, _ := profileFromContext(r.Context())
	imgBytes, mimeType, err := readUploadedImage(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	tz := strings.TrimSpace(r.URL.Query().Get("timezone"))
	if tz == "" {
		tz = prof.Timezone
	}
	if tz == "" {
		tz = "America/Chicago"
	}

	_, acting := realAdminFromContext(r.Context())
	isUserPersonal := prof.IsContributor() || acting
	candidates, err := s.parseScheduleImageWithGemini(r.Context(), imgBytes, mimeType, tz, isUserPersonal)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}

	// Only household users (not acting as a scoped user) receive household conflict annotations.
	if prof.IsHousehold() && !acting {
		allEvents, _ := s.store.ListEvents(r.Context(), EventFilter{CalendarID: MainCalendarID, IncludeApprovedMain: true})
		for i := range candidates {
			st, err1 := time.Parse(time.RFC3339, strings.TrimSpace(candidates[i].StartAt))
			en, err2 := time.Parse(time.RFC3339, strings.TrimSpace(candidates[i].EndAt))
			if err1 == nil && err2 == nil {
				candidates[i].ConflictWarning = formatConflictWarning(FindConflictsForInterval(allEvents, st.UTC(), en.UTC()))
			}
		}
	}

	target := "main_calendar"
	if isUserPersonal {
		target = "collaborator_calendar"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":    candidates,
		"timezone": tz,
		"target":   target,
	})
}

func (s *Service) handleImportCommit(w http.ResponseWriter, r *http.Request) {
	prof, _ := profileFromContext(r.Context())
	var req struct {
		Items []parsedImportCandidate `json:"items"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json"})
		return
	}
	if len(req.Items) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "at least one item is required"})
		return
	}

	// STRICT scoping: collaborators (and Admins acting as a managed user) commit EXCLUSIVELY
	// to that user's separate personal calendar (and optionally mirror to their Google sub-calendar).
	_, acting := realAdminFromContext(r.Context())
	if prof.IsContributor() || acting {
		ownCal, err := s.ensureCollaboratorCalendar(r.Context(), prof)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "ensure_calendar_failed"})
			return
		}
		createdEvents := make([]*Event, 0, len(req.Items))
		for _, it := range req.Items {
			ev, err := s.createCollaboratorEvent(r.Context(), prof, eventWriteRequest{
				CalendarID:  ownCal.ID,
				Title:       it.Title,
				Description: it.Description,
				Location:    it.Location,
				StartAt:     it.StartAt,
				EndAt:       it.EndAt,
				AllDay:      it.AllDay,
				Timezone:    prof.Timezone,
				RRule:       it.RRule,
				Source:      SourceAIScreenshot,
			})
			if err == nil && ev != nil {
				createdEvents = append(createdEvents, ev)
			}
		}
		writeJSON(w, http.StatusCreated, map[string]any{
			"target":      "collaborator_calendar",
			"calendar_id": ownCal.ID,
			"events":      createdEvents,
			"count":       len(createdEvents),
		})
		return
	}

	// Household users commit to Main Shared Calendar (source='ai_screenshot') + push to shared Google Calendar.
	createdEvents := make([]*Event, 0, len(req.Items))
	for _, it := range req.Items {
		ev, err := s.createHouseholdEvent(r.Context(), prof, eventWriteRequest{
			CalendarID:      MainCalendarID,
			Title:           it.Title,
			Description:     it.Description,
			Location:        it.Location,
			StartAt:         it.StartAt,
			EndAt:           it.EndAt,
			AllDay:          it.AllDay,
			Timezone:        prof.Timezone,
			RRule:           it.RRule,
			Source:          SourceAIScreenshot,
			ShareVisibility: ShareVisibilityInherit,
		})
		if err == nil && ev != nil {
			createdEvents = append(createdEvents, ev)
		}
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"target":      "main_calendar",
		"calendar_id": MainCalendarID,
		"events":      createdEvents,
		"count":       len(createdEvents),
	})
}

func readUploadedImage(r *http.Request) ([]byte, string, error) {
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.Contains(ct, "multipart/form-data") {
		r.Body = http.MaxBytesReader(nil, r.Body, maxImportImageBytes+64<<10)
		if err := r.ParseMultipartForm(maxImportImageBytes); err != nil {
			return nil, "", errors.New("image upload too large or malformed")
		}
		file, _, err := r.FormFile("image")
		if err != nil {
			file, _, err = r.FormFile("file")
		}
		if err != nil {
			return nil, "", errors.New("missing multipart image field")
		}
		defer file.Close()
		data, err := io.ReadAll(io.LimitReader(file, maxImportImageBytes+1))
		if err != nil || len(data) == 0 || len(data) > maxImportImageBytes {
			return nil, "", errors.New("invalid image payload size")
		}
		mime := http.DetectContentType(data)
		if !isAllowedImageMIME(mime) {
			return nil, "", fmt.Errorf("unsupported image type %q (allowed: png, jpeg, webp)", mime)
		}
		return data, mime, nil
	}

	var body struct {
		ImageBase64 string `json:"image_base64"`
		MimeType    string `json:"mime_type"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, maxImportImageBytes*2)).Decode(&body); err != nil {
		return nil, "", errors.New("invalid request body")
	}
	rawB64 := strings.TrimSpace(body.ImageBase64)
	if idx := strings.Index(rawB64, ","); idx > 0 && strings.HasPrefix(rawB64, "data:") {
		rawB64 = rawB64[idx+1:]
	}
	data, err := base64.StdEncoding.DecodeString(rawB64)
	if err != nil || len(data) == 0 || len(data) > maxImportImageBytes {
		return nil, "", errors.New("invalid base64 image")
	}
	mime := http.DetectContentType(data)
	if !isAllowedImageMIME(mime) {
		return nil, "", fmt.Errorf("unsupported image type %q", mime)
	}
	return data, mime, nil
}

func isAllowedImageMIME(mime string) bool {
	switch mime {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		return true
	default:
		return false
	}
}

func (s *Service) parseScheduleImageWithGemini(ctx context.Context, imgBytes []byte, mimeType, tz string, isContributorSchedule bool) ([]parsedImportCandidate, error) {
	if strings.TrimSpace(s.cfg.GeminiAPIKey) == "" {
		return nil, errors.New("GEMINI_API_KEY is not configured for multimodal screenshot parsing")
	}
	model := strings.TrimSpace(s.cfg.GeminiModel)
	if model == "" {
		model = "gemini-2.5-flash"
	}
	roleInstruction := "Extract all calendar events (flyer, invite, sports schedule, text screenshot) into a JSON array."
	if isContributorSchedule {
		roleInstruction = "Extract all school classes, busy blocks, and availability windows from this schedule photo/screenshot into a JSON array. Set kind to 'class', 'unavailable', or 'available', and include an optional RFC 5545 rrule (e.g. FREQ=WEEKLY;BYDAY=MO,WE,FR) if recurring."
	}
	prompt := fmt.Sprintf(
		"%s Return ONLY a JSON array of objects with fields: title, kind (optional: available|unavailable|class), start_at (RFC3339), end_at (RFC3339), all_day (bool), location, description, rrule (optional), confidence (0.0 to 1.0). Use timezone %s and current reference time %s.",
		roleInstruction, tz, s.nowFn().Format(time.RFC3339),
	)
	reqPayload := map[string]any{
		"contents": []map[string]any{
			{
				"parts": []map[string]any{
					{"text": prompt},
					{
						"inline_data": map[string]string{
							"mime_type": mimeType,
							"data":      base64.StdEncoding.EncodeToString(imgBytes),
						},
					},
				},
			},
		},
		"generationConfig": map[string]any{
			"responseMimeType": "application/json",
		},
	}

	raw, _ := json.Marshal(reqPayload)
	endpoint := fmt.Sprintf("%s/models/%s:generateContent?key=%s", s.endpoints.GeminiAPIURL, model, s.cfg.GeminiAPIKey)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(string(raw)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("gemini multimodal API returned HTTP %d", resp.StatusCode)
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
	if err := json.NewDecoder(io.LimitReader(resp.Body, 512<<10)).Decode(&gResp); err != nil {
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
	var out []parsedImportCandidate
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		var wrapped struct {
			Items  []parsedImportCandidate `json:"items"`
			Events []parsedImportCandidate `json:"events"`
		}
		if werr := json.Unmarshal([]byte(text), &wrapped); werr == nil {
			if len(wrapped.Items) > 0 {
				return wrapped.Items, nil
			}
			return wrapped.Events, nil
		}
		return nil, err
	}
	return out, nil
}

package domain

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jaymart1983/homelab-ops/platform/pkg/ai"
)

func TestPR16_AgyBridgeMultiUserRoutingAndGeminiFallback(t *testing.T) {
	h := newTestHarness(t)
	h.svc.nowFn = func() time.Time { return time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC) }

	var (
		mu              sync.Mutex
		bridgeCalls     int
		geminiCalls     int
		bridgeFail503   bool
		seenAppHeader   string
		seenUserHeader  string
		seenThreadHdr   string
		seenAuthHeader  string
		seenBridgePaths []string
	)

	bridgeMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		bridgeCalls++
		seenAppHeader = r.Header.Get(ai.HeaderApp)
		seenUserHeader = r.Header.Get(ai.HeaderUserID)
		seenThreadHdr = r.Header.Get(ai.HeaderThreadID)
		seenAuthHeader = r.Header.Get("Authorization")
		seenBridgePaths = append(seenBridgePaths, r.URL.Path)
		fail := bridgeFail503
		mu.Unlock()

		if fail {
			http.Error(w, "bridge temporarily unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []map[string]any{
				{
					"content": map[string]any{
						"parts": []map[string]any{
							{
								"text": `[{"title":"Bridge Extracted Event","start_at":"2026-07-05T15:00:00Z","end_at":"2026-07-05T16:00:00Z","all_day":false,"location":"Library","description":"Parsed via agy bridge","confidence":0.95}]`,
							},
						},
					},
				},
			},
		})
	}))
	defer bridgeMock.Close()

	geminiFallbackMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		geminiCalls++
		mu.Unlock()
		if r.Header.Get("x-goog-api-key") != "fallback-gemini-key" {
			http.Error(w, "missing x-goog-api-key", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []map[string]any{
				{
					"content": map[string]any{
						"parts": []map[string]any{
							{
								"text": `[{"title":"Fallback Gemini Event","start_at":"2026-07-06T18:00:00Z","end_at":"2026-07-06T19:00:00Z","all_day":false,"location":"Clinic","description":"Parsed via Gemini fallback","confidence":0.91}]`,
							},
						},
					},
				},
			},
		})
	}))
	defer geminiFallbackMock.Close()

	// Configure AI_PROVIDER=agy with NO GEMINI_API_KEY first.
	h.cfg.AppSlug = "calendar"
	h.cfg.AIProvider = ai.ProviderAgy
	h.cfg.AIBridgeURL = bridgeMock.URL
	h.cfg.AIBridgeToken = "test-bridge-token"
	h.cfg.GeminiAPIKey = ""
	h.cfg.GeminiModel = "gemini-2.5-flash"
	h.svc.SetEndpoints(ExternalEndpoints{GeminiAPIURL: geminiFallbackMock.URL})

	if !h.svc.aiConfigured() {
		t.Fatalf("expected aiConfigured()=true when AI_PROVIDER=agy + bridge configured even without GEMINI_API_KEY")
	}

	_, adminCookie := h.createSessionCookie(t, "admin@example.com", "Admin User", "admin", RoleAdmin)

	// 1. /api/calendar/me reports ai_enabled=true even without GEMINI_API_KEY.
	reqMe := httptest.NewRequest(http.MethodGet, "/api/calendar/me", nil)
	reqMe.AddCookie(adminCookie)
	recMe := httptest.NewRecorder()
	h.mux.ServeHTTP(recMe, reqMe)
	if recMe.Code != http.StatusOK {
		t.Fatalf("GET /api/calendar/me = %d body=%s", recMe.Code, recMe.Body.String())
	}
	var meBody struct {
		AIEnabled bool    `json:"ai_enabled"`
		Profile   Profile `json:"profile"`
	}
	if err := json.Unmarshal(recMe.Body.Bytes(), &meBody); err != nil {
		t.Fatalf("decode /api/calendar/me: %v", err)
	}
	if !meBody.AIEnabled {
		t.Fatalf("expected /api/calendar/me ai_enabled=true under AI_PROVIDER=agy")
	}

	// 2. Multimodal screenshot parse routes through agy bridge with multi-user isolation headers.
	png1x1 := []byte{
		0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A,
		0x00, 0x00, 0x00, 0x0D, 0x49, 0x48, 0x44, 0x52,
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x02, 0x00, 0x00, 0x00, 0x90, 0x77, 0x53,
		0xDE, 0x00, 0x00, 0x00, 0x0C, 0x49, 0x44, 0x41,
		0x54, 0x08, 0xD7, 0x63, 0xF8, 0xCF, 0xC0, 0x00,
		0x00, 0x03, 0x01, 0x01, 0x00, 0x18, 0xDD, 0x8D,
		0xB0, 0x00, 0x00, 0x00, 0x00, 0x49, 0x45, 0x4E,
		0x44, 0xAE, 0x42, 0x60, 0x82,
	}
	parsePayload, _ := json.Marshal(map[string]any{
		"image_base64": base64.StdEncoding.EncodeToString(png1x1),
		"mime_type":    "image/png",
	})
	reqParse := httptest.NewRequest(http.MethodPost, "/api/calendar/import/parse", bytes.NewReader(parsePayload))
	reqParse.Header.Set("Content-Type", "application/json")
	reqParse.AddCookie(adminCookie)
	recParse := httptest.NewRecorder()
	h.mux.ServeHTTP(recParse, reqParse)
	if recParse.Code != http.StatusOK {
		t.Fatalf("POST /api/calendar/import/parse via agy bridge = %d body=%s", recParse.Code, recParse.Body.String())
	}
	if !strings.Contains(recParse.Body.String(), "Bridge Extracted Event") {
		t.Fatalf("expected Bridge Extracted Event in response, got %s", recParse.Body.String())
	}

	mu.Lock()
	if bridgeCalls != 1 || geminiCalls != 0 {
		t.Fatalf("expected bridgeCalls=1 geminiCalls=0, got %d / %d", bridgeCalls, geminiCalls)
	}
	if seenAuthHeader != "Bearer test-bridge-token" {
		t.Fatalf("expected Bearer auth header, got %q", seenAuthHeader)
	}
	if seenAppHeader != "calendar" {
		t.Fatalf("expected X-MWAP-App=calendar, got %q", seenAppHeader)
	}
	if seenUserHeader != meBody.Profile.UserID || seenUserHeader == "" {
		t.Fatalf("expected X-MWAP-User-ID=%q, got %q", meBody.Profile.UserID, seenUserHeader)
	}
	if seenThreadHdr != "" {
		t.Fatalf("expected empty X-MWAP-Thread-ID for isolated one-shot parse, got %q", seenThreadHdr)
	}
	if len(seenBridgePaths) == 0 || !strings.HasSuffix(seenBridgePaths[0], "/v1beta/models/gemini-2.5-flash:generateContent") {
		t.Fatalf("unexpected bridge path: %v", seenBridgePaths)
	}
	mu.Unlock()

	// 3. Gmail extraction routes through agy bridge with scoped userID and falls back to Gemini on 503.
	mu.Lock()
	bridgeFail503 = true
	mu.Unlock()
	h.cfg.GeminiAPIKey = "fallback-gemini-key"

	extracted, err := h.svc.extractEventsWithGeminiText(context.Background(), meBody.Profile.UserID, "Doctor Visit", "Appointment tomorrow", "See you at 6pm", "America/Chicago")
	if err != nil {
		t.Fatalf("extractEventsWithGeminiText with 503 fallback failed: %v", err)
	}
	if len(extracted) != 1 || extracted[0].Title != "Fallback Gemini Event" {
		t.Fatalf("expected Fallback Gemini Event, got %+v", extracted)
	}

	mu.Lock()
	if bridgeCalls != 2 || geminiCalls != 1 {
		t.Fatalf("expected bridgeCalls=2 geminiCalls=1 after 503 fallback, got %d / %d", bridgeCalls, geminiCalls)
	}
	mu.Unlock()
}

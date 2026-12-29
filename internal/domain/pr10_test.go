package domain

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPR10_SendCollaboratorInviteUsesAuthSvcSendUserInviteAndAuthConfigFlags(t *testing.T) {
	h := newTestHarness(t)
	h.cfg.PasskeyEnabled = true
	h.cfg.EmailOTPEnabled = true
	h.cfg.SMSOTPEnabled = true
	h.cfg.TOTPEnabled = true

	var sentEmails []struct{ to, subject, body string }
	h.authSvc.SetEmailSender(func(_ context.Context, to, subject, body string) error {
		sentEmails = append(sentEmails, struct{ to, subject, body string }{to: to, subject: subject, body: body})
		return nil
	})
	h.authSvc.SetSMSSender(func(_ context.Context, _, _ string) error {
		return nil
	})

	// 1. /auth/config exposes v0.11.0 passkey/OTP/TOTP flags cleanly.
	reqCfg := httptest.NewRequest(http.MethodGet, "/auth/config", nil)
	recCfg := httptest.NewRecorder()
	h.mux.ServeHTTP(recCfg, reqCfg)
	if recCfg.Code != http.StatusOK {
		t.Fatalf("GET /auth/config = %d", recCfg.Code)
	}
	var authCfg map[string]any
	_ = json.Unmarshal(recCfg.Body.Bytes(), &authCfg)
	for _, flag := range []string{"email_otp_enabled", "sms_otp_enabled", "totp_enabled"} {
		if authCfg[flag] != true {
			t.Fatalf("expected /auth/config %s=true, got %v", flag, authCfg[flag])
		}
	}

	// 2. Collaborator 'Send Login / Invite Link' invokes authSvc.SendUserInvite -> sends 1-click invite link + 6-digit code.
	_, adminCookie := h.createSessionCookie(t, "admin@example.com", "Alex Admin", "admin", RoleAdmin)
	reqCreate := httptest.NewRequest(http.MethodPost, "/api/calendar/collaborators", strings.NewReader(`{
		"display_name": "Riley Guest",
		"email": "riley@example.com",
		"send_invite": false
	}`))
	reqCreate.AddCookie(adminCookie)
	recCreate := httptest.NewRecorder()
	h.mux.ServeHTTP(recCreate, reqCreate)
	if recCreate.Code != http.StatusCreated {
		t.Fatalf("create collaborator = %d body=%s", recCreate.Code, recCreate.Body.String())
	}
	var uResp struct {
		User Profile `json:"user"`
	}
	_ = json.Unmarshal(recCreate.Body.Bytes(), &uResp)

	reqInv := httptest.NewRequest(http.MethodPost, "/api/calendar/collaborators/"+uResp.User.UserID+"/send-invite", nil)
	reqInv.AddCookie(adminCookie)
	recInv := httptest.NewRecorder()
	h.mux.ServeHTTP(recInv, reqInv)
	if recInv.Code != http.StatusOK {
		t.Fatalf("send-invite = %d body=%s", recInv.Code, recInv.Body.String())
	}
	if len(sentEmails) != 1 || sentEmails[0].to != "riley@example.com" {
		t.Fatalf("expected 1 invite email via authSvc.SendUserInvite, got %+v", sentEmails)
	}
	if !strings.Contains(sentEmails[0].body, "auth_action=invite") || !strings.Contains(sentEmails[0].body, "Passkey") {
		t.Fatalf("expected platform/v0.11.0 invite link & Passkey onboarding copy, got: %s", sentEmails[0].body)
	}
}

func TestMigration0011Hygiene(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "db", "migrations", "0011_passkeys_and_passwordless_auth.sql"))
	if err != nil {
		t.Fatalf("read migration 0011: %v", err)
	}
	sql := string(raw)
	if strings.Contains(sql, "{{SLUG}}") {
		t.Fatal("migration 0011 still contains unsubstituted {{SLUG}} placeholder")
	}
	required := []string{
		"auth.webauthn_credentials",
		"auth.webauthn_challenges",
		"auth.otp_challenges",
		"auth.totp_factors",
		"auth.totp_recovery_codes",
		"OWNER TO calendar_owner",
		"GRANT SELECT, INSERT, UPDATE, DELETE ON auth.webauthn_credentials TO calendar_app",
		"GRANT SELECT, INSERT, UPDATE, DELETE ON auth.otp_challenges TO calendar_app",
		"GRANT SELECT, INSERT, UPDATE, DELETE ON auth.totp_factors TO calendar_app",
		"COMMENT ON TABLE",
		"COMMENT ON COLUMN",
	}
	for _, needle := range required {
		if !strings.Contains(sql, needle) {
			t.Fatalf("migration 0011 missing required clause: %q", needle)
		}
	}
	forbidden := []string{
		"TO calendar_readonly",
		"TO calendar_explorer",
		"TO calendar_worker",
	}
	for _, bad := range forbidden {
		if strings.Contains(sql, bad) {
			t.Fatalf("migration 0011 must NOT grant auth tables to %q", bad)
		}
	}
}

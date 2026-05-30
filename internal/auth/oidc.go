package auth

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/andyleap/booker/internal/config"
	"github.com/andyleap/booker/internal/store"
)

// jwtBearerAssertionType is the RFC 7523 client_assertion_type value.
const jwtBearerAssertionType = "urn:ietf:params:oauth:client-assertion-type:jwt-bearer"

// Service wraps the OIDC provider + oauth2 config for login flows.
type Service struct {
	cfg      *config.Config
	provider *oidc.Provider
	verifier *oidc.IDTokenVerifier
	oauth2   *oauth2.Config
}

// NewService initializes the OIDC client by discovering the provider.
func NewService(ctx context.Context, cfg *config.Config) (*Service, error) {
	prov, err := oidc.NewProvider(ctx, cfg.OIDC.IssuerURL)
	if err != nil {
		return nil, fmt.Errorf("oidc discovery: %w", err)
	}
	endpoint := prov.Endpoint()
	o := &oauth2.Config{
		ClientID:    cfg.OIDC.ClientID,
		RedirectURL: cfg.OIDC.RedirectURL,
		Endpoint:    endpoint,
		Scopes:      cfg.OIDC.Scopes,
	}
	// In "secret" mode, oauth2 sends ClientSecret via HTTP Basic on the token endpoint.
	// In "kube" mode we leave the secret blank and force the in-params auth style so that
	// client_id rides in the form body alongside client_assertion (instead of triggering an
	// empty-password Basic-auth header, which RFC-7523-aware providers shouldn't see).
	switch cfg.OIDC.AuthMethod {
	case "secret":
		o.ClientSecret = cfg.OIDC.ClientSecret
	case "kube":
		o.Endpoint.AuthStyle = oauth2.AuthStyleInParams
	}
	return &Service{
		cfg:      cfg,
		provider: prov,
		verifier: prov.Verifier(&oidc.Config{ClientID: cfg.OIDC.ClientID}),
		oauth2:   o,
	}, nil
}

// clientAuthParams returns the per-exchange OAuth2 params needed to authenticate the client.
// For secret mode this is empty (oauth2 handles Basic auth from the ClientSecret on the config).
// For kube mode we read the projected service account token fresh from disk and pass it as
// an RFC 7523 JWT bearer client assertion.
func (s *Service) clientAuthParams() ([]oauth2.AuthCodeOption, error) {
	if s.cfg.OIDC.AuthMethod != "kube" {
		return nil, nil
	}
	tok, err := os.ReadFile(s.cfg.OIDC.KubeTokenPath)
	if err != nil {
		return nil, fmt.Errorf("read kube token %s: %w", s.cfg.OIDC.KubeTokenPath, err)
	}
	return []oauth2.AuthCodeOption{
		oauth2.SetAuthURLParam("client_assertion_type", jwtBearerAssertionType),
		oauth2.SetAuthURLParam("client_assertion", strings.TrimSpace(string(tok))),
	}, nil
}

// BeginLogin stashes a state + PKCE verifier and returns the URL to redirect the user to.
func (s *Service) BeginLogin(ctx context.Context, db *sql.DB, redirectTo string) (string, error) {
	state, err := RandomBase64URL(24)
	if err != nil {
		return "", err
	}
	verifier, err := RandomBase64URL(48)
	if err != nil {
		return "", err
	}
	if err := store.CreateOIDCState(ctx, db, &store.OIDCState{
		State:        state,
		CodeVerifier: verifier,
		RedirectTo:   safeRedirect(redirectTo),
		ExpiresAt:    time.Now().Add(15 * time.Minute),
	}); err != nil {
		return "", err
	}
	challenge := pkceChallenge(verifier)
	return s.oauth2.AuthCodeURL(state,
		oauth2.SetAuthURLParam("code_challenge", challenge),
		oauth2.SetAuthURLParam("code_challenge_method", "S256"),
	), nil
}

// FinishLogin exchanges the authorization code, verifies the id_token, upserts the user,
// and returns the user + the original post-login redirect.
func (s *Service) FinishLogin(ctx context.Context, db *sql.DB, state, code string) (*store.User, string, error) {
	st, err := store.ConsumeOIDCState(ctx, db, state)
	if err != nil {
		return nil, "", fmt.Errorf("invalid or expired state")
	}
	authParams, err := s.clientAuthParams()
	if err != nil {
		return nil, "", err
	}
	opts := append([]oauth2.AuthCodeOption{
		oauth2.SetAuthURLParam("code_verifier", st.CodeVerifier),
	}, authParams...)
	tok, err := s.oauth2.Exchange(ctx, code, opts...)
	if err != nil {
		return nil, "", fmt.Errorf("code exchange: %w", err)
	}
	rawIDToken, ok := tok.Extra("id_token").(string)
	if !ok {
		return nil, "", fmt.Errorf("no id_token in response")
	}
	idTok, err := s.verifier.Verify(ctx, rawIDToken)
	if err != nil {
		return nil, "", fmt.Errorf("id_token verify: %w", err)
	}
	var claims struct {
		Sub               string `json:"sub"`
		PreferredUsername string `json:"preferred_username"`
		Name              string `json:"name"`
		Email             string `json:"email"`
	}
	if err := idTok.Claims(&claims); err != nil {
		return nil, "", fmt.Errorf("decode claims: %w", err)
	}
	if claims.Sub == "" {
		return nil, "", fmt.Errorf("id_token missing sub")
	}
	username := normalizeUsername(claims.PreferredUsername)
	if username == "" {
		username = normalizeUsername(claims.Email)
	}
	if username == "" {
		username = "user-" + shortHash(claims.Sub)
	}
	display := claims.Name
	if display == "" {
		display = claims.PreferredUsername
	}
	isAdmin := s.cfg.IsAdmin(username) || s.cfg.IsAdmin(claims.PreferredUsername) || s.cfg.IsAdmin(claims.Email)
	user, err := store.UpsertOIDCUser(ctx, db, claims.Sub, username, display, claims.Email, isAdmin)
	if err != nil {
		return nil, "", fmt.Errorf("upsert user: %w", err)
	}
	return user, st.RedirectTo, nil
}

// ---------- helpers ----------

var usernameSanitize = regexp.MustCompile(`[^a-z0-9._-]+`)

func normalizeUsername(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	// drop the @domain part of an email
	if i := strings.IndexByte(s, '@'); i > 0 {
		s = s[:i]
	}
	s = usernameSanitize.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-._")
	if len(s) > 40 {
		s = s[:40]
	}
	return s
}

func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return base64.RawURLEncoding.EncodeToString(sum[:6])
}

// safeRedirect ensures the post-login redirect target is same-origin (a path starting with "/").
func safeRedirect(s string) string {
	if s == "" || !strings.HasPrefix(s, "/") || strings.HasPrefix(s, "//") {
		return "/"
	}
	return s
}

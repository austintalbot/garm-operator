// SPDX-License-Identifier: MIT
//go:build ignore

// Lightweight mock Microsoft Entra ID (OIDC) provider for local kind testing.
// Supports OIDC discovery, RS256 JWKS, Authorization Code + PKCE (S256),
// nonce propagation, and selectable user personas with Entra group claims.
package main

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"html/template"
	"log"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const keyID = "mock-entra-key-1"

type authCodeEntry struct {
	ClientID      string
	RedirectURI   string
	Nonce         string
	CodeChallenge string
	Email         string
	Name          string
	OID           string
	Groups        []string
	ExpiresAt     time.Time
}

type mockOIDCServer struct {
	issuerURL  string
	privateKey *rsa.PrivateKey

	mu    sync.Mutex
	codes map[string]authCodeEntry
}

func newMockOIDCServer(issuerURL string) (*mockOIDCServer, error) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, fmt.Errorf("generating RSA key: %w", err)
	}
	return &mockOIDCServer{
		issuerURL:  strings.TrimRight(issuerURL, "/"),
		privateKey: priv,
		codes:      make(map[string]authCodeEntry),
	}, nil
}

func (s *mockOIDCServer) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("/.well-known/openid-configuration", s.handleDiscovery)
	mux.HandleFunc("/keys", s.handleJWKS)
	mux.HandleFunc("/authorize", s.handleAuthorize)
	mux.HandleFunc("/token", s.handleToken)
	return mux
}

func (s *mockOIDCServer) handleDiscovery(w http.ResponseWriter, _ *http.Request) {
	doc := map[string]any{
		"issuer":                                s.issuerURL,
		"authorization_endpoint":                s.issuerURL + "/authorize",
		"token_endpoint":                        s.issuerURL + "/token",
		"jwks_uri":                              s.issuerURL + "/keys",
		"response_types_supported":              []string{"code"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
		"code_challenge_methods_supported":      []string{"S256"},
	}
	writeJSON(w, http.StatusOK, doc)
}

func (s *mockOIDCServer) handleJWKS(w http.ResponseWriter, _ *http.Request) {
	pub := &s.privateKey.PublicKey
	eBytes := big.NewInt(int64(pub.E)).Bytes()
	jwks := map[string]any{
		"keys": []map[string]string{
			{
				"kty": "RSA",
				"kid": keyID,
				"use": "sig",
				"alg": "RS256",
				"n":   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
				"e":   base64.RawURLEncoding.EncodeToString(eBytes),
			},
		},
	}
	writeJSON(w, http.StatusOK, jwks)
}

var loginTmpl = template.Must(template.New("login").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Mock Microsoft Entra ID</title>
<style>
  body { font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif; background: #0f172a; color: #e2e8f0; display: flex; justify-content: center; padding: 2rem; margin: 0; }
  .card { background: #1e293b; border: 1px solid #334155; border-radius: 12px; max-width: 480px; width: 100%; padding: 1.75rem; box-shadow: 0 10px 25px rgba(0,0,0,0.4); }
  h1 { font-size: 1.25rem; margin: 0 0 0.25rem; }
  .sub { color: #94a3b8; font-size: 0.875rem; margin: 0 0 1.25rem; }
  .persona { display: block; width: 100%; text-align: left; background: #0f172a; border: 1px solid #334155; border-radius: 8px; padding: 0.75rem 1rem; margin-bottom: 0.65rem; color: #f8fafc; cursor: pointer; }
  .persona:hover { border-color: #3b82f6; background: #172554; }
  .persona strong { display: block; font-size: 0.95rem; }
  .persona span { display: block; font-size: 0.8rem; color: #94a3b8; margin-top: 0.15rem; }
  .badge { display: inline-block; font-size: 0.7rem; padding: 0.1rem 0.45rem; border-radius: 999px; margin-left: 0.4rem; vertical-align: middle; }
  .admin { background: #166534; color: #bbf7d0; }
  .user { background: #1e40af; color: #bfdbfe; }
  .denied { background: #991b1b; color: #fecaca; }
  hr { border: none; border-top: 1px solid #334155; margin: 1.25rem 0; }
  label { display: block; font-size: 0.8rem; color: #cbd5e1; margin-bottom: 0.25rem; }
  input[type=text], input[type=email] { width: 100%; box-sizing: border-box; padding: 0.5rem 0.65rem; border-radius: 6px; border: 1px solid #475569; background: #0f172a; color: #f8fafc; margin-bottom: 0.75rem; }
  .btn { width: 100%; padding: 0.6rem; border: none; border-radius: 6px; background: #2563eb; color: white; font-weight: 600; cursor: pointer; }
  .btn:hover { background: #1d4ed8; }
</style>
</head>
<body>
<div class="card">
  <h1>Mock Microsoft Entra ID</h1>
  <p class="sub">Local kind development IdP &mdash; choose a persona to sign in to GARM.</p>

  <form method="POST" action="/authorize">
    <input type="hidden" name="client_id" value="{{.ClientID}}">
    <input type="hidden" name="redirect_uri" value="{{.RedirectURI}}">
    <input type="hidden" name="state" value="{{.State}}">
    <input type="hidden" name="nonce" value="{{.Nonce}}">
    <input type="hidden" name="code_challenge" value="{{.CodeChallenge}}">
    <input type="hidden" name="email" value="entra-admin@local.dev">
    <input type="hidden" name="name" value="Entra Admin">
    <input type="hidden" name="oid" value="00000000-0000-0000-0000-000000000001">
    <input type="hidden" name="groups" value="garm-admins,garm-users">
    <button type="submit" class="persona">
      <strong>Entra Admin <span class="badge admin">admin</span></strong>
      <span>entra-admin@local.dev &bull; groups: garm-admins, garm-users</span>
    </button>
  </form>

  <form method="POST" action="/authorize">
    <input type="hidden" name="client_id" value="{{.ClientID}}">
    <input type="hidden" name="redirect_uri" value="{{.RedirectURI}}">
    <input type="hidden" name="state" value="{{.State}}">
    <input type="hidden" name="nonce" value="{{.Nonce}}">
    <input type="hidden" name="code_challenge" value="{{.CodeChallenge}}">
    <input type="hidden" name="email" value="entra-user@local.dev">
    <input type="hidden" name="name" value="Entra User">
    <input type="hidden" name="oid" value="00000000-0000-0000-0000-000000000002">
    <input type="hidden" name="groups" value="garm-users">
    <button type="submit" class="persona">
      <strong>Entra Non-Admin User <span class="badge user">non-admin</span></strong>
      <span>entra-user@local.dev &bull; groups: garm-users</span>
    </button>
  </form>

  <form method="POST" action="/authorize">
    <input type="hidden" name="client_id" value="{{.ClientID}}">
    <input type="hidden" name="redirect_uri" value="{{.RedirectURI}}">
    <input type="hidden" name="state" value="{{.State}}">
    <input type="hidden" name="nonce" value="{{.Nonce}}">
    <input type="hidden" name="code_challenge" value="{{.CodeChallenge}}">
    <input type="hidden" name="email" value="outsider@local.dev">
    <input type="hidden" name="name" value="Unauthorized Outsider">
    <input type="hidden" name="oid" value="00000000-0000-0000-0000-000000000003">
    <input type="hidden" name="groups" value="">
    <button type="submit" class="persona">
      <strong>Unauthorized Outsider <span class="badge denied">403</span></strong>
      <span>outsider@local.dev &bull; groups: (none)</span>
    </button>
  </form>

  <hr>
  <form method="POST" action="/authorize">
    <input type="hidden" name="client_id" value="{{.ClientID}}">
    <input type="hidden" name="redirect_uri" value="{{.RedirectURI}}">
    <input type="hidden" name="state" value="{{.State}}">
    <input type="hidden" name="nonce" value="{{.Nonce}}">
    <input type="hidden" name="code_challenge" value="{{.CodeChallenge}}">
    <label for="email">Custom Email</label>
    <input id="email" type="email" name="email" placeholder="alice@example.com" required>
    <label for="name">Display Name</label>
    <input id="name" type="text" name="name" placeholder="Alice Example">
    <label for="groups">Groups (comma-separated)</label>
    <input id="groups" type="text" name="groups" value="garm-admins,garm-users">
    <button type="submit" class="btn">Sign in with custom claims</button>
  </form>
</div>
</body>
</html>`))

func (s *mockOIDCServer) handleAuthorize(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		q := r.URL.Query()
		data := struct {
			ClientID      string
			RedirectURI   string
			State         string
			Nonce         string
			CodeChallenge string
		}{
			ClientID:      q.Get("client_id"),
			RedirectURI:   q.Get("redirect_uri"),
			State:         q.Get("state"),
			Nonce:         q.Get("nonce"),
			CodeChallenge: q.Get("code_challenge"),
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := loginTmpl.Execute(w, data); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}

	case http.MethodPost:
		if err := r.ParseForm(); err != nil {
			http.Error(w, "invalid form", http.StatusBadRequest)
			return
		}
		redirectURI := r.FormValue("redirect_uri")
		if redirectURI == "" {
			http.Error(w, "missing redirect_uri", http.StatusBadRequest)
			return
		}
		email := strings.TrimSpace(r.FormValue("email"))
		name := strings.TrimSpace(r.FormValue("name"))
		if name == "" {
			name = email
		}
		oid := strings.TrimSpace(r.FormValue("oid"))
		if oid == "" {
			sum := sha256.Sum256([]byte(email))
			oid = fmt.Sprintf("%x-%x-%x-%x-%x", sum[0:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
		}
		var groups []string
		for _, g := range strings.Split(r.FormValue("groups"), ",") {
			if trimmed := strings.TrimSpace(g); trimmed != "" {
				groups = append(groups, trimmed)
			}
		}

		code, err := randomToken(24)
		if err != nil {
			http.Error(w, "failed to generate code", http.StatusInternalServerError)
			return
		}

		s.mu.Lock()
		now := time.Now()
		for k, v := range s.codes {
			if now.After(v.ExpiresAt) {
				delete(s.codes, k)
			}
		}
		s.codes[code] = authCodeEntry{
			ClientID:      r.FormValue("client_id"),
			RedirectURI:   redirectURI,
			Nonce:         r.FormValue("nonce"),
			CodeChallenge: r.FormValue("code_challenge"),
			Email:         email,
			Name:          name,
			OID:           oid,
			Groups:        groups,
			ExpiresAt:     now.Add(5 * time.Minute),
		}
		s.mu.Unlock()

		u, err := url.Parse(redirectURI)
		if err != nil {
			http.Error(w, "invalid redirect_uri", http.StatusBadRequest)
			return
		}
		q := u.Query()
		q.Set("code", code)
		if st := r.FormValue("state"); st != "" {
			q.Set("state", st)
		}
		u.RawQuery = q.Encode()
		http.Redirect(w, r, u.String(), http.StatusFound)

	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *mockOIDCServer) handleToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}

	code := r.FormValue("code")
	s.mu.Lock()
	entry, ok := s.codes[code]
	if ok {
		delete(s.codes, code)
	}
	s.mu.Unlock()

	if !ok || time.Now().After(entry.ExpiresAt) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
		return
	}

	if entry.CodeChallenge != "" {
		verifier := r.FormValue("code_verifier")
		sum := sha256.Sum256([]byte(verifier))
		computed := base64.RawURLEncoding.EncodeToString(sum[:])
		if computed != entry.CodeChallenge {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant", "error_description": "PKCE verification failed"})
			return
		}
	}

	now := time.Now()
	claims := map[string]any{
		"iss":                s.issuerURL,
		"sub":                entry.OID,
		"aud":                entry.ClientID,
		"exp":                now.Add(1 * time.Hour).Unix(),
		"iat":                now.Unix(),
		"nonce":              entry.Nonce,
		"email":              entry.Email,
		"preferred_username": entry.Email,
		"upn":                entry.Email,
		"name":               entry.Name,
		"oid":                entry.OID,
		"groups":             entry.Groups,
	}

	idToken, err := s.signJWT(claims)
	if err != nil {
		log.Printf("signing JWT failed: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "server_error"})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": idToken,
		"token_type":   "Bearer",
		"expires_in":   3600,
		"id_token":     idToken,
	})
}

func (s *mockOIDCServer) signJWT(claims map[string]any) (string, error) {
	headerBytes, err := json.Marshal(map[string]string{
		"alg": "RS256",
		"typ": "JWT",
		"kid": keyID,
	})
	if err != nil {
		return "", err
	}
	payloadBytes, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	signingInput := base64.RawURLEncoding.EncodeToString(headerBytes) + "." + base64.RawURLEncoding.EncodeToString(payloadBytes)
	digest := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, s.privateKey, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func randomToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func main() {
	listenAddr := flag.String("listen", ":5556", "Address to listen on")
	issuerURL := flag.String("issuer", "http://localhost:5556", "OIDC issuer URL")
	flag.Parse()

	srv, err := newMockOIDCServer(*issuerURL)
	if err != nil {
		log.Fatalf("failed to initialize mock OIDC server: %v", err)
	}

	log.Printf("mock-oidc listening on %s (issuer=%s)", *listenAddr, srv.issuerURL)
	httpSrv := &http.Server{
		Addr:              *listenAddr,
		Handler:           srv.routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	if err := httpSrv.ListenAndServe(); err != nil {
		log.Fatalf("mock-oidc server failed: %v", err)
	}
}

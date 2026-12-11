// Package config loads and validates server configuration from the
// environment.
package config

import (
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	// The runtime image ships no zoneinfo, so MCP_TIMEZONE needs the copy
	// built into the binary.
	_ "time/tzdata"
)

// DefaultPort is the HTTP port used when PORT is not set.
const DefaultPort = 8080

// MinAuthTokenLength is the shortest static bearer token accepted. The
// endpoint faces the internet, so a short or placeholder token is refused
// rather than served. openssl rand -hex 16 produces exactly this length.
const MinAuthTokenLength = 32

// MinOwnerPasswordLength is the shortest MCP_OWNER_PASSWORD accepted. The
// sign-in page faces the internet; the wrong-password lock slows guessing,
// but only a long password makes it hopeless.
const MinOwnerPasswordLength = 16

// deviceNamePrefix prefixes the generated device name when
// OBSIDIAN_DEVICE_NAME is not set.
const deviceNamePrefix = "CrystalCove-"

// Vault describes a single remote vault to sync and serve.
type Vault struct {
	// Name is the remote vault name as shown in Obsidian Sync. It is also
	// used as the local directory name under VaultsDir.
	Name string
	// Password is the vault's end-to-end encryption password. Empty means
	// no password is passed to sync-setup.
	Password string
}

// OAuth configures delegation of MCP authentication to a third-party
// OpenID Connect identity provider (Keycloak, Auth0, Entra ID, ...).
type OAuth struct {
	// Issuer is the provider's public issuer URL; tokens must carry it in
	// their iss claim.
	Issuer string
	// InternalIssuer is where discovery metadata and JWKS are fetched from
	// (e.g. a cluster-internal service URL). Defaults to Issuer.
	InternalIssuer string
	// Audience must appear in the token's aud claim (or azp, the OAuth
	// authorized-party fallback some providers use for client tokens).
	Audience string
	// Scopes are advertised to MCP clients in the protected-resource
	// metadata as scopes_supported.
	Scopes []string
	// RequiredRoles, when non-empty, restricts access to tokens carrying ALL
	// of these roles (from Keycloak realm_access/resource_access, or a flat
	// roles claim), on top of a valid signature and issuer/audience/lifetime.
	// Empty means audience-only — any valid, correctly-audienced token is
	// accepted. Set via OAUTH_REQUIRED_ROLES (comma-separated). This binds the
	// endpoint to specific principals (e.g. an owner role) without depending on
	// which client the token came from.
	RequiredRoles []string
}

// Config holds the full server configuration.
type Config struct {
	// Email and Password authenticate the Obsidian account (ob login).
	// Both are unused when ObsidianAuthToken is set.
	Email    string
	Password string
	// ObsidianAuthToken is an existing obsidian-headless session token. When
	// set, ob login is skipped and ob reads the token from the environment
	// instead, which is the only way to run against an account with MFA on.
	ObsidianAuthToken string
	// DeviceName identifies this client in sync version history.
	DeviceName string
	// Vaults lists the remote vaults to sync and expose over MCP.
	Vaults []Vault
	// VaultsDir is the local directory under which each vault is synced.
	VaultsDir string
	// AuthToken is the static bearer token (API key) accepted on MCP
	// requests. Optional when OAuth is configured.
	AuthToken string
	// OAuth, when non-nil, additionally accepts bearer tokens issued by an
	// OpenID Connect provider.
	OAuth *OAuth
	// PublicURL is this server's canonical external URL, used as the
	// protected-resource identifier in OAuth metadata and as the built-in
	// sign-in's issuer. Required with OAuth or OwnerPassword.
	PublicURL string
	// OwnerPassword turns on the built-in OAuth sign-in. The owner types it
	// on the sign-in page when an MCP client connects.
	OwnerPassword string
	// AuthStoreDir holds the built-in sign-in's registered clients and
	// grants. It sits beside the vaults, never inside one.
	AuthStoreDir string
	// Port is the HTTP listen port.
	Port int
	// ReadOnly leaves out every tool that changes a note.
	ReadOnly bool
	// AllowPermanentDelete lets delete_note remove a note outright instead
	// of moving it to the vault's trash.
	AllowPermanentDelete bool
	// WriteQuiet is how long a note must go unchanged by another device
	// before a tool writes to it; zero turns the wait off.
	WriteQuiet time.Duration
	// WriteMaxWait is the longest a write waits for that before it is
	// refused.
	WriteMaxWait time.Duration
	// Timezone decides which day is today for the daily note tools when a
	// call names no time zone.
	Timezone *time.Location
	// SemanticSearch runs a local embedding model and adds the tools that
	// find notes by meaning.
	SemanticSearch bool
	// SemanticDir holds each vault's saved semantic index.
	SemanticDir string
}

// Getenv is the subset of os.Getenv needed by Load, injectable for tests.
type Getenv func(key string) string

// Load reads configuration from the environment. randSource supplies
// entropy for the generated device name and is typically crypto/rand.Reader.
func Load(getenv Getenv, randSource io.Reader) (*Config, error) {
	cfg := &Config{
		Email:             getenv("OBSIDIAN_EMAIL"),
		Password:          getenv("OBSIDIAN_PASSWORD"),
		ObsidianAuthToken: getenv("OBSIDIAN_AUTH_TOKEN"),
		AuthToken:         getenv("MCP_AUTH_TOKEN"),
	}
	if cfg.ObsidianAuthToken == "" {
		if cfg.Email == "" {
			return nil, errors.New("OBSIDIAN_EMAIL must be set, or OBSIDIAN_AUTH_TOKEN instead of both account credentials")
		}
		if cfg.Password == "" {
			return nil, errors.New("OBSIDIAN_PASSWORD must be set, or OBSIDIAN_AUTH_TOKEN instead of both account credentials")
		}
	}
	oauth, publicURL, err := parseOAuth(getenv)
	if err != nil {
		return nil, err
	}
	cfg.OAuth = oauth
	cfg.PublicURL = publicURL
	if cfg.PublicURL == "" {
		cfg.PublicURL = strings.TrimSuffix(strings.TrimSpace(getenv("MCP_PUBLIC_URL")), "/")
	}
	cfg.OwnerPassword = getenv("MCP_OWNER_PASSWORD")
	if err := checkOwnerPassword(cfg); err != nil {
		return nil, err
	}
	if cfg.AuthToken == "" && cfg.OAuth == nil && cfg.OwnerPassword == "" {
		return nil, errors.New("MCP_AUTH_TOKEN, OAUTH_ISSUER, or MCP_OWNER_PASSWORD must be set: the MCP endpoint is bearer-token protected")
	}
	if cfg.AuthToken != "" && len(cfg.AuthToken) < MinAuthTokenLength {
		return nil, fmt.Errorf("MCP_AUTH_TOKEN must be at least %d characters, got %d: generate one with openssl rand -hex 32",
			MinAuthTokenLength, len(cfg.AuthToken))
	}

	vaults, err := parseVaults(getenv("OBSIDIAN_VAULTS"), getenv("OBSIDIAN_VAULT_PASSWORD"))
	if err != nil {
		return nil, err
	}
	cfg.Vaults = vaults

	cfg.DeviceName = getenv("OBSIDIAN_DEVICE_NAME")
	if cfg.DeviceName == "" {
		name, err := randomDeviceName(randSource)
		if err != nil {
			return nil, err
		}
		cfg.DeviceName = name
	}

	home := getenv("HOME")
	if home == "" {
		home = "/"
	}
	cfg.VaultsDir = getenv("VAULTS_DIR")
	if cfg.VaultsDir == "" {
		cfg.VaultsDir = filepath.Join(home, "vaults")
	}
	cfg.AuthStoreDir = filepath.Join(home, ".crystal-cove")

	if cfg.ReadOnly, err = parseBool(getenv, "MCP_READ_ONLY"); err != nil {
		return nil, err
	}
	if cfg.AllowPermanentDelete, err = parseBool(getenv, "MCP_ALLOW_PERMANENT_DELETE"); err != nil {
		return nil, err
	}
	if cfg.SemanticSearch, err = parseBool(getenv, "MCP_SEMANTIC_SEARCH"); err != nil {
		return nil, err
	}
	cfg.SemanticDir = filepath.Join(cfg.AuthStoreDir, "semantic")

	if cfg.WriteQuiet, err = parseSeconds(getenv, "MCP_WRITE_QUIET_SECONDS", 10); err != nil {
		return nil, err
	}
	if cfg.WriteMaxWait, err = parseSeconds(getenv, "MCP_WRITE_WAIT_SECONDS", 30); err != nil {
		return nil, err
	}

	if cfg.Timezone, err = parseTimezone(getenv); err != nil {
		return nil, err
	}

	cfg.Port = DefaultPort
	if port := getenv("PORT"); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 0 || n > 65535 {
			return nil, fmt.Errorf("PORT must be an integer between 0 and 65535 (0 picks an ephemeral port), got %q", port)
		}
		cfg.Port = n
	}

	return cfg, nil
}

// parseTimezone reads MCP_TIMEZONE, then the TZ variable containers
// conventionally set, and falls back to UTC.
func parseTimezone(getenv Getenv) (*time.Location, error) {
	for _, key := range []string{"MCP_TIMEZONE", "TZ"} {
		name := strings.TrimPrefix(strings.TrimSpace(getenv(key)), ":")
		if name == "" {
			continue
		}
		loc, err := time.LoadLocation(name)
		if err != nil {
			return nil, fmt.Errorf("%s must be a time zone name such as America/New_York or Europe/Berlin, got %q", key, name)
		}
		return loc, nil
	}
	return time.UTC, nil
}

// parseOAuth reads the OAUTH_* / MCP_PUBLIC_URL variables. OAuth is enabled
// by setting OAUTH_ISSUER; OAUTH_AUDIENCE and MCP_PUBLIC_URL are then
// required, OAUTH_INTERNAL_ISSUER and OAUTH_SCOPES optional.
func parseOAuth(getenv Getenv) (*OAuth, string, error) {
	issuer := strings.TrimSuffix(strings.TrimSpace(getenv("OAUTH_ISSUER")), "/")
	if issuer == "" {
		for _, key := range []string{"OAUTH_AUDIENCE", "OAUTH_INTERNAL_ISSUER", "OAUTH_SCOPES", "OAUTH_REQUIRED_ROLES"} {
			if getenv(key) != "" {
				return nil, "", fmt.Errorf("%s is set but OAUTH_ISSUER is not: set OAUTH_ISSUER to enable OAuth", key)
			}
		}
		return nil, "", nil
	}
	if err := checkHTTPSURL("OAUTH_ISSUER", issuer); err != nil {
		return nil, "", err
	}
	o := &OAuth{
		Issuer:         issuer,
		InternalIssuer: strings.TrimSuffix(strings.TrimSpace(getenv("OAUTH_INTERNAL_ISSUER")), "/"),
		Audience:       strings.TrimSpace(getenv("OAUTH_AUDIENCE")),
	}
	if o.InternalIssuer == "" {
		o.InternalIssuer = o.Issuer
	}
	if o.Audience == "" {
		return nil, "", errors.New("OAUTH_AUDIENCE must be set when OAUTH_ISSUER is: tokens are validated against it")
	}
	for _, s := range strings.Split(getenv("OAUTH_SCOPES"), ",") {
		if s = strings.TrimSpace(s); s != "" {
			o.Scopes = append(o.Scopes, s)
		}
	}
	if len(o.Scopes) == 0 {
		o.Scopes = []string{"openid", "profile", "email"}
	}
	for _, r := range strings.Split(getenv("OAUTH_REQUIRED_ROLES"), ",") {
		if r = strings.TrimSpace(r); r != "" {
			o.RequiredRoles = append(o.RequiredRoles, r)
		}
	}
	publicURL := strings.TrimSuffix(strings.TrimSpace(getenv("MCP_PUBLIC_URL")), "/")
	if publicURL == "" {
		return nil, "", errors.New("MCP_PUBLIC_URL must be set when OAUTH_ISSUER is: it is the protected-resource identifier advertised to MCP clients")
	}
	return o, publicURL, nil
}

// checkHTTPSURL requires an https URL. MCP clients are sent to it to sign
// in, so plain http is allowed only on a loopback host, where a local
// server commonly runs without TLS.
func checkHTTPSURL(name, raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return fmt.Errorf("%s must be an http(s) URL, got %q", name, raw)
	}
	if u.Scheme == "http" && !isLoopback(u.Hostname()) {
		return fmt.Errorf("%s must use https, got %q: plain http is allowed only on a loopback host", name, raw)
	}
	return nil
}

// checkOwnerPassword validates the built-in sign-in settings. Only one
// place to sign in is advertised, so it excludes an external provider.
func checkOwnerPassword(cfg *Config) error {
	if cfg.OwnerPassword == "" {
		return nil
	}
	if len(cfg.OwnerPassword) < MinOwnerPasswordLength {
		return fmt.Errorf("MCP_OWNER_PASSWORD must be at least %d characters, got %d",
			MinOwnerPasswordLength, len(cfg.OwnerPassword))
	}
	if cfg.OAuth != nil {
		return errors.New("MCP_OWNER_PASSWORD and OAUTH_ISSUER cannot both be set: use the built-in sign-in or an external identity provider")
	}
	if cfg.PublicURL == "" {
		return errors.New("MCP_PUBLIC_URL must be set when MCP_OWNER_PASSWORD is: MCP clients sign in at that address")
	}
	if err := checkHTTPSURL("MCP_PUBLIC_URL", cfg.PublicURL); err != nil {
		return err
	}
	u, err := url.Parse(cfg.PublicURL)
	if err != nil {
		return fmt.Errorf("MCP_PUBLIC_URL is not a valid URL: %w", err)
	}
	if (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
		return errors.New("MCP_PUBLIC_URL must be the bare origin, like https://vault.example.com, when MCP_OWNER_PASSWORD is set: the sign-in is served at the root")
	}
	return nil
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// parseVaults parses the OBSIDIAN_VAULTS list. Each comma-separated entry is
// either "Name" or "Name:password"; entries without a password fall back to
// sharedPassword.
func parseVaults(list, sharedPassword string) ([]Vault, error) {
	var vaults []Vault
	seen := make(map[string]bool)
	for _, entry := range strings.Split(list, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		name, password := entry, sharedPassword
		if i := strings.Index(entry, ":"); i >= 0 {
			name, password = entry[:i], entry[i+1:]
		}
		name = strings.TrimSpace(name)
		if name == "" {
			return nil, fmt.Errorf("OBSIDIAN_VAULTS entry %q has an empty vault name", entry)
		}
		if strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
			return nil, fmt.Errorf("vault name %q must not contain path separators or be a relative path", name)
		}
		if seen[name] {
			return nil, fmt.Errorf("vault %q is listed more than once in OBSIDIAN_VAULTS", name)
		}
		seen[name] = true
		vaults = append(vaults, Vault{Name: name, Password: password})
	}
	if len(vaults) == 0 {
		return nil, errors.New("OBSIDIAN_VAULTS must list at least one vault (comma-separated, optionally Name:password)")
	}
	return vaults, nil
}

// parseBool reads an optional true/false variable; unset means false.
func parseBool(getenv Getenv, key string) (bool, error) {
	v := strings.TrimSpace(getenv(key))
	if v == "" {
		return false, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("%s must be true or false, got %q", key, v)
	}
	return b, nil
}

// parseSeconds reads an optional whole number of seconds, def when unset.
func parseSeconds(getenv Getenv, key string, def int) (time.Duration, error) {
	v := strings.TrimSpace(getenv(key))
	if v == "" {
		return time.Duration(def) * time.Second, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%s must be a whole number of seconds, 0 or more, got %q", key, v)
	}
	return time.Duration(n) * time.Second, nil
}

// randomDeviceName returns deviceNamePrefix followed by 8 hex characters.
func randomDeviceName(randSource io.Reader) (string, error) {
	buf := make([]byte, 4)
	if _, err := io.ReadFull(randSource, buf); err != nil {
		return "", fmt.Errorf("generating device name: %w", err)
	}
	return deviceNamePrefix + hex.EncodeToString(buf), nil
}

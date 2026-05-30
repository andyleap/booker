// Package config loads booker's runtime configuration from a YAML file plus environment overrides.
package config

import (
	"fmt"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type Config struct {
	// Listen address (e.g., ":8080"). Env: LISTEN_ADDR.
	ListenAddr string `yaml:"listen_addr"`

	// SQLite database file path (typically /data/booker.db). Env: STORAGE_PATH.
	StoragePath string `yaml:"storage_path"`

	// On-disk render cache root (typically /cache). Env: CACHE_PATH.
	CachePath string `yaml:"cache_path"`

	// How long an in-memory manifest is trusted before re-HEADing S3.
	// Env: MANIFEST_TTL (e.g., "5m").
	ManifestTTL time.Duration `yaml:"manifest_ttl"`

	// Admin promotion: any registered user whose username is in this list is auto-promoted.
	AdminUsernames []string `yaml:"admin_usernames"`

	OIDC OIDCConfig `yaml:"oidc"`
	S3   S3Config   `yaml:"s3"`

	// Session signing secret (used for CSRF cookie HMAC). Env: SESSION_SECRET.
	SessionSecret string `yaml:"-"`

	// External base URL used for building absolute links (share URLs, OIDC redirect).
	// Env: BASE_URL.
	BaseURL string `yaml:"base_url"`
}

// OIDCConfig holds the relying-party config for OIDC (Pocket ID or any provider).
type OIDCConfig struct {
	IssuerURL    string   `yaml:"issuer_url"`
	ClientID     string   `yaml:"client_id"`
	ClientSecret string   `yaml:"-"`           // from env; used when AuthMethod=="secret"
	RedirectURL  string   `yaml:"redirect_url"` // optional; defaults to BaseURL + /auth/oidc/callback
	Scopes       []string `yaml:"scopes"`       // defaults to [openid, profile, email]

	// AuthMethod selects how booker authenticates to the OIDC token endpoint.
	//   "secret" (default): standard client_secret (sent via HTTP Basic).
	//   "kube":   Pocket ID Federated Client Credentials — RFC 7523 JWT bearer
	//             assertion using a Kubernetes projected service account token.
	AuthMethod string `yaml:"auth_method"`

	// KubeTokenPath is the path the projected SA token is mounted at when AuthMethod=="kube".
	// Defaults to /var/run/secrets/tokens/pocket-id.
	KubeTokenPath string `yaml:"kube_token_path"`
}

type S3Config struct {
	AccessKey      string `yaml:"-"`
	SecretKey      string `yaml:"-"`
	Region         string `yaml:"region"`
	Bucket         string `yaml:"bucket"`
	Endpoint       string `yaml:"endpoint"`        // e.g., us-east-1.linodeobjects.com
	UsePathBuckets bool   `yaml:"use_path_buckets"`
	// Optional global prefix all book s3_prefix values are joined under.
	Prefix string `yaml:"prefix"`
}

// Load reads a YAML config from path (path may be empty to skip), then applies env overrides,
// then fills in defaults, then validates.
func Load(path string) (*Config, error) {
	c := &Config{}
	if path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read config %s: %w", path, err)
		}
		if err := yaml.Unmarshal(b, c); err != nil {
			return nil, fmt.Errorf("parse config %s: %w", path, err)
		}
	}

	// Env overrides (env wins over YAML).
	if v := os.Getenv("LISTEN_ADDR"); v != "" {
		c.ListenAddr = v
	}
	if v := os.Getenv("STORAGE_PATH"); v != "" {
		c.StoragePath = v
	}
	if v := os.Getenv("CACHE_PATH"); v != "" {
		c.CachePath = v
	}
	if v := os.Getenv("BASE_URL"); v != "" {
		c.BaseURL = v
	}
	if v := os.Getenv("MANIFEST_TTL"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return nil, fmt.Errorf("MANIFEST_TTL=%q: %w", v, err)
		}
		c.ManifestTTL = d
	}
	if v := os.Getenv("ADMIN_USERNAMES"); v != "" {
		c.AdminUsernames = splitAndTrim(v, ",")
	}

	if v := os.Getenv("OIDC_ISSUER_URL"); v != "" {
		c.OIDC.IssuerURL = v
	}
	if v := os.Getenv("OIDC_CLIENT_ID"); v != "" {
		c.OIDC.ClientID = v
	}
	if v := os.Getenv("OIDC_REDIRECT_URL"); v != "" {
		c.OIDC.RedirectURL = v
	}
	if v := os.Getenv("OIDC_SCOPES"); v != "" {
		c.OIDC.Scopes = splitAndTrim(v, ",")
	}
	c.OIDC.ClientSecret = os.Getenv("OIDC_CLIENT_SECRET")
	if v := os.Getenv("OIDC_AUTH_METHOD"); v != "" {
		c.OIDC.AuthMethod = v
	}
	if v := os.Getenv("OIDC_KUBE_TOKEN_PATH"); v != "" {
		c.OIDC.KubeTokenPath = v
	}

	c.S3.AccessKey = os.Getenv("S3_ACCESS_KEY")
	c.S3.SecretKey = os.Getenv("S3_SECRET_KEY")
	if v := os.Getenv("S3_REGION"); v != "" {
		c.S3.Region = v
	}
	if v := os.Getenv("S3_BUCKET"); v != "" {
		c.S3.Bucket = v
	}
	if v := os.Getenv("S3_ENDPOINT"); v != "" {
		c.S3.Endpoint = v
	}
	if v := os.Getenv("S3_PREFIX"); v != "" {
		c.S3.Prefix = v
	}
	if v := os.Getenv("S3_USE_PATH_BUCKETS"); v != "" {
		c.S3.UsePathBuckets = (v == "1" || strings.EqualFold(v, "true"))
	}

	c.SessionSecret = os.Getenv("SESSION_SECRET")

	// Defaults.
	if c.ListenAddr == "" {
		c.ListenAddr = ":8080"
	}
	if c.StoragePath == "" {
		c.StoragePath = "/data/booker.db"
	}
	if c.CachePath == "" {
		c.CachePath = "/cache"
	}
	if c.ManifestTTL == 0 {
		c.ManifestTTL = 5 * time.Minute
	}

	if err := c.Validate(); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *Config) Validate() error {
	if c.SessionSecret == "" {
		return fmt.Errorf("SESSION_SECRET is required")
	}
	if c.BaseURL == "" {
		return fmt.Errorf("base_url is required")
	}
	if c.OIDC.IssuerURL == "" {
		return fmt.Errorf("oidc.issuer_url is required")
	}
	if c.OIDC.ClientID == "" {
		return fmt.Errorf("oidc.client_id is required")
	}
	if c.OIDC.AuthMethod == "" {
		c.OIDC.AuthMethod = "secret"
	}
	switch c.OIDC.AuthMethod {
	case "secret":
		if c.OIDC.ClientSecret == "" {
			return fmt.Errorf("OIDC_CLIENT_SECRET is required when oidc.auth_method=secret")
		}
	case "kube":
		if c.OIDC.KubeTokenPath == "" {
			c.OIDC.KubeTokenPath = "/var/run/secrets/tokens/pocket-id"
		}
	default:
		return fmt.Errorf("oidc.auth_method must be \"secret\" or \"kube\", got %q", c.OIDC.AuthMethod)
	}
	if c.OIDC.RedirectURL == "" {
		c.OIDC.RedirectURL = strings.TrimRight(c.BaseURL, "/") + "/auth/oidc/callback"
	}
	if len(c.OIDC.Scopes) == 0 {
		c.OIDC.Scopes = []string{"openid", "profile", "email"}
	}
	if c.S3.Bucket == "" {
		return fmt.Errorf("S3_BUCKET is required")
	}
	if c.S3.AccessKey == "" || c.S3.SecretKey == "" {
		return fmt.Errorf("S3 credentials are required")
	}
	return nil
}

// IsAdmin reports whether username is in the admin allowlist (case-insensitive).
func (c *Config) IsAdmin(username string) bool {
	for _, a := range c.AdminUsernames {
		if strings.EqualFold(strings.TrimSpace(a), username) {
			return true
		}
	}
	return false
}

func splitAndTrim(s, sep string) []string {
	parts := strings.Split(s, sep)
	out := parts[:0]
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

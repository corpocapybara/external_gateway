package formsession

import "github.com/external_gateway/internal/connectors/sessioncache"

// Sessions caches one session cookie per key (workspace, site, environment);
// the cache itself is shared with other connectors (sessioncache).
type Sessions = sessioncache.Cache[string]

// NewSessions returns an empty session cache whose backoff applies to
// ErrLoginRefused.
func NewSessions() *Sessions { return sessioncache.New[string](ErrLoginRefused) }

// Key builds the cache key for a workspace, site and resolved environment.
func Key(workspace, site, env string) string { return sessioncache.Key(workspace, site, env) }

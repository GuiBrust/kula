package web

import (
	"context"
	"net/http"
	"sync"
	"time"

	"kula/internal/updater"
)

const updateCheckCacheTTL = 5 * time.Minute

type updateChecker struct {
	mu       sync.Mutex
	apiURL   string
	client   *http.Client
	cached   updater.ReleaseInfo
	cachedAt time.Time
	hasCache bool
}

func newUpdateChecker() *updateChecker {
	return &updateChecker{
		apiURL: updater.DefaultLatestReleaseURL,
		client: &http.Client{Timeout: 10 * time.Second},
	}
}

func (s *Server) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.UpdateCheck {
		jsonError(w, "not found", http.StatusNotFound)
		return
	}
	if !s.ollamaMetaLim.Allow(getClientIP(r, s.cfg.TrustProxy)) {
		jsonError(w, "rate limit exceeded", http.StatusTooManyRequests)
		return
	}

	s.updater.mu.Lock()
	if s.updater.hasCache && time.Since(s.updater.cachedAt) < updateCheckCacheTTL {
		cached := s.updater.cached
		s.updater.mu.Unlock()
		writeJSON(w, cached)
		return
	}
	apiURL := s.updater.apiURL
	client := s.updater.client
	s.updater.mu.Unlock()

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	info, err := updater.Check(ctx, client, apiURL, s.cfg.Version, s.cfg.Arch)
	if err != nil {
		writeJSON(w, map[string]any{
			"current_version": s.cfg.Version,
			"check_failed":    true,
		})
		return
	}

	s.updater.mu.Lock()
	s.updater.cached = info
	s.updater.cachedAt = time.Now()
	s.updater.hasCache = true
	s.updater.mu.Unlock()

	writeJSON(w, info)
}

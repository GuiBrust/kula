package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"kula/internal/config"
)

func TestHandleUpdateCheckDisabledReturns404(t *testing.T) {
	srv := NewServer(config.WebConfig{Enabled: true, UI: true, UpdateCheck: false}, config.GlobalConfig{}, nil, nil, t.TempDir(), config.OllamaConfig{})
	req := httptest.NewRequest(http.MethodGet, "/api/update-check", nil)
	rec := httptest.NewRecorder()
	srv.handleUpdateCheck(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestHandleUpdateCheckEnabled(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name": "0.23.0",
			"html_url": "https://github.com/c0m4r/kula/releases/tag/0.23.0",
			"assets":   []any{},
		})
	}))
	defer gh.Close()

	srv := NewServer(config.WebConfig{
		Enabled:     true,
		UI:          true,
		UpdateCheck: true,
		Version:     "0.22.0",
		Arch:        "amd64",
	}, config.GlobalConfig{}, nil, nil, t.TempDir(), config.OllamaConfig{})
	srv.updater.apiURL = gh.URL
	srv.updater.client = gh.Client()

	req := httptest.NewRequest(http.MethodGet, "/api/update-check", nil)
	rec := httptest.NewRecorder()
	srv.handleUpdateCheck(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var got struct {
		CurrentVersion  string `json:"current_version"`
		LatestVersion   string `json:"latest_version"`
		UpdateAvailable bool   `json:"update_available"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.CurrentVersion != "0.22.0" || got.LatestVersion != "0.23.0" || !got.UpdateAvailable {
		t.Fatalf("unexpected response: %+v", got)
	}
}

package plugin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestGitHubDate(t *testing.T) {
	const sha = "0123456789012345678901234567890123456789"
	const stamp = "2026-10-03T12:00:00Z"
	for _, tc := range []struct {
		name, ref string
		replies   map[string]string
		want      string
	}{
		{"latest release", "", map[string]string{"/releases/latest": `{"published_at":"` + stamp + `"}`}, stamp},
		{"pinned release", "v1.0.0", map[string]string{"/releases/tags/v1.0.0": `{"published_at":"` + stamp + `"}`}, stamp},
		{"annotated tag", "v1.0.0", map[string]string{"/git/ref/tags/v1.0.0": `{"object":{"type":"tag","sha":"` + sha + `"}}`, "/git/tags/" + sha: `{"tagger":{"date":"` + stamp + `"}}`}, stamp},
		{"lightweight tag", "", map[string]string{"/tags?per_page=1": `[{"name":"v1.0.0"}]`, "/git/ref/tags/v1.0.0": `{"object":{"type":"commit","sha":"` + sha + `"}}`, "/git/commits/" + sha: `{"committer":{"date":"` + stamp + `"}}`}, stamp},
		{"no release or tag", "", map[string]string{"/tags?per_page=1": `[]`}, ""},
		{"pinned ref never takes latest", "old", map[string]string{"/releases/latest": `{"published_at":"` + stamp + `"}`}, ""},
		{"malformed release", "", map[string]string{"/releases/latest": `not json`}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if body, ok := tc.replies[r.URL.RequestURI()[len("/repos/example/plugin"):]]; ok {
					w.Write([]byte(body))
					return
				}
				http.NotFound(w, r)
			}))
			defer server.Close()
			old := githubAPI
			githubAPI = server.URL
			defer func() { githubAPI = old }()
			spec := "github:example/plugin"
			if tc.ref != "" {
				spec += "#" + tc.ref
			}
			got := githubDate(context.Background(), spec)
			if tc.want == "" {
				if !got.IsZero() {
					t.Fatalf("unexpected date: %v", got)
				}
				return
			}
			want, _ := time.Parse(time.RFC3339, tc.want)
			if !got.Equal(want) {
				t.Fatalf("got %v, want %v", got, want)
			}
		})
	}
}

func TestGitHubReadmeDatePrefersReleaseAndKeepsFallback(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/example/plugin/releases/tags/v1":
			w.Write([]byte(`{"published_at":"2026-10-03T12:00:00Z"}`))
		case "/raw/example/plugin/HEAD/README.md":
			w.Write([]byte("# Remote README"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	api, raw := githubAPI, githubRaw
	githubAPI, githubRaw = server.URL, server.URL+"/raw"
	defer func() { githubAPI, githubRaw = api, raw }()
	spec := "github:example/plugin#v1"
	p, err := Readme(context.Background(), spec)
	if err != nil || p.Updated.Format(time.RFC3339) != "2026-10-03T12:00:00Z" {
		t.Fatalf("uninstalled: %+v, %v", p, err)
	}
	if err := os.MkdirAll(Dir(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(Dir(), "package.json"), []byte(`{"dependencies":{"example-plugin":"github:example/plugin#v1"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	dir := Target(spec)
	t.Cleanup(func() { os.RemoveAll(dir) })
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "README.md")
	if err := os.WriteFile(file, []byte("# Installed README"), 0600); err != nil {
		t.Fatal(err)
	}
	fallback := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(file, fallback, fallback); err != nil {
		t.Fatal(err)
	}
	p, err = Readme(context.Background(), spec)
	if err != nil || p.Readme != "# Installed README" || p.Updated.Format(time.RFC3339) != "2026-10-03T12:00:00Z" {
		t.Fatalf("installed: %+v, %v", p, err)
	}
	// No release (or API access) must keep the installed README's date.
	for _, status := range []int{http.StatusNotFound, http.StatusForbidden, http.StatusServiceUnavailable} {
		failed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) }))
		githubAPI = failed.URL
		p, err = Readme(context.Background(), spec)
		failed.Close()
		if err != nil || !p.Updated.Equal(fallback) {
			t.Fatalf("fallback at %d: %+v, %v", status, p, err)
		}
	}
}

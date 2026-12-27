package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestSettings(t *testing.T) {
	c := loggedIn(t)
	var s Settings
	if res := c.do("GET", "/settings", nil, &s); res.StatusCode != 200 || s.AlertLanguage != En || !strings.Contains(s.AlertSample, "Was down for 3 min") {
		t.Errorf("new server = %d %+v, want English", res.StatusCode, s)
	}
	if res := c.do("PUT", "/settings", map[string]any{"alertLanguage": "th"}, &s); res.StatusCode != 200 || s.AlertLanguage != Th || !strings.Contains(s.AlertSample, "ล่มไป 3 นาที") {
		t.Errorf("change = %d %+v, want Thai", res.StatusCode, s)
	}
	for _, body := range []map[string]any{{}, {"x": 1}, {"alertLanguage": "de"}, {"alertLanguage": ""}, {"alertLanguage": nil}} {
		if res := c.do("PUT", "/settings", body, nil); res.StatusCode != 422 {
			t.Errorf("PUT %v = %d, want 422", body, res.StatusCode)
		}
	}
	if c.do("GET", "/settings", nil, &s); s.AlertLanguage != Th {
		t.Errorf("after refused changes: %s, want th", s.AlertLanguage)
	}
	if res := c.do("PUT", "/settings", map[string]any{"alertLanguage": "en", "x": 1}, &s); res.StatusCode != 200 || s.AlertLanguage != En {
		t.Errorf("with an unknown key too = %d %s, want 200 en", res.StatusCode, s.AlertLanguage)
	}
	// Without DOCKER_HOST automatic monitors are off, whatever is stored, and cannot be changed.
	if err := c.store().SetAutoMonitorMode(t.Context(), "project"); err != nil {
		t.Fatal(err)
	}
	if c.do("GET", "/settings", nil, &s); s.DockerAutoMonitor != DockerAutoMonitorOff || s.DockerConfigured {
		t.Errorf("without Docker = %s configured=%v, want off and false", s.DockerAutoMonitor, s.DockerConfigured)
	}
	if res := c.do("PUT", "/settings", map[string]any{"dockerAutoMonitor": "container", "alertLanguage": "th"}, nil); res.StatusCode != 422 {
		t.Errorf("turning it on without Docker = %d, want 422", res.StatusCode)
	}
	if c.do("GET", "/settings", nil, &s); s.AlertLanguage != En {
		t.Errorf("a refused change still set the language to %s", s.AlertLanguage)
	}
	if res := newClient(t, c.srv).do("GET", "/settings", nil, nil); res.StatusCode != 401 {
		t.Errorf("without login = %d, want 401", res.StatusCode)
	}
}

// A stored value that this version does not know is Thai in every place.
func TestUnknownAlertLanguage(t *testing.T) {
	bodies := make(chan string, 2)
	hook := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies <- string(b)
	}))
	defer hook.Close()
	c := loggedIn(t)
	c.do("POST", "/notifications", map[string]any{"name": "hook", "type": "webhook", "webhook": map[string]any{"url": hook.URL}}, nil)
	for _, stored := range []string{"xx", ""} {
		if err := c.store().SetAlertLanguage(t.Context(), stored); err != nil {
			t.Fatal(err)
		}
		var s Settings
		if c.do("GET", "/settings", nil, &s); s.AlertLanguage != Th || !strings.Contains(s.AlertSample, "ล่มไป") {
			t.Errorf("stored %q: %+v, want Thai", stored, s)
		}
		if res := c.do("POST", "/notifications/1/test", nil, nil); res.StatusCode != 204 {
			t.Fatalf("test message = %d", res.StatusCode)
		}
		if body := <-bodies; !strings.Contains(body, `"language":"th"`) {
			t.Errorf("stored %q: webhook got %s", stored, body)
		}
	}
}

// Test messages use the setting of that moment, and each is in one language while it changes.
func TestTestMessageLanguage(t *testing.T) {
	bodies := make(chan string, 100)
	ntfy := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies <- string(b)
	}))
	defer ntfy.Close()
	c := loggedIn(t)
	c.do("POST", "/notifications", map[string]any{"name": "team", "type": "ntfy", "ntfy": map[string]any{"serverUrl": ntfy.URL, "topic": "t", "auth": "none"}}, nil)
	english := func(body string) bool {
		isEnglish := strings.Contains(body, "[🔔 Test] team") && strings.Contains(body, "This channel can") && strings.Contains(body, "Time (")
		if isEnglish == (strings.Contains(body, "ทดสอบ") || strings.Contains(body, "ช่องทาง") || strings.Contains(body, "เวลา (")) {
			t.Errorf("not in one language: %s", body)
		}
		return isEnglish
	}
	set := func(language string) {
		if res := c.do("PUT", "/settings", map[string]any{"alertLanguage": language}, nil); res.StatusCode != 200 {
			t.Errorf("set %s = %d", language, res.StatusCode)
		}
	}
	send := func() {
		if res := c.do("POST", "/notifications/1/test", nil, nil); res.StatusCode != 204 {
			t.Errorf("test message = %d", res.StatusCode)
		}
	}
	for _, language := range []string{"th", "en", "th"} {
		set(language)
		send()
		if body := <-bodies; english(body) != (language == "en") {
			t.Errorf("set to %s, sent %s", language, body)
		}
	}

	var wg sync.WaitGroup
	wg.Go(func() {
		for i := range 20 {
			set([]string{"en", "th"}[i%2])
		}
	})
	for range 4 {
		wg.Go(func() {
			for range 10 {
				send()
			}
		})
	}
	wg.Wait()
	for range 40 {
		english(<-bodies)
	}
}

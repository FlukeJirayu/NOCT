package api

import "net/url"

// What a read-only API key sees instead of a value that could let it act: anyone with a push
// token can report for that monitor, and headers, bodies and URLs can carry credentials.
// GET /export leaves out the same values, for every credential, unless asked for secrets. Only
// the URL of a monitor keeps its path there for a session or a key with full access: see cutURL.
// TestReadOnlyKeyOperations and TestReadOnlyKeyEvents fail when an answer still has one.

const masked = "***"

// maskURL keeps only the scheme, host and port: the path can be a secret too, as in a push URL
// or a chat webhook. An address it cannot parse is dropped.
func maskURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return (&url.URL{Scheme: u.Scheme, Host: u.Host}).String()
}

func maskMonitor(m *Monitor) {
	if h := m.Http; h != nil {
		h.Url = maskURL(h.Url)
		if h.Body != nil {
			h.Body = new(masked)
		}
		for name := range val(h.Headers) {
			(*h.Headers)[name] = masked
		}
	}
	if m.Metric != nil {
		m.Metric.Url = maskURL(m.Metric.Url)
	}
	if m.Push != nil {
		m.Push = &PushConfig{}
	}
}

func maskNotification(n *Notification) { // toNotification leaves out every other secret
	if n.Webhook != nil {
		n.Webhook.Url = maskURL(n.Webhook.Url)
	}
}

func maskSummary(m MonitorSummary) MonitorSummary {
	if m.Type == Http { // only this type has a URL as its target
		m.Target = maskURL(m.Target)
	}
	return m
}

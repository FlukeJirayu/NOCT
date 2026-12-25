package web

import _ "embed"

// StatusPage is the public status page. It is one file apart from the app, so that a visitor
// loads nothing of the app and it asks the server for nothing but /api/v1/public/status.
//
//go:embed src/status-page.html
var StatusPage []byte

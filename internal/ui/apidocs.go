package ui

import (
	"fmt"
	"net/http"

	"github.com/samkirsch10/command-control/internal/auth"
)

// apiDocsCSP relaxes the UI's policy for the API reference only (D-096):
// Scalar injects styles at run time, several without its nonce, so styles
// need 'unsafe-inline' here. Scripts, connections and fonts stay
// same-origin, so the page can't load code from or talk to anything but
// this server.
const apiDocsCSP = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; " +
	"font-src 'self' data:; connect-src 'self'; worker-src 'self' blob:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"

// apiDocs serves the interactive API reference (D-053, D-096). It needs
// no sign-in: the OpenAPI document is public, and calls still need a
// session or token.
func (u *UI) apiDocs(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Security-Policy", apiDocsCSP)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	theme := ""
	if p, _ := auth.FromContext(r.Context()); p != nil {
		if t := themeOf(&p.User); t != "" {
			theme = ` data-theme="` + t + `"`
		}
	}
	fmt.Fprintf(w, `<!doctype html>
<html lang="en"%[2]s>
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>API reference · command-control</title>
  <link rel="icon" href="/static/favicon.svg" type="image/svg+xml">
</head>
<body>
  <div id="app"></div>
  <script src="/static/vendor/scalar/standalone.js?v=%[1]s"></script>
  <script src="/static/apidocs.js?v=%[1]s"></script>
</body>
</html>
`, u.assetVersion, theme)
}

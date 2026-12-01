// The interactive API reference at /api/docs (D-096): Scalar, reading this
// server's OpenAPI document. Requests from "Test request" go to this server
// only; sign in to the UI first, or paste an API token as the bearer token.
// A color scheme chosen on the Account page wins over the browser's (D-107).
var theme = document.documentElement.dataset.theme;
Scalar.createApiReference('#app', {
  url: '/api/v1/openapi.json',
  withDefaultFonts: false,
  showDeveloperTools: 'never',
  agent: { disabled: true },
  telemetry: false,
  authentication: { preferredSecurityScheme: 'bearerAuth' },
  metaData: { title: 'command-control API' },
  ...(theme ? { forceDarkModeState: theme, hideDarkModeToggle: true } : {}),
});

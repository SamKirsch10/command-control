// The interactive API reference at /api/docs (D-096): Scalar, reading this
// server's OpenAPI document. Requests from "Test request" go to this server
// only; sign in to the UI first, or paste an API token as the bearer token.
Scalar.createApiReference('#app', {
  url: '/api/v1/openapi.json',
  withDefaultFonts: false,
  showDeveloperTools: 'never',
  agent: { disabled: true },
  telemetry: false,
  authentication: { preferredSecurityScheme: 'bearerAuth' },
  metaData: { title: 'command-control API' },
});

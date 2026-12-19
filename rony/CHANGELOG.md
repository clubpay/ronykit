# Changelog

All notable changes to the `rony` module are documented here.

## Unreleased

### Fixed

- **`ReduceState`** now unlocks via `defer`, so a panic in `Reduce` or the callback cannot leave the service lock held.
- **`Server` lifecycle** — `Stop`, `PrintRoutes`, `PrintRoutesCompact`, and `LogEndpoints` no-op if `Start` was never called. `initEdge` no longer appends docs `WithServeFS` onto the long-lived gateway option list (Start/Stop/Start no longer accumulates duplicate mounts).
- **`errs`** — `ErrCode.String`, `ErrCode.HTTPStatus`, and `Error.GetCode` no longer panic on an out-of-range code (they report `unknown` / 500). `Wrap` now copies an `HTTPStatus` override the same way `Builder.Cause` already did. `WrapCode` still does not copy the override, so the new code's default status applies.

### Added

- **TLS listeners** — `WithTLSListener(name, addr, tlsCfg)` is `WithListener` that serves only HTTPS with the given `*tls.Config`. Use `GetCertificate` to reload a renewed certificate without a restart. `Start` returns an error when the config is nil or has no certificate (`Certificates`, `GetCertificate`, or `GetConfigForClient`). The default listener and `WithListener` are unchanged. The fasthttp gateway has the matching option `fasthttp.WithTLS(cfg)`; its `Start` returns `fasthttp.ErrTLSNoCertificate` for a config with no certificate. Cancel-on-disconnect keeps working over TLS (the watcher unwraps `tls.Conn`).
- **Named listeners** — `WithListener(name, addr)` adds another HTTP gateway with the default gateway's settings, without API docs, `WithServerFS`, or the reverse proxy. `OnListener(names...)` (unary), `StreamOnListener(names...)`, and `RelayOnListener(names...)` bind a route to named listeners; `DefaultListener` keeps it on the default listener too. A named listener serves only its bound routes, and unbound routes stay on the default listener. `Start` returns an error for a binding to an unknown listener, and for an empty, reserved, or duplicate listener name or an empty address. Servers without `WithListener` build one gateway with the same options as before.
- **`RelayCtx`** and **`SRelayCtx`** — relay-only handler context (no envelope output helpers). Exposes `Relay()`, `InputBody()`, `RESTConn()`, `IsWebSocketUpgrade()`.
- **`WithRelay`** setup option and **`registerRelay`** registration path (`setup_relay.go`). Separate from `WithUnary` / `WithRawUnary`; success never auto-`Send()`s a JSON envelope.
- Route helpers: **`RelayALL`**, **`RelayGET`**, **`RelayPOST`**, etc., plus **`RelayMiddleware`**, **`RelayDecoder`**, **`RelayName`**, **`RelayDeprecated`**.

### Notes

- Relay routes **must** use `WithRelay` + `RelayCtx`. Do not use `WithUnary` for passthrough proxy endpoints — `UnaryCtx` has no relay API by design.

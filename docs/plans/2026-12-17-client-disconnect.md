# Opt-in client disconnect cancellation

Keep existing handlers detached by default. A gateway can opt in before tracing,
or a handler can opt in before it passes its context downstream. Returning
normally removes the watch without canceling the captured context.

1. Reproduce the missing signal in `std/gateways/fasthttp/disconnect_test.go`
   with a real TCP client and Kit handler. Check normal return and keep-alive
   reuse as well as an abort while blocked.
2. Add `CancelWhenClientLeaves` in `kit/ctx.go` and `rony/context.go`. Use
   an optional connection capability, preserve the parent context, and stop
   subscriptions before pool reuse. Test unsupported connections and cleanup.
3. Share Linux socket readiness and WebSocket close notification in
   `kit/disconnect`. Wire gateway options in `std/gateways/{fasthttp,fastws,silverhttp,mcp}`.
   SilverHTTP needs an opt-in listener adapter; MCP uses the SDK call context.
4. Run `go test -race` and `go vet` on the changed modules. Stress simultaneous
   disconnects, pipeline traffic and pool reuse. Compare allocations with and
   without monitoring. Document transport limits in `kit/README.MD`.

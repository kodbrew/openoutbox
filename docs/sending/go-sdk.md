---
description: Send mail from Go with the github.com/kodbrew/openoutbox/sdk/openoutbox module.
---

# Go SDK

The Go SDK is its own Go module, `github.com/kodbrew/openoutbox/sdk/openoutbox` (source: `sdk/openoutbox` in the
repository). It needs Go 1.26 or newer.

[![Go Reference](https://pkg.go.dev/badge/github.com/kodbrew/openoutbox/sdk/openoutbox.svg)](https://pkg.go.dev/github.com/kodbrew/openoutbox/sdk/openoutbox)

```sh
go get github.com/kodbrew/openoutbox/sdk/openoutbox@latest
```

```go
import "github.com/kodbrew/openoutbox/sdk/openoutbox"
```

The module does not depend on the server's module: its only dependencies are Connect and protobuf. The client code it
uses is generated from the same `proto/openoutbox/v1/mail.proto` as the server's, and CI checks that both copies match.
Its versions are tagged `sdk/openoutbox/vX.Y.Z`, separately from the server's `vX.Y.Z`.

It is licensed under Apache 2.0. It generates the idempotency key when you give none, retries network errors and
`unavailable` answers with the same key, and returns one error type. Your application keeps no queue or retry state.

## Send

```go
m := openoutbox.New(openoutbox.Config{
	APIKey:  os.Getenv("OPENOUTBOX_API_KEY"), // oobs_live_... or oobs_test_...
	BaseURL: "https://mail.example.com",
})

res, err := m.Send(ctx, openoutbox.Message{
	From:     openoutbox.Address{Email: "no-reply@example.com", Name: "Shop"},
	To:       []openoutbox.Address{{Email: "veli@example.com"}},
	Subject:  "Your receipt",
	HTML:     html,
	Text:     text,
	Priority: openoutbox.Transactional,
})
if err != nil {
	var e *openoutbox.Error
	if errors.As(err, &e) {
		log.Printf("code=%s reason=%s unavailable=%v", e.Code, e.Reason, e.Unavailable)
	}
	return err
}
fmt.Println(res.MessageID, res.Status) // status: queued, test or suppressed
```

## Config

| Field | Default |
|---|---|
| `APIKey` | none. A token secret. |
| `BaseURL` | `http://openoutbox:8080` (a service named `openoutbox` on a shared container network) |
| `HTTPClient` | an `http.Client` with a 10 second timeout |
| `Retries` | 3 extra attempts |
| `RetryBase` | 200 ms, then multiplied by 4 each time |

Always set `BaseURL`. The default is plain HTTP and only fits a private container network. Anywhere else, use an
`https://` URL: the token secret travels in the `Authorization: Bearer` header of every request.

## Message

`IdempotencyKey` (optional), `From`, `To`, `ReplyTo`, `Subject`, `HTML`, `Text`, `Attachments`, `Priority`
(`Default`, `Critical`, `Transactional`, `Bulk`), `Tags`, `OnBehalfOf`.

Do not put personal data in `Tags`: every admin UI user sees them, and they are kept longer than addresses (see
[the API fields](/sending/api/)).

## Events

```go
events, next, err := m.Events(ctx, cursor, 100) // cursor "" starts from the oldest kept
```

Each event has `ID`, `MessageID`, `Type`, `Detail` and `OccurredAt`. Store `next` and pass it on the next call.

## Suppression

```go
entries, err := m.GetSuppression(ctx, "veli@example.com") // empty when the address is not suppressed
```

Each entry has `SenderDomain`, `Reason` (`bounce`, `transient`, `complaint` or `manual`), `CreatedAt` and `ExpiresAt`
(zero when permanent). It needs the `read` scope and covers only the application's own sender domains (see
[Feedback and suppression](/concepts/feedback/)).

To lift a bounce suppression when a user asks for delivery to resume:

```go
removed, err := m.RemoveSuppression(ctx, "veli@example.com") // 0 when there was nothing to lift
```

It needs a live token with the `suppressions:write` scope. It removes only bounce and transient entries of the
application's own sender domains; complaints are an operator's decision.

## Identity

```go
id, err := m.GetIdentity(ctx) // scope read; test tokens work too
// id.App.Slug, id.Mode ("live" or "test"), id.Scopes, id.DefaultFrom (nil when none), id.Senders
for _, s := range id.Senders {
	if s.Sendable {
		// s.Pattern: "no-reply@shop.example", "*@shop.example" or "noreply-*@shop.example"
	}
}
```

Each sender has `Pattern`, `Domain`, `Status` (`pending`, `verifying`, `ready`, `broken`, `external`; `""` for a
domain that was never registered), `Detail` and `Sendable`. See [Identity](/sending/api/#identity) for what
`Sendable` means and which senders are left out.

## Errors

`*openoutbox.Error` has `Code` (the Connect code), `Reason` (see the [API errors](/sending/api/#errors)) and
`Unavailable`. `Unavailable` is true when the service could not be reached after all retries. Nothing is queued twice.

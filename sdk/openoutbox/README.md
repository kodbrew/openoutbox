# OpenOutbox Go SDK

[![Go Reference](https://pkg.go.dev/badge/github.com/kodbrew/openoutbox/sdk/openoutbox.svg)](https://pkg.go.dev/github.com/kodbrew/openoutbox/sdk/openoutbox)

The Go client for [OpenOutbox](https://github.com/kodbrew/openoutbox), a self-hosted mail sending service on Amazon SES.

```sh
go get github.com/kodbrew/openoutbox/sdk/openoutbox@latest
```

```go
import "github.com/kodbrew/openoutbox/sdk/openoutbox"

c, err := openoutbox.New(openoutbox.Config{
	APIKey:  os.Getenv("OPENOUTBOX_API_KEY"), // oobs_live_... or oobs_test_...
	BaseURL: "https://mail.example.com",
})
if err != nil {
	return err // a malformed key or a BaseURL it does not accept
}

res, err := c.Send(ctx, openoutbox.Message{
	From:     openoutbox.Address{Email: "no-reply@example.com", Name: "Shop"},
	To:       []openoutbox.Address{{Email: "veli@example.com"}},
	Subject:  "Your receipt",
	HTML:     html,
	Text:     text,
	Priority: openoutbox.Transactional,
})
```

The SDK generates the idempotency key when you give none, retries network errors, timeouts and the codes `unavailable`,
`deadline_exceeded`, `unknown` and `aborted` with the same key, and returns one error type. Your application keeps no
queue or retry state.

`BaseURL` must use `https`: the token travels in the `Authorization` header of every request. Plain `http` is accepted
only for `localhost`, `127.0.0.1` and `::1`, or when you opt in with `AllowInsecureHTTP: true`, for example for
`http://openoutbox:8080` on a private container network.

**Security:** Go SDK before 0.3.0 followed redirects. On a same-host https→http redirect, or a redirect to a subdomain, it
sent the API key (and on 307/308 the message body) in cleartext. Upgrade. 0.3.0 refuses every redirect in all SDKs.

Upgrading from 0.2: see the [changelog](https://github.com/kodbrew/openoutbox/blob/master/CHANGELOG.md) (`New` returns
an error, `Events` is `ListEvents`, `Result` is `SendResult`, `Event.ID` is `Event.EventID`, and `BaseURL` is required).

This is its own Go module. It does not depend on the server's module; the client code in `internal/gen` is generated
from the same proto file as the server's (`make gen` in the repository root). Versions are tagged
`sdk/openoutbox/vX.Y.Z`.

Full guide: <https://kodbrew.github.io/openoutbox/sending/go-sdk/>

## License

Apache-2.0

# OpenOutbox Go SDK

[![Go Reference](https://pkg.go.dev/badge/github.com/kodbrew/openoutbox/sdk/openoutbox.svg)](https://pkg.go.dev/github.com/kodbrew/openoutbox/sdk/openoutbox)

The Go client for [OpenOutbox](https://github.com/kodbrew/openoutbox), a self-hosted mail sending service on Amazon SES.

```sh
go get github.com/kodbrew/openoutbox/sdk/openoutbox@latest
```

```go
import "github.com/kodbrew/openoutbox/sdk/openoutbox"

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
```

The SDK generates the idempotency key when you give none, retries network errors and `unavailable` answers with the same
key, and returns one error type. Your application keeps no queue or retry state.

This is its own Go module. It does not depend on the server's module; the client code in `internal/gen` is generated
from the same proto file as the server's (`make gen` in the repository root). Versions are tagged
`sdk/openoutbox/vX.Y.Z`.

Full guide: <https://kodbrew.github.io/openoutbox/sending/go-sdk/>

## License

Apache-2.0

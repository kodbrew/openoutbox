package api_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"connectrpc.com/connect"

	mailv1 "github.com/kodbrew/openoutbox/gen/openoutbox/v1"
	"github.com/kodbrew/openoutbox/gen/openoutbox/v1/mailv1connect"
	"github.com/kodbrew/openoutbox/internal/api"
	"github.com/kodbrew/openoutbox/internal/token"
)

func domainClient(t *testing.T, e *env, secret string) mailv1connect.DomainServiceClient {
	mux := http.NewServeMux()
	mux.Handle(api.DomainHandler(&api.Server{Store: e.st, Log: discard()}))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return mailv1connect.NewDomainServiceClient(http.DefaultClient, srv.URL, connect.WithInterceptors(connect.UnaryInterceptorFunc(
		func(next connect.UnaryFunc) connect.UnaryFunc {
			return func(ctx context.Context, r connect.AnyRequest) (connect.AnyResponse, error) {
				r.Header().Set("Authorization", "Bearer "+secret)
				return next(ctx, r)
			}
		})))
}

func TestDomainService(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	pg, _ := e.st.AppBySlug(ctx, "platform")
	if err := e.st.AllowZone(ctx, "platform", "acme.example"); err != nil {
		t.Fatal(err)
	}
	_, admin, _ := e.st.CreateToken(ctx, pg.ID, token.Live, []string{"read", "domains:write"}, "", nil)
	c := domainClient(t, e, admin)

	res, err := c.RegisterSender(ctx, connect.NewRequest(&mailv1.RegisterSenderRequest{Address: "billing@acme.example"}))
	if err != nil {
		t.Fatal(err)
	}
	// acme.example was set ready in newEnv: the sender is ready at once.
	if res.Msg.Sender.Status != mailv1.DomainStatus_DOMAIN_STATUS_READY || res.Msg.Sender.Domain != "acme.example" {
		t.Fatalf("register = %+v", res.Msg.Sender)
	}
	got, err := c.GetSender(ctx, connect.NewRequest(&mailv1.GetSenderRequest{Address: "billing@acme.example"}))
	if err != nil || got.Msg.Sender.Address != "billing@acme.example" {
		t.Fatalf("get = %+v %v", got, err)
	}
	list, err := c.ListSenders(ctx, connect.NewRequest(&mailv1.ListSendersRequest{}))
	if err != nil || len(list.Msg.Senders) != 1 { // the *@acme.example rule is not an exact sender
		t.Fatalf("list = %+v %v", list, err)
	}
	for addr, want := range map[string]string{"x@globex.example": "zone_not_allowed", "nope": "invalid_address"} {
		_, err := c.RegisterSender(ctx, connect.NewRequest(&mailv1.RegisterSenderRequest{Address: addr}))
		if _, r := codeReason(err); r != want {
			t.Errorf("%s: %v, want %s", addr, err, want)
		}
	}
	// A token without domains:write cannot register.
	sendOnly := domainClient(t, e, e.secret["platform"])
	if _, err := sendOnly.RegisterSender(ctx, connect.NewRequest(&mailv1.RegisterSenderRequest{Address: "a@acme.example"})); err == nil {
		t.Fatal("registered without domains:write")
	} else if code, _ := codeReason(err); code != connect.CodePermissionDenied {
		t.Fatalf("code = %v", code)
	}
}

package fake

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/47vigen/fakeGateway/core"
)

func TestMain(m *testing.M) {
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	os.Exit(m.Run())
}

func newTestApp() http.Handler {
	h, _ := core.Handler(&Vendor{token: "tok"}, "http://gw.test", core.Behaviour{DefaultOutcome: core.OutcomeManual})
	return h
}

func do(h http.Handler, path, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func create(t *testing.T, h http.Handler) string {
	t.Helper()
	w := do(h, "/payments", "tok", `{"amount":1000,"callbackUrl":"https://shop.test/back","title":"test"}`)
	var got struct{ ID, PayURL string }
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.ID == "" || got.PayURL != "http://gw.test/pay/"+got.ID {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	return got.ID
}

// press sends the payment page's form and returns where the browser goes.
func press(h http.Handler, id, outcome string) string {
	req := httptest.NewRequest("POST", "/pay/"+id, strings.NewReader(url.Values{"outcome": {outcome}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w.Header().Get("Location")
}

func TestOnlyAPaidPaymentVerifiesPaid(t *testing.T) {
	h := newTestApp()
	for outcome, want := range map[string]string{"": `{"paid":false}`, "cancel": `{"paid":false}`, "pay": `{"paid":true}`} {
		id := create(t, h)
		if outcome != "" {
			if got := press(h, id, outcome); got != "https://shop.test/back?id="+id {
				t.Errorf("%s returns to %q", outcome, got)
			}
		}
		for range 2 {
			if w := do(h, "/payments/"+id+"/verify", "tok", `{"amount":1000}`); w.Code != 200 || strings.TrimSpace(w.Body.String()) != want {
				t.Errorf("%q verifies %d %s, want %s", outcome, w.Code, w.Body, want)
			}
		}
	}
}

func TestRefusals(t *testing.T) {
	h := newTestApp()
	id := create(t, h)
	press(h, id, "pay")
	for name, tc := range map[string]struct {
		path, token, body string
		status            int
	}{
		"create with a wrong token": {"/payments", "nope", `{"amount":1000,"callbackUrl":"x"}`, 401},
		"create without an amount":  {"/payments", "tok", `{"callbackUrl":"x"}`, 422},
		"create without a callback": {"/payments", "tok", `{"amount":1000}`, 422},
		"verify with a wrong token": {"/payments/" + id + "/verify", "nope", `{"amount":1000}`, 401},
		"verify another amount":     {"/payments/" + id + "/verify", "tok", `{"amount":999}`, 409},
		"verify an unknown payment": {"/payments/nope/verify", "tok", `{"amount":1000}`, 404},
	} {
		if w := do(h, tc.path, tc.token, tc.body); w.Code != tc.status {
			t.Errorf("%s: %d %s, want %d", name, w.Code, w.Body, tc.status)
		}
	}
}

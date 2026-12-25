// Package fake is a gateway of its own that imitates no real provider: a
// create, a payment page, a GET back to the merchant and a verify. Use it when
// a test needs a payment, not one vendor's behaviour.
package fake

import (
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/47vigen/fakeGateway/core"
)

type Vendor struct {
	token string
	c     *core.Core
}

// New reads TOKEN (default "fake-token"), the bearer every call carries.
func New() *Vendor {
	t := os.Getenv("TOKEN")
	if t == "" {
		t = "fake-token"
	}
	return &Vendor{token: t}
}

func (v *Vendor) Name() string { return "fake" }

func (v *Vendor) Routes(mux *http.ServeMux, c *core.Core) {
	v.c = c
	mux.HandleFunc("POST /payments", v.create)
	mux.HandleFunc("POST /payments/{id}/verify", v.verify)
	mux.HandleFunc("GET /pay/{id}", func(w http.ResponseWriter, r *http.Request) {
		c.PayPage(w, r.PathValue("id"), "", nil)
	})
	mux.HandleFunc("POST /pay/{id}", func(w http.ResponseWriter, r *http.Request) {
		c.PaySubmit(w, r, r.PathValue("id"))
	})
}

// Callback says which payment came back, never whether it was paid: verify does.
func (v *Vendor) Callback(o core.Order) core.Callback {
	return core.Callback{URL: o.CallbackURL, Fields: map[string]string{"id": o.ID}}
}

type view struct {
	ID          string          `json:"id"`
	Amount      int64           `json:"amount"`
	State       core.State      `json:"state"`
	CallbackURL string          `json:"callback_url"`
	PayURL      string          `json:"pay_url"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
	Request     json.RawMessage `json:"request"`
	Calls       map[string]int  `json:"calls"`
}

func (v *Vendor) View(o core.Order) any {
	return view{
		ID: o.ID, Amount: o.Amount, State: o.State, CallbackURL: o.CallbackURL, PayURL: v.payURL(o.ID),
		CreatedAt: o.CreatedAt, UpdatedAt: o.UpdatedAt, Request: o.Request, Calls: o.Calls,
	}
}

func (v *Vendor) payURL(id string) string { return v.c.PublicBaseURL + "/pay/" + id }

func failure(w http.ResponseWriter, status int, message string) {
	core.WriteJSON(w, status, map[string]string{"error": message})
}

// refused answers a forced status or a wrong token, and reports whether it did.
func (v *Vendor) refused(w http.ResponseWriter, r *http.Request, b core.Behaviour, op string) bool {
	b.Wait()
	if n, err := strconv.Atoi(b.Force[op]); err == nil && n >= 100 && n <= 599 {
		failure(w, n, "forced fault from the fake gateway control API")
		return true
	}
	if r.Header.Get("Authorization") != "Bearer "+v.token {
		failure(w, http.StatusUnauthorized, "invalid token")
		return true
	}
	return false
}

func (v *Vendor) create(w http.ResponseWriter, r *http.Request) {
	b := v.c.Behaviour()
	if v.refused(w, r, b, "create") {
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, core.MaxBody))
	var req struct {
		Amount      int64  `json:"amount"`
		CallbackURL string `json:"callbackUrl"`
		Title       string `json:"title"`
	}
	if err != nil || json.Unmarshal(body, &req) != nil || req.Amount <= 0 || req.CallbackURL == "" {
		failure(w, http.StatusUnprocessableEntity, "amount and callbackUrl are required")
		return
	}
	now := time.Now()
	// Random, not a sequence: a restart forgets the orders, and a merchant must never see an id twice.
	o := core.Order{
		ID: rand.Text(), Amount: req.Amount, State: b.Initial(core.Pending), CallbackURL: req.CallbackURL,
		Items: []core.Item{{Name: req.Title, Quantity: 1, Price: req.Amount, Total: req.Amount}},
		Calls: map[string]int{"create": 1}, Request: json.RawMessage(body), CreatedAt: now, UpdatedAt: now,
	}
	v.c.Create(o)
	core.WriteJSON(w, http.StatusOK, map[string]string{"id": o.ID, "payUrl": v.payURL(o.ID)})
}

// verify answers whether the payment was paid for that amount, as often as asked.
func (v *Vendor) verify(w http.ResponseWriter, r *http.Request) {
	if v.refused(w, r, v.c.Behaviour(), "verify") {
		return
	}
	var req struct {
		Amount int64 `json:"amount"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, core.MaxBody)).Decode(&req); err != nil {
		failure(w, http.StatusUnprocessableEntity, "amount is required")
		return
	}
	o, ok := v.c.Update(r.PathValue("id"), func(o *core.Order) { o.Count("verify") })
	switch {
	case !ok:
		failure(w, http.StatusNotFound, "unknown payment")
	case o.Amount != req.Amount:
		failure(w, http.StatusConflict, "another amount")
	default:
		core.WriteJSON(w, http.StatusOK, map[string]bool{"paid": o.State == core.Settled})
	}
}

package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/kisshot/falky/server/internal/api"
	"github.com/kisshot/falky/server/internal/identity"
	"github.com/kisshot/falky/server/internal/identity/passkeytest"
)

// forwarded sends every request as the reverse proxy would for a client at ip.
type forwarded struct {
	next http.RoundTripper
	ip   string
}

func (f forwarded) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("X-Forwarded-For", "198.51.100.7, "+f.ip)
	return f.next.RoundTrip(r)
}

func TestAdminInvitationListShowsWhoRedeemedAndFromWhere(t *testing.T) {
	var calls atomic.Int32
	geo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var query struct{ IP string }
		if err := json.NewDecoder(r.Body).Decode(&query); err != nil || query.IP != "8.8.8.8" {
			t.Errorf("unexpected GeoIP lookup for %q: %v", query.IP, err)
		}
		calls.Add(1)
		if _, err := io.WriteString(w, `{"countryCode":"UA","city":"Kyiv"}`); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(geo.Close)

	p := startPublicWithGeoIP(t, geo.URL)
	a := newAdmin(t, p, "Admin")
	enrollFrom := func(name, ip string) string {
		_, c := p.browserWithHTTP(t)
		c.Transport = forwarded{next: c.Transport, ip: ip}
		return enrollAccount(t, p, c, name, passkeytest.New(t)).Session.Visitor.ID
	}
	first := enrollFrom("First", "8.8.8.8")
	second := enrollFrom("Second", "8.8.8.8")
	home := enrollFrom("Home", "192.168.1.2")
	_, stranger := p.browserWithHTTP(t)
	stranger.Transport = forwarded{next: stranger.Transport, ip: "9.9.9.9"}
	if refused := adminCall(t, p, stranger, "POST", "/api/accounts/registration/finish", map[string]any{"ceremonyId": "unknown", "credential": map[string]any{}}); refused.status < 400 {
		t.Fatalf("registration without a ceremony answered %d", refused.status)
	}
	if calls.Load() != 1 {
		t.Fatalf("two registrations sharing an address and one refused made %d lookups, want 1", calls.Load())
	}
	pending, err := p.identity.CreateInvitation(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	saved, err := p.identity.Invitations(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, invitation := range saved {
		if r := invitation.Redemption; r != nil && (r.AccountID == first || r.AccountID == second) && r.Location != (identity.Location{CountryCode: "UA", City: "Kyiv"}) {
			t.Errorf("registration from 8.8.8.8 saved the location %+v, want Kyiv", r.Location)
		}
	}
	// The GeoIP client still has 8.8.8.8 cached, so only a saved value that
	// differs from the lookup shows that the list serves what is saved.
	if err := p.identity.SetRedeemerLocation(t.Context(), first, identity.Location{CountryCode: "PL", City: "Warsaw"}); err != nil {
		t.Fatal(err)
	}
	want := map[string]api.AdminInvitationRedemption{
		a.adminID: {AccountName: "Admin"},
		first:     {AccountName: "First", Ip: "8.8.8.8", Location: &api.SignInLocation{CountryCode: "PL", City: "Warsaw"}},
		second:    {AccountName: "Second", Ip: "8.8.8.8", Location: &api.SignInLocation{CountryCode: "UA", City: "Kyiv"}},
		home:      {AccountName: "Home", Ip: "192.168.1.2"},
	}
	for range 2 {
		res := adminCall(t, p, a.admin, "GET", "/api/admin/invitations", nil)
		res.want(t, "list invitations", 200, "")
		var list api.AdminInvitationList
		res.decode(t, &list)
		if len(list.Invitations) != len(want)+1 {
			t.Fatalf("invitations = %s", res.body)
		}
		for _, invitation := range list.Invitations {
			got := invitation.Redemption
			if invitation.Id == pending.ID {
				if invitation.Redeemed || got != nil {
					t.Errorf("pending invitation = %s, want no redemption", res.body)
				}
				continue
			}
			if got == nil || got.At.IsZero() {
				t.Fatalf("redeemed invitation lacks its redemption: %s", res.body)
			}
			expected, ok := want[got.AccountId]
			if !ok || got.AccountName != expected.AccountName || got.Ip != expected.Ip || (got.Location == nil) != (expected.Location == nil) || got.Location != nil && *got.Location != *expected.Location {
				t.Errorf("redemption = %+v (location %+v), want %+v", *got, got.Location, expected)
			}
		}
	}
	if calls.Load() != 1 {
		t.Errorf("listing made %d lookups, want the saved locations", calls.Load()-1)
	}
}

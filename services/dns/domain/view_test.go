package domain_test

import (
	"testing"

	dnspb "github.com/nebius/gosdk/proto/nebius/dns/v1"
)

// TestFindZoneNetworkView: zones are private to one network, so a resolver
// acting for a network sees only that network's zones.
func TestFindZoneNetworkView(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	first := done(t)(e.createZone(t.Context(), "", "my.example.", networkID, 0))
	second := done(t)(e.createZone(t.Context(), "", "my.example.", network2ID, 0))
	e.newRecord(t, first, "www", dnspb.RecordSpec_A, "10.0.0.1")
	e.newRecord(t, second, "www", dnspb.RecordSpec_A, "10.0.0.2")
	other := done(t)(e.createZone(t.Context(), "", "only2.example.", network2ID, 0))

	tests := []struct {
		name    string
		query   string
		network string
		wantID  string // "" = no zone
		wantA   string // data of the www A record, "" = not checked
	}{
		{name: "no view picks the oldest", query: "www.my.example.", network: "", wantID: first, wantA: "10.0.0.1"},
		{name: "first network", query: "www.my.example.", network: networkID, wantID: first, wantA: "10.0.0.1"},
		{name: "second network", query: "www.my.example.", network: network2ID, wantID: second, wantA: "10.0.0.2"},
		{name: "second network own zone", query: "x.only2.example.", network: network2ID, wantID: other},
		{name: "first network has no such zone", query: "x.only2.example.", network: networkID, wantID: ""},
		{name: "no view sees every network", query: "x.only2.example.", network: "", wantID: other},
		{name: "unknown network", query: "www.my.example.", network: "vpcnetwork-e00nope", wantID: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			zd, ok, err := e.svc.FindZone(t.Context(), tt.query, tt.network)
			if err != nil {
				t.Fatalf("FindZone(%q, %q): %v", tt.query, tt.network, err)
			}
			if (tt.wantID != "") != ok {
				t.Fatalf("FindZone(%q, %q) ok = %v, want %v", tt.query, tt.network, ok, tt.wantID != "")
			}
			if !ok {
				return
			}
			if got := zd.Zone.GetMetadata().GetId(); got != tt.wantID {
				t.Errorf("FindZone(%q, %q) zone = %s, want %s", tt.query, tt.network, got, tt.wantID)
			}
			if tt.wantA == "" {
				return
			}
			var got []string
			for _, r := range zd.Records {
				if r.GetSpec().GetRelativeName() == "www" && r.GetSpec().GetType() == dnspb.RecordSpec_A {
					got = append(got, r.GetSpec().GetData())
				}
			}
			if len(got) != 1 || got[0] != tt.wantA {
				t.Errorf("FindZone(%q, %q) www A = %v, want [%s]", tt.query, tt.network, got, tt.wantA)
			}
		})
	}
}

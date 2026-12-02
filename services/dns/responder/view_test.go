package responder_test

import (
	"testing"

	"github.com/miekg/dns"

	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"
	dnspb "github.com/nebius/gosdk/proto/nebius/dns/v1"

	"github.com/kfirgollan/NebiusMocker/services/dns/domain"
	"github.com/kfirgollan/NebiusMocker/services/dns/responder"
)

func viewZone(id, ip string) domain.ZoneData {
	return domain.ZoneData{
		Zone: &dnspb.Zone{
			Metadata: &commonpb.ResourceMetadata{Id: id},
			Spec:     &dnspb.ZoneSpec{DomainName: zoneDomain},
		},
		Records: []*dnspb.Record{rec("www", dnspb.RecordSpec_A, 60, ip)},
	}
}

func viewOption(code uint16, data string) *dns.EDNS0_LOCAL {
	return &dns.EDNS0_LOCAL{Code: code, Data: []byte(data)}
}

func TestNetworkView(t *testing.T) {
	t.Parallel()
	const net1, net2 = "vpcnetwork-e00test000000000001", "vpcnetwork-e00test000000000002"
	src := &fakeSource{
		zone:  viewZone("dnszone-default", "10.0.0.100"),
		views: map[string]domain.ZoneData{net1: viewZone("dnszone-1", "10.0.0.1"), net2: viewZone("dnszone-2", "10.0.0.2")},
	}
	addr := start(t, src)

	tests := []struct {
		name     string
		option   *dns.EDNS0_LOCAL // nil = no option
		wantRC   int
		wantAddr string
	}{
		{name: "no option sees the default", wantRC: dns.RcodeSuccess, wantAddr: "10.0.0.100"},
		{name: "first network", option: viewOption(responder.NetworkViewOption, net1), wantRC: dns.RcodeSuccess, wantAddr: "10.0.0.1"},
		{name: "second network", option: viewOption(responder.NetworkViewOption, net2), wantRC: dns.RcodeSuccess, wantAddr: "10.0.0.2"},
		{name: "network without the zone", option: viewOption(responder.NetworkViewOption, "vpcnetwork-e00other"), wantRC: dns.RcodeRefused},
		{name: "empty data", option: viewOption(responder.NetworkViewOption, ""), wantRC: dns.RcodeFormatError},
		{name: "not a network ID", option: viewOption(responder.NetworkViewOption, "project-e00x"), wantRC: dns.RcodeFormatError},
		{name: "other option code is ignored", option: viewOption(65002, net1), wantRC: dns.RcodeSuccess, wantAddr: "10.0.0.100"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := new(dns.Msg)
			m.SetQuestion("www."+zoneDomain, dns.TypeA)
			m.SetEdns0(4096, false)
			if tt.option != nil {
				opt := m.IsEdns0()
				opt.Option = append(opt.Option, tt.option)
			}
			resp := exchange(t, "udp", addr, m)
			if resp.Rcode != tt.wantRC {
				t.Fatalf("rcode = %s, want %s", dns.RcodeToString[resp.Rcode], dns.RcodeToString[tt.wantRC])
			}
			if tt.wantAddr == "" {
				return
			}
			if len(resp.Answer) != 1 {
				t.Fatalf("answers = %v, want one A", resp.Answer)
			}
			if a, ok := resp.Answer[0].(*dns.A); !ok || a.A.String() != tt.wantAddr {
				t.Errorf("answer = %v, want A %s", resp.Answer[0], tt.wantAddr)
			}
		})
	}
}

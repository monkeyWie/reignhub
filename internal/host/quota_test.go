package host

import (
	"testing"
	"time"
)

func TestQuotaGrantKeepsOriginalAuthorization(t *testing.T) {
	m := &Manager{}
	m.state.Identity.ID = "host"
	grant := Grant{Pairing: "pair-1", Key: "key"}
	m.state.Grants = map[string]Grant{"phone": grant}
	const peer = "host/phone"
	first := m.quotaGrant(peer)
	if first == "" || m.quotaGrant("other/phone") != "" || m.quotaGrant("host/other") != "" {
		t.Fatal("wrong authorization scope")
	}
	for _, inactive := range []Grant{
		{Pairing: "pair-1"},
		{Pairing: "pair-1", Key: "key", Revoked: true},
		{Pairing: "pair-1", Key: "key", Expires: time.Now().Unix() - 1},
	} {
		m.state.Grants["phone"] = inactive
		if m.quotaGrant(peer) != "" {
			t.Fatal("accepted inactive pairing")
		}
	}
	grant.Pairing = "pair-2"
	m.state.Grants["phone"] = grant
	second := m.quotaGrant(peer)
	if second == first || second == "" {
		t.Fatal("new pairing inherited old grants")
	}
	m.accountKeys = map[string]accountPeer{"phone": {key: "account-key"}}
	if m.quotaGrant(peer) != "" {
		t.Fatal("fell back to unrelated manual authorization")
	}
	m.accountKeys["phone"] = accountPeer{key: "account-key", Binding: "binding"}
	if next := m.quotaGrant(peer); next == "" || next == second || next == first {
		t.Fatal("account binding reused manual pairing")
	}
}

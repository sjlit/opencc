package esl

import "testing"

func TestParseRegistrations(t *testing.T) {
	body := []byte(`{"row_count":1,"rows":[{"reg_user":"1001","realm":"example.com","url":"sofia/default/sip:1001@192.0.2.10:5062","expires":"1796786678","network_ip":"192.0.2.10","network_port":"5062"}]}`)
	items, err := parseRegistrations(body)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("items = %d", len(items))
	}
	item := items[0]
	if item.User != "1001" || item.Realm != "example.com" || item.Profile != "default" ||
		item.NetworkIP != "192.0.2.10" || item.NetworkPort != 5062 || item.Expires != 1796786678 {
		t.Fatalf("unexpected registration: %+v", item)
	}
	if item.Contact != "sip:1001@192.0.2.10:5062" {
		t.Fatalf("contact = %q", item.Contact)
	}
}

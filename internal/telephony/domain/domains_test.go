package domain

import "testing"

func TestDomainRouterNilIsSingleDomain(t *testing.T) {
	var router *DomainRouter
	nodes, ok := router.Nodes("anything.example")
	if !ok || len(nodes) != 0 {
		t.Fatalf("nil router nodes = %v, ok=%v", nodes, ok)
	}
	if !router.Allowed("anything.example", "fs1") {
		t.Fatal("nil router must allow any node")
	}
}

func TestDomainRouterSingleDomainAllowsEveryNode(t *testing.T) {
	router := NewDomainRouter("default", nil, nil)
	if !router.Allowed("anything.example", "fs1") {
		t.Fatal("single-domain mode must allow any node")
	}
	if router.DefaultDomain() != "default" {
		t.Fatalf("default domain = %q", router.DefaultDomain())
	}
}

func TestDomainRouterStrictRoutes(t *testing.T) {
	router := NewDomainRouter("a.example.com", []DomainRoute{
		{Name: "a.example.com", Nodes: []string{"fs1", "fs2"}},
		{Name: "b.example.com", Nodes: []string{"fs2"}},
	}, []string{"fs1", "fs2", "fs3"})

	if !router.Allowed("a.example.com", "fs1") || !router.Allowed("a.example.com", "fs2") {
		t.Fatal("domain a must allow fs1 and fs2")
	}
	if router.Allowed("a.example.com", "fs3") {
		t.Fatal("domain a must not allow fs3")
	}
	if !router.Allowed("b.example.com", "fs2") || router.Allowed("b.example.com", "fs1") {
		t.Fatal("domain b routing mismatch")
	}
	if _, ok := router.Nodes("unknown.example.com"); ok {
		t.Fatal("unknown domain must not be configured")
	}
}

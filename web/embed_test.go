package web

import (
	"io/fs"
	"testing"
)

func TestAssetsContainsIndex(t *testing.T) {
	data, err := fs.ReadFile(Assets(), "index.html")
	if err != nil {
		t.Fatalf("read index.html from embedded assets: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("embedded index.html is empty")
	}
}
